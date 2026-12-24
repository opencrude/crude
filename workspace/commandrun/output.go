package commandrun

import (
	"errors"
	"fmt"
	"strings"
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

func (st *asyncCmdState) outputExcerpt(info Info) command.Result {
	st.outputMu.Lock()
	view := st.captureLocked()
	st.outputMu.Unlock()
	d := command.OutputDescriptor{Handle: info.Handle, Status: info.Status, TotalBytes: view.size}
	if view.err != nil {
		d.RetentionError = view.err.Error()
	}
	output, err := view.excerpt(&d)
	if err != nil {
		d.RetentionError = fmt.Sprintf("could not read command output: %v", err)
		info.Uncertain = true
		info.Error = strings.TrimSpace(info.Error + " " + d.RetentionError)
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

func (v captureView) excerpt(d *command.OutputDescriptor) (string, error) {
	if v.size == 0 {
		return "", nil
	}
	if v.size <= DefaultOutputChunkBytes {
		raw, err := v.read(0, v.size)
		if err != nil {
			return "", err
		}
		d.ShownRanges = []command.OutputRange{{StartByte: 0, EndByte: v.size}}
		return string(raw), nil
	}
	const half = DefaultOutputChunkBytes / 2
	head, err := v.read(0, half+1)
	if err != nil {
		return "", err
	}
	tail, err := v.read(v.size-half, v.size)
	if err != nil {
		return "", err
	}
	head = head[:utf8PrefixBoundary(head, half)]
	for len(tail) > 0 && !utf8.RuneStart(tail[0]) {
		tail = tail[1:]
	}
	d.OmittedBytes = v.size - len(tail) - len(head)
	d.ShownRanges = []command.OutputRange{{StartByte: 0, EndByte: len(head)}, {StartByte: v.size - len(tail), EndByte: v.size}}
	return string(head) + fmt.Sprintf("\n\n... %d output bytes omitted ...\n\n", d.OmittedBytes) + string(tail), nil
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
	view := state.captureLocked()
	total := view.size
	if tail {
		sinceByte = max(0, total-maxBytes)
	}
	start := min(sinceByte, total)
	end := start + min(maxBytes, total-start)
	state.outputMu.Unlock()
	state.mu.Unlock()
	raw, err := view.read(start, end)
	if err != nil {
		return OutputPage{}, fmt.Errorf("could not read command output: %w", err)
	}
	if !tail {
		state.outputMu.Lock()
		state.readCursor = max(state.readCursor, end)
		state.outputMu.Unlock()
	}
	out, encoding := commandOutputPayload(string(raw))
	descriptor := command.OutputDescriptor{Handle: handle, Status: info.Status, TotalBytes: total}
	if view.err != nil {
		descriptor.RetentionError = view.err.Error()
	}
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
	state := m.commands[ref.Handle]
	if state == nil {
		m.mu.Unlock()
		return nil, 0, Info{}, nil, fmt.Errorf("%w: %q", ErrAsyncCommandNotFound, ref.Handle)
	}
	state.mu.Lock()
	info := state.snapshotInfo()
	state.outputMu.Lock()
	state.mu.Unlock()
	if state.outputChanged == nil {
		state.outputChanged = make(chan struct{})
	}
	view, changed := state.captureLocked(), state.outputChanged
	state.outputMu.Unlock()
	m.mu.Unlock()
	if !ref.matches(info) {
		return nil, 0, Info{}, nil, fmt.Errorf("%w: %q", ErrAsyncCommandReplaced, ref.Handle)
	}
	if sinceByte < 0 || maxBytes <= 0 || maxBytes > MaxOutputChunkBytes {
		return nil, 0, info, nil, errors.New("async output range is invalid")
	}
	var raw []byte
	if sinceByte < view.size {
		end := sinceByte + min(view.size-sinceByte, maxBytes)
		var err error
		raw, err = view.read(sinceByte, end)
		if err != nil {
			return nil, 0, info, nil, err
		}
		if view.spill == nil {
			raw = append([]byte(nil), raw...)
		}
	}
	info.OutputBytes, info.SettledOutput = view.size, nil
	return raw, view.size, info, changed, nil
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
	view := state.captureLocked()
	state.outputMu.Unlock()
	if maxBytes <= 0 {
		maxBytes = 250
	}
	result, _ := view.read(max(0, view.size-maxBytes), view.size)
	return string(result)
}

// ReadOutputLimit reads a bounded interval without admitting a handle.
func (uc *Untracked) ReadOutputLimit(sinceByte, maxBytes int) (out string, nextByte, totalBytes int) {
	if sinceByte < 0 {
		sinceByte = 0
	}
	maxBytes = normalizeOutputLimit(maxBytes)
	uc.state.outputMu.Lock()
	view := uc.state.captureLocked()
	uc.state.outputMu.Unlock()
	start := min(sinceByte, view.size)
	end := start + min(maxBytes, view.size-start)
	data, err := view.read(start, end)
	if err != nil {
		return "", start, view.size
	}
	return string(data), end, view.size
}

// ReadOutput reads one default-sized page without admitting a handle.
func (uc *Untracked) ReadOutput(sinceByte int) (string, int) {
	out, next, _ := uc.ReadOutputLimit(sinceByte, DefaultOutputChunkBytes)
	return out, next
}
