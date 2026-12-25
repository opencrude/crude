package commandrun

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"crude/types/command"
)

// InteractiveOptions configures Codex's exec_command on the existing command
// manager. Its process ownership and shutdown authority are shared with all jobs.
type InteractiveOptions struct {
	Command, CWD string
	// Shell is a shell the model named explicitly; zero is the agent shell.
	Shell      command.Shell
	Login, TTY bool
	// YieldOn ends the initial wait without cancelling the command.
	YieldOn <-chan struct{}
}

func utf8PrefixBoundary(raw []byte, limit int) int {
	if limit >= len(raw) {
		return len(raw)
	}
	if limit <= 0 {
		return 0
	}
	for limit > 0 && !utf8.RuneStart(raw[limit]) {
		limit--
	}
	return limit
}

func utf8SuffixBoundary(raw []byte, start int) int {
	if start <= 0 {
		return 0
	}
	if start >= len(raw) {
		return len(raw)
	}
	for start < len(raw) && !utf8.RuneStart(raw[start]) {
		start++
	}
	return start
}

func interactiveRetrieval(descriptor command.OutputDescriptor, info Info, firstOmitted int) string {
	header := fmt.Sprintf("Command output: handle=%s status=%s total_bytes=%d", descriptor.Handle, descriptor.Status, descriptor.TotalBytes)
	switch descriptor.Status {
	case AsyncRunning:
		header += "; exit unknown while running. Natural completion or failure arrives automatically as command_outcome. Do not poll"
	case AsyncKilled:
		header += "; exit unavailable (command was killed)"
	default:
		header += fmt.Sprintf("; exit_code=%d", info.ExitCode)
	}
	if info.Error != "" {
		header += fmt.Sprintf("; error=%q", info.Error)
	}
	if descriptor.RetentionError != "" {
		header += "; " + descriptor.RetentionError
	} else if descriptor.OmittedBytes > 0 {
		header += fmt.Sprintf(". Visible output is a bounded excerpt; %d bytes are omitted. Read the first omitted bytes with read_async_output(handle=%q, since_byte=%d, max_bytes=%d); do not rerun the command or repeat status checks for content.", descriptor.OmittedBytes, descriptor.Handle, firstOmitted, DefaultOutputChunkBytes)
	} else if descriptor.Status == AsyncRunning && len(descriptor.ShownRanges) == 0 {
		header += ". No new bytes yet."
	} else if descriptor.TotalBytes == 0 {
		header += ". Output is complete and empty; no output read is needed."
	} else {
		header += ". All newly captured bytes are shown below; retained output remains addressable by this handle without rerunning the command."
	}
	return header
}

// StartInteractive runs exec_command. An empty Shell is the agent command
// shell; Login starts a POSIX shell as a login shell. PowerShell never loads
// the user's profile (see shellCommand).
func (m *Manager) StartInteractive(ctx context.Context, opts InteractiveOptions, yield time.Duration, maxTokens int, options ...*Options) (command.Result, error) {
	if err := ctx.Err(); err != nil {
		return command.Result{}, err
	}
	uc, err := m.startUntracked(nil, opts.Command, opts.CWD, 0, &opts, firstCommandOptions(options))
	if err != nil {
		return command.Result{}, err
	}
	// Handles are never reused. The numeric part is the native session_id.
	handle := m.NextAutoHandle()
	id, err := strconv.Atoi(strings.TrimPrefix(handle, "auto-"))
	if err != nil {
		uc.Kill()
		return command.Result{}, err
	}
	// Take the first interaction before promotion makes even a very fast
	// exit visible to the observer. An inline exit is its own notification.
	uc.state.interactionLease <- struct{}{}
	defer func() { <-uc.state.interactionLease }()
	if _, err := m.Promote(uc, handle); err != nil {
		uc.Kill()
		return command.Result{}, err
	}
	return interact(ctx, id, uc.state, "", yield, maxTokens, opts.YieldOn)
}

// WriteInteractive sends text to a running interactive command and returns its output.
// Empty input only reads available output. It does not own the process or
// wait for a writer, more output, settlement or the requested yield time.
func (m *Manager) WriteInteractive(ctx context.Context, id int, chars string, yield time.Duration, maxTokens int, yieldOn <-chan struct{}) (command.Result, error) {
	m.mu.Lock()
	state := m.commands[fmt.Sprintf("auto-%d", id)]
	m.mu.Unlock()
	if state == nil || state.input == nil {
		return command.Result{}, fmt.Errorf("unknown exec session %d", id)
	}
	if err := ctx.Err(); err != nil {
		return command.Result{}, err
	}
	if chars == "" {
		return interactiveResultSnapshot(id, state, time.Now(), maxTokens), nil
	}
	select {
	case state.interactionLease <- struct{}{}:
		defer func() { <-state.interactionLease }()
	case <-ctx.Done():
		return command.Result{}, ctx.Err()
	}
	return interact(ctx, id, state, chars, yield, maxTokens, yieldOn)
}

func interact(ctx context.Context, id int, state *asyncCmdState, chars string, yield time.Duration, maxTokens int, yieldOn <-chan struct{}) (command.Result, error) {
	start := time.Now()
	if err := ctx.Err(); err != nil {
		state.killGroup()
		<-state.done
		return interactiveResultSnapshot(id, state, start, maxTokens), err
	}
	if chars != "" {
		written := make(chan error, 1)
		go func() { _, err := state.input.Write([]byte(chars)); written <- err }()
		select {
		case err := <-written:
			if err != nil {
				return command.Result{}, fmt.Errorf("write stdin: %w", err)
			}
		case <-ctx.Done():
			state.killGroup()
			_ = state.input.Close()
			writeErr := <-written
			<-state.done
			// The write can finish in the same instant as the cancellation.
			// Report the cancellation itself then, not a join that hides it.
			err := ctx.Err()
			if writeErr != nil {
				err = errors.Join(err, writeErr)
			}
			return interactiveResultSnapshot(id, state, start, maxTokens), err
		}
	}
	timer := time.NewTimer(yield)
	defer timer.Stop()
	select {
	case <-state.done:
	case <-timer.C:
	case <-yieldOn:
	case <-ctx.Done():
	}
	if err := ctx.Err(); err != nil {
		state.killGroup()
		<-state.done
		return interactiveResultSnapshot(id, state, start, maxTokens), err
	}
	return interactiveResultSnapshot(id, state, start, maxTokens), nil
}

func interactiveResultSnapshot(id int, state *asyncCmdState, start time.Time, maxTokens int) command.Result {
	// Read status first. A terminal result must include the final bytes.
	// If exit races a running snapshot the observer still owns completion.
	state.mu.Lock()
	info := state.info
	if info.Status != AsyncRunning {
		state.settleClaimed = true
	}
	state.mu.Unlock()
	state.outputMu.Lock()
	outputStart := state.outputCursor
	view := state.captureLocked()
	outputEnd := view.size
	text := state.text
	state.text = captureText{}
	state.outputCursor = outputEnd
	state.outputMu.Unlock()
	if view.spill == nil {
		text.add(view.memory[outputStart:outputEnd])
	}
	descriptor := command.OutputDescriptor{
		Handle:     fmt.Sprintf("auto-%d", id),
		Status:     info.Status,
		TotalBytes: outputEnd,
	}
	if outputEnd > outputStart {
		descriptor.ShownRanges = []command.OutputRange{{StartByte: outputStart, EndByte: outputEnd}}
	}
	result := command.Result{ExecutionID: command.ExecutionID(info.PID, info.StartedAt), Command: info.Command, CWD: info.CWD, PID: info.PID, Error: info.Error, OutputDescriptor: descriptor, TimedOut: info.TimedOut, Uncertain: info.Uncertain}
	result.Cancelled = info.Status == AsyncKilled && !info.TimedOut
	firstOmitted := outputEnd
	length := outputEnd - outputStart
	byteBudget := length
	if maxTokens > 0 && maxTokens <= length/4 {
		byteBudget = maxTokens * 4
	}
	if view.err != nil {
		result.OutputDescriptor.RetentionError = view.err.Error()
		result.Uncertain = true
	}
	output, readErr := view.read(outputStart, outputStart+byteBudget)
	if text.invalid || text.used != 0 {
		result.Output = base64.StdEncoding.EncodeToString(output)
		result.OutputEncoding = "base64"
		result.OutputDescriptor.ShownRanges = []command.OutputRange{{StartByte: outputStart, EndByte: outputStart + len(output)}}
		result.OutputDescriptor.OmittedBytes = length - len(output)
		firstOmitted = outputStart + len(output)
	} else if readErr == nil && length > byteBudget {
		headEnd := utf8PrefixBoundary(output, byteBudget/2)
		tailBase := length - (byteBudget - headEnd)
		var tail []byte
		tail, readErr = view.read(outputStart+tailBase-1, outputEnd)
		tail = tail[utf8SuffixBoundary(tail, 1):]
		tailStart := length - len(tail)
		result.Output = string(output[:headEnd]) + "\n... output truncated ...\n" + string(tail)
		result.OriginalTokenCount = (text.runes + 3) / 4
		result.OutputDescriptor.ShownRanges = []command.OutputRange{
			{StartByte: outputStart, EndByte: outputStart + headEnd},
			{StartByte: outputStart + tailStart, EndByte: outputEnd},
		}
		result.OutputDescriptor.OmittedBytes = max(0, tailStart-headEnd)
		firstOmitted = outputStart + headEnd
	} else {
		result.Output = string(output)
	}
	if readErr != nil {
		result.Uncertain = true
		result.Output, result.OutputEncoding = "", ""
		result.OutputDescriptor.ShownRanges = nil
		result.OutputDescriptor.OmittedBytes = length
		result.OutputDescriptor.RetentionError = fmt.Sprintf("could not read command output: %v", readErr)
		firstOmitted = outputStart
	}
	if info.Status == AsyncRunning {
		result.SessionID = id
	} else if info.Status != AsyncKilled {
		code := info.ExitCode
		result.ExitCode = &code
	}
	result.Retrieval = interactiveRetrieval(result.OutputDescriptor, info, firstOmitted)
	if result.OutputEncoding == "base64" {
		result.Retrieval += " The output field uses output_encoding=base64; decode only the returned field to recover its exact raw shown range."
	}
	result.WallTimeSeconds = time.Since(start).Seconds()
	return result
}
