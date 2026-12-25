package commandrun

import (
	"strconv"
	"strings"
	"time"

	"crude/types/command"
)

// ContextSnapshot describes a retained command and the output its agent has received.
type ContextSnapshot struct {
	Handle          string            `json:"handle"`
	Command         string            `json:"command"`
	CWD             string            `json:"cwd"`
	PID             int               `json:"pid,omitempty"`
	TaskID          string            `json:"task_id,omitempty"`
	Progress        *command.Progress `json:"progress,omitempty"`
	StartedAt       time.Time         `json:"started_at"`
	Status          command.Status    `json:"status"`
	Uncertain       bool              `json:"uncertain,omitempty"`
	ExitCode        *int              `json:"exit_code,omitempty"`
	Error           string            `json:"error,omitempty"`
	NativeSessionID int               `json:"native_session_id,omitempty"`
	ReadCursor      *int              `json:"read_cursor_byte,omitempty"`
	OutputBytes     int               `json:"output_bytes"`
	// NoticeOutputBytes is the output the owner received with the settle
	// notice. Output it received there is not unread, whatever the cursor says.
	NoticeOutputBytes int `json:"settle_notice_output_bytes,omitempty"`
}

// SettledAndRead means that no process or output still needs attention.
// Only an observed cursor or a complete settlement notice counts as delivery.
func (s ContextSnapshot) SettledAndRead() bool {
	switch s.Status {
	case AsyncCompleted, AsyncFailed, AsyncKilled:
		return !s.Uncertain && s.ReadCursor != nil && max(*s.ReadCursor, s.NoticeOutputBytes) >= s.OutputBytes
	}
	return false
}

// ContextSnapshot observes the existing command owner without reading output,
// advancing a cursor, signaling processes, or treating a running exit code as 0.
func (m *Manager) ContextSnapshot() []ContextSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	result := make([]ContextSnapshot, 0, len(m.commands))
	for _, state := range m.commands {
		state.mu.Lock()
		info := state.info
		entry := ContextSnapshot{Handle: info.Handle, Command: info.Command, PID: info.PID,
			TaskID: info.TaskID, CWD: info.CWD, StartedAt: info.StartedAt, Status: info.Status, Uncertain: info.Uncertain, Error: info.Error}
		if state.cmd != nil {
			entry.CWD = state.cmd.Dir
		}
		if info.Progress.Phase != "" {
			entry.Progress = &info.Progress
		}
		if info.TaskID == "" {
			switch info.Status {
			case AsyncCompleted, AsyncFailed:
				code := info.ExitCode
				entry.ExitCode = &code
			case AsyncKilled:
				code := -1
				entry.ExitCode = &code
			}
		}
		interactive := state.input != nil
		state.mu.Unlock()
		state.outputMu.Lock()
		entry.OutputBytes = state.captureLocked().size
		entry.NoticeOutputBytes = state.noticeBytes
		if interactive {
			entry.NativeSessionID, _ = strconv.Atoi(strings.TrimPrefix(info.Handle, "auto-"))
			cursor := state.outputCursor
			entry.ReadCursor = &cursor
		} else {
			cursor := state.readCursor
			entry.ReadCursor = &cursor
		}
		state.outputMu.Unlock()
		result = append(result, entry)
	}
	return result
}

// NoteSettleNoticeOutput records that the settle notice of the exact command
// run (handle, PID and start) carried its first bytes of output to the owner.
// A later command under a reused handle is never marked.
func (m *Manager) NoteSettleNoticeOutput(handle string, pid int, startedAt time.Time, bytes int) {
	m.mu.Lock()
	state, ok := m.commands[handle]
	m.mu.Unlock()
	if !ok {
		return
	}
	state.mu.Lock()
	same := state.info.PID == pid && state.info.StartedAt.Equal(startedAt)
	state.mu.Unlock()
	if !same {
		return
	}
	state.outputMu.Lock()
	state.noticeBytes = max(state.noticeBytes, min(bytes, state.captureLocked().size))
	state.outputMu.Unlock()
}
