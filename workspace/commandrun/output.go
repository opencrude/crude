package commandrun

import (
	"errors"
	"fmt"
	"unicode/utf8"

	"crude/types/command"
)

const (
	// DefaultOutputChunkBytes bounds one model-visible async output read.
	// Commands retain their complete captured output; callers page explicitly.
	DefaultOutputChunkBytes = 32 << 10
	// MaxOutputChunkBytes prevents a single caller override from flooding the
	// provider context even when the command produced substantially more output.
	MaxOutputChunkBytes = 64 << 10
)

// OutputPage is one contiguous bounded read from retained command output.
type OutputPage struct {
	Command    string                   `json:"command,omitempty"`
	CWD        string                   `json:"cwd,omitempty"`
	Source     string                   `json:"source,omitempty"`
	Descriptor command.OutputDescriptor `json:"descriptor"`
	SinceByte  int                      `json:"since_byte"`
	NextByte   int                      `json:"next_byte"`
	HasMore    bool                     `json:"has_more"`
	// OutputEncoding is omitted for ordinary UTF-8 text. A base64 value means
	// Output encodes the exact raw ShownRanges bytes because the requested byte
	// interval was not independently valid UTF-8 (for example, a mid-rune cursor
	// or binary command output).
	OutputEncoding string `json:"output_encoding,omitempty"`
	Output         string `json:"output"`
}

func (st *asyncCmdState) Write(data []byte) (int, error) {
	st.outputMu.Lock()
	n, err := st.output.Write(data)
	st.signalOutputLocked()
	st.outputMu.Unlock()
	return n, err
}

func (st *asyncCmdState) outputExcerpt(info Info) command.Result {
	st.outputMu.Lock()
	defer st.outputMu.Unlock()
	raw := st.output.Bytes()
	d := command.OutputDescriptor{Handle: info.Handle, Status: info.Status, TotalBytes: len(raw)}
	var output string
	if len(raw) > 0 {
		d.ShownRanges = []command.OutputRange{{StartByte: 0, EndByte: len(raw)}}
	}
	if len(raw) > DefaultOutputChunkBytes {
		head := utf8PrefixBoundary(string(raw[:DefaultOutputChunkBytes/2+utf8.UTFMax]), DefaultOutputChunkBytes/2)
		tail := len(raw) - DefaultOutputChunkBytes/2
		for tail < len(raw) && !utf8.RuneStart(raw[tail]) {
			tail++
		}
		d.OmittedBytes = tail - head
		d.ShownRanges = []command.OutputRange{{StartByte: 0, EndByte: head}, {StartByte: tail, EndByte: len(raw)}}
		output = string(raw[:head]) + fmt.Sprintf("\n\n... %d output bytes omitted ...\n\n", d.OmittedBytes) + string(raw[tail:])
	} else {
		output = string(raw)
	}
	result := command.Result{TaskID: info.TaskID, ExecutionID: info.Ref().ExecutionID(), Command: info.Command, CWD: info.CWD, PID: info.PID, WallTimeSeconds: info.Duration.Seconds(), Error: info.Error, OutputDescriptor: d, Output: output, TimedOut: info.TimedOut, Uncertain: info.Uncertain}
	result.Cancelled = info.Status == AsyncKilled && !info.TimedOut
	if info.HasExitCode() {
		code := info.ExitCode
		result.ExitCode = &code
	}
	result.Output, result.OutputEncoding = commandOutputPayload(output)
	return result
}

func normalizeOutputLimit(maxBytes int) int {
	if maxBytes <= 0 {
		return DefaultOutputChunkBytes
	}
	return min(maxBytes, MaxOutputChunkBytes)
}

// ReadOutputPage reads one bounded page from an exact raw byte cursor.
func (m *Manager) ReadOutputPage(handle string, sinceByte, maxBytes int) (OutputPage, error) {
	if sinceByte < 0 {
		return OutputPage{}, errors.New("async output cursor cannot be negative")
	}
	return m.readOutputPage(handle, sinceByte, maxBytes, false)
}

// ReadOutputTail reads the latest bounded page, without counting skipped
// earlier bytes as read. Its next byte can be used to continue following.
func (m *Manager) ReadOutputTail(handle string, maxBytes int) (OutputPage, error) {
	return m.readOutputPage(handle, 0, maxBytes, true)
}

func (m *Manager) readOutputPage(handle string, sinceByte, maxBytes int, tail bool) (OutputPage, error) {
	// A handle is only a key in this manager. Neither the handle nor the
	// command line/output ever resolves to a path to open.
	m.mu.Lock()
	state, ok := m.commands[handle]
	m.mu.Unlock()
	if !ok {
		if m.logger != nil {
			m.logger.Warn("ASYNC", "read_output_not_found", "handle", handle)
		}
		return OutputPage{}, fmt.Errorf("async command handle %q not found", handle)
	}
	maxBytes = normalizeOutputLimit(maxBytes)
	state.mu.Lock()
	info := state.info
	state.outputMu.Lock()
	total := state.output.Len()
	if tail {
		sinceByte = max(0, total-maxBytes)
	}
	start := min(sinceByte, total)
	end := start + min(maxBytes, total-start)
	var raw string
	if start < end {
		raw = string(state.output.Bytes()[start:end])
	}
	if !tail {
		state.readCursor = max(state.readCursor, end)
	}
	state.outputMu.Unlock()
	// Capture status and bytes together: a completed page must never miss a
	// final write that raced its read.
	state.mu.Unlock()
	out, encoding := commandOutputPayload(raw)
	descriptor := command.OutputDescriptor{Handle: handle, Status: info.Status, TotalBytes: total}
	if end > sinceByte && sinceByte < total {
		descriptor.ShownRanges = []command.OutputRange{{StartByte: sinceByte, EndByte: end}}
	}
	page := OutputPage{Command: info.Command, CWD: info.CWD, Descriptor: descriptor, SinceByte: sinceByte, NextByte: end, HasMore: end < total, OutputEncoding: encoding, Output: out}
	if m.logger != nil {
		m.logger.Debug("ASYNC", "read_output", "handle", handle, "bytes", len(out), "since_byte", sinceByte, "total", total, "next_byte", end, "status", info.Status)
	}
	return page, nil

}

// ObserveOutput snapshots exact-identity bytes without consuming the agent's
// cursor. changed closes on the next write, settlement or removal. The channel
// is captured under the output lock with the snapshot, so a waiting viewer
// cannot miss a write. No viewer callback runs in the process writer.
func (m *Manager) ObserveOutput(ref Ref, sinceByte, maxBytes int) ([]byte, int, Info, <-chan struct{}, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	state := m.commands[ref.Handle]
	if state == nil {
		return nil, 0, Info{}, nil, fmt.Errorf("%w: %q", ErrAsyncCommandNotFound, ref.Handle)
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	info := state.snapshotInfo()
	if !ref.matches(info) {
		return nil, 0, Info{}, nil, fmt.Errorf("%w: %q", ErrAsyncCommandReplaced, ref.Handle)
	}
	if sinceByte < 0 || maxBytes <= 0 || maxBytes > MaxOutputChunkBytes {
		return nil, 0, info, nil, errors.New("async output range is invalid")
	}
	state.outputMu.Lock()
	defer state.outputMu.Unlock()
	if state.outputChanged == nil {
		state.outputChanged = make(chan struct{})
	}
	total := state.output.Len()
	var raw []byte
	if sinceByte < total {
		end := sinceByte + min(total-sinceByte, maxBytes)
		raw = append([]byte(nil), state.output.Bytes()[sinceByte:end]...)
	}
	info.OutputBytes, info.SettledOutput = total, nil
	return raw, total, info, state.outputChanged, nil
}

func (st *asyncCmdState) signalOutput() {
	st.outputMu.Lock()
	defer st.outputMu.Unlock()
	st.signalOutputLocked()
}

func (st *asyncCmdState) signalOutputLocked() {
	if st.outputChanged != nil {
		close(st.outputChanged)
		st.outputChanged = nil
	}
}

// ReadOutputLimit returns a bounded page and its raw byte offsets.
func (m *Manager) ReadOutputLimit(handle string, sinceByte, maxBytes int) (out string, nextByte, totalBytes int, err error) {
	page, err := m.ReadOutputPage(handle, sinceByte, maxBytes)
	if err != nil {
		return "", 0, 0, err
	}
	return page.Output, page.NextByte, page.Descriptor.TotalBytes, nil
}

// ReadOutput returns a page at the default byte limit.
func (m *Manager) ReadOutput(handle string, sinceByte int) (string, int, error) {
	out, next, _, err := m.ReadOutputLimit(handle, sinceByte, DefaultOutputChunkBytes)
	return out, next, err
}

// OutputTail returns a raw excerpt for the prompt's background-job summary
// without consuming or encoding the retained output.
func (m *Manager) OutputTail(handle string, maxBytes int) string {
	m.mu.Lock()
	state := m.commands[handle]
	m.mu.Unlock()
	if state == nil {
		return ""
	}
	state.outputMu.Lock()
	defer state.outputMu.Unlock()
	if maxBytes <= 0 {
		maxBytes = 250
	}
	result := state.output.Bytes()
	return string(result[len(result)-min(len(result), maxBytes):])
}

// ReadOutputLimit reads a bounded interval without admitting a handle.
func (uc *Untracked) ReadOutputLimit(sinceByte, maxBytes int) (out string, nextByte, totalBytes int) {
	if sinceByte < 0 {
		sinceByte = 0
	}
	maxBytes = normalizeOutputLimit(maxBytes)
	uc.state.outputMu.Lock()
	total := uc.state.output.Len()
	if sinceByte >= total {
		uc.state.outputMu.Unlock()
		return "", total, total
	}
	end := min(total, sinceByte+maxBytes)
	out = string(uc.state.output.Bytes()[sinceByte:end])
	uc.state.outputMu.Unlock()
	return out, end, total
}

// ReadOutput reads one default-sized page without admitting a handle.
func (uc *Untracked) ReadOutput(sinceByte int) (string, int) {
	out, next, _ := uc.ReadOutputLimit(sinceByte, DefaultOutputChunkBytes)
	return out, next
}
