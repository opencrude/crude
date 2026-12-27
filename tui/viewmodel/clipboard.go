package viewmodel

import (
	"context"
	"errors"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/editor"
	"crude/tui/rendering"
	"crude/tui/ui"
)

type clipboardTerminalWrite struct {
	generation uint64
	text       string
}

// FilterTerminalClipboard runs on Bubble Tea's loop, before it emits OSC 52.
// A delayed command cannot overwrite a copy requested after it.
func (m *App) FilterTerminalClipboard(_ tea.Model, msg tea.Msg) tea.Msg {
	if read, ok := msg.(*terminalPasteQuery); ok {
		state := m.asyncIO.Load()
		if state == nil {
			return nil
		}
		state.mu.Lock()
		defer state.mu.Unlock()
		if state.clipboardClosed || state.terminalQuery != read || read.sent {
			return nil
		}
		if read.workspace != m.workspaces.switchGen.Load() {
			state.terminalQuery = nil
			read.cancel()
			return nil
		}
		read.sent = true
		if read.tmuxReady != nil {
			close(read.tmuxReady) // The ordered worker runs tmux, never Update.
			return nil
		}
		return tea.ReadClipboard()
	}
	write, ok := msg.(clipboardTerminalWrite)
	if !ok {
		return msg
	}
	state := m.asyncIO.Load()
	if state == nil {
		return nil
	}
	state.mu.Lock()
	current := write.generation == state.lastClipboardWrite
	state.mu.Unlock()
	if !current {
		return nil
	}
	return rendering.CopyThroughTerminal(write.text)
}

// bindClipboardOwners routes the composer, the editor and every component of
// the root host through the shell's ordered clipboard worker, never a separate
// writer. The composer and the editor keep their own paste metadata; a copy
// from any other surface clears both.
func (m *App) bindClipboardOwners() {
	m.composer.input.SetClipboardCopy(m.composerCopyCommand)
	if m.EditorState.Editor != nil {
		m.bindEditorClipboard(m.EditorState.Editor)
	}
	if m.chat.screen != nil {
		m.chat.screen.SetClipboardCopy(m.clipboardCopyCommand)
	}
	m.rootHost.SetClipboardCopy(m.clipboardCopyCommand)
}

func (m *App) bindEditorClipboard(ed *editor.Editor) {
	ed.SetClipboard(&m.editor.clipboard, func(text string) tea.Cmd {
		m.composer.input.PromptClipboard().Clear()
		return m.writeClipboardCommand(text)
	})
}

func (m *App) composerCopyCommand(text string) tea.Cmd {
	m.editor.clipboard.Clear()
	return m.writeClipboardCommand(text)
}

func (m *App) pasteIntoInput() {
	if m.pasteClipboardImage() {
		return
	}
	m.enqueueClipboardAsyncRequest(clipboardAsyncRequestMsg{
		operation: clipboardAsyncPasteInputText,
		composer:  m.sessionDraft(),
	})
}

func (m *App) pasteClipboardImage() bool {
	if m.ActiveSession == nil || m.ActiveSession.RefStore == nil {
		return false
	}
	m.enqueueClipboardAsyncRequest(clipboardAsyncRequestMsg{
		operation: clipboardAsyncPasteInputImageFirst,
		composer:  m.sessionDraft(),
	})
	return true
}

// copyMessage copies one message of a chat as its author wrote it.
func (m *App) copyMessage(agentID, id string) {
	node := m.ws.AgentMgr().Node(agentID)
	if node == nil {
		return
	}
	if message, ok := m.chatCanonicalMessage(node.State, id); ok && message.Content != "" {
		m.copyToClipboard(message.Content)
	}
}

func (m *App) copyToClipboard(s string) {
	if s == "" {
		return
	}
	m.clearClipboardMetadata()
	m.enqueueClipboardAsyncRequest(clipboardAsyncRequestMsg{
		operation: clipboardAsyncWriteText,
		text:      s,
	})
}

// clipboardCopyCommand routes reader copies through the shell’s ordered worker. Admission records owner/generation before any async work starts.
func (m *App) clipboardCopyCommand(text string) tea.Cmd {
	if text == "" {
		return nil
	}
	m.clearClipboardMetadata()
	return m.writeClipboardCommand(text)
}

func (m *App) clearClipboardMetadata() {
	m.editor.clipboard.Clear()
	m.composer.input.PromptClipboard().Clear()
}

func (m *App) writeClipboardCommand(text string) tea.Cmd {
	if text == "" {
		return nil
	}
	request := m.prepareClipboardAsyncRequest(clipboardAsyncRequestMsg{operation: clipboardAsyncWriteText, text: text})
	return m.clipboardAsyncCommand(request)
}

// OSC 52 responses carry a selection, but no request ID. Keep one outstanding
// query in the ordered worker. A timed-out query that reached the terminal
// must drain its response before a later paste can claim a different one.
type terminalPasteQuery struct {
	workspace uint64
	answer    chan string
	sent      bool // guarded by the clipboard worker's mutex
	ssh       bool
	tmuxReady chan struct{}
	cancel    context.CancelFunc
}

func (s *appAsyncIOState) readTerminalPaste(job clipboardAsyncJob, r *clipboardAsyncResultMsg) {
	r.sshQuery = job.backend.sshPaste
	timeout := 15 * time.Second // Ghostty may ask the user to allow the read.
	r.operationErr = errors.New("cannot read the clipboard. Use the terminal's Paste command, or allow its clipboard prompt")
	if r.sshQuery {
		// Many SSH clients support writes but not reads. Never stall the
		// clipboard queue for a local desktop permission prompt in this case.
		timeout = 2 * time.Second
		r.operationErr = errClipboardRead
	}
	s.mu.Lock()
	if s.clipboardClosed || s.terminalQuery != nil || (r.sshQuery && job.request.generation <= s.sshPasteThrough) {
		s.mu.Unlock()
		return
	}
	answer := make(chan string, 1)
	q := &terminalPasteQuery{workspace: job.request.workspaceGeneration, answer: answer, ssh: r.sshQuery}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	q.cancel = cancel
	if q.ssh && job.backend.tmuxQuery != nil {
		q.tmuxReady = make(chan struct{})
	}
	s.terminalQuery = q
	s.mu.Unlock()
	// The command waiting for this job wakes the shell, which sends the read
	// and resumes waiting for the same job. Shutdown releases either wait.
	job.result <- clipboardAsyncResultMsg{request: job.request, terminalQuery: q}
	ready := q.tmuxReady
	for {
		select {
		case <-ready:
			ready = nil
			if !job.backend.tmuxQuery(ctx) {
				s.mu.Lock()
				if s.terminalQuery == q {
					s.terminalQuery = nil
				}
				s.mu.Unlock()
				return
			}
			continue
		case text := <-answer:
			r.content, r.readable, r.operationErr = ui.PastedLineBreaks(text), true, nil
		case <-ctx.Done():
		}
		break
	}
	s.mu.Lock()
	if s.terminalQuery == q {
		q.answer = nil // discard any delayed reply without retaining its contents
		if !q.sent {
			s.terminalQuery = nil
		}
	}
	s.mu.Unlock()
}

// A terminal paste or workspace change retires any older SSH fallback,
// including a response still awaiting delivery in the UI. Keep an emitted
// query reserved until its untagged reply has been drained.
func (m *App) supersedeSSHPaste() {
	s := m.asyncIO.Load()
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sshPasteThrough = s.nextClipboard
	if q := s.terminalQuery; q != nil && q.ssh && q.answer != nil {
		q.cancel()
		q.answer = nil
		if !q.sent {
			s.terminalQuery = nil
		}
	}
}

func (m *App) terminalPasteAnswer(msg tea.ClipboardMsg) {
	if msg.Selection != 'c' {
		return
	}
	s := m.asyncIO.Load()
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if q := s.terminalQuery; q != nil && q.sent && !s.clipboardClosed {
		s.terminalQuery = nil
		if q.answer != nil {
			q.answer <- msg.Content
		}
	}
}
