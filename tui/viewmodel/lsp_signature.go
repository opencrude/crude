package viewmodel

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/chatprojection"
	"crude/tui/editor"
	"crude/tui/rendering"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/insight"
	"crude/types/statuscenter"
)

const signatureHelpID = ui.OverlaySignatureHelp

// One invocation owns both pending work and its immutable presentation.
// Replacing it changes the pointer token even at the same cursor/source.
type signatureHelpState struct {
	editor               *editor.Editor
	path                 string
	revision, generation uint64
	source               insight.Source
	line, col            int
	deadline             time.Time
	cancel               context.CancelFunc
	result               *signatureHelpResultMsg
	shown                bool
	automatic            bool
	status               shellport.StatusService
	notice               string
	preferredWidth       int
	trigger              insight.LSPSignatureContext
	// The worker lays out the reader's rows for width, with the theme and
	// the pictures of the documentation.
	width    int
	theme    *theme.Theme
	paths    *rendering.ProjectPaths
	pictures *documentPictures
}

type signatureHelpResultMsg struct {
	owner *signatureHelpState
	help  insight.LSPSignatureHelp
	rows  []chatprojection.PaintLine
	err   error
}

func (m *App) closeSignatureHelp() {
	m.lsp.signatureIntent = nil
	if state := m.lsp.signature; state != nil {
		m.lsp.signature = nil
		state.cancel()
		state.finishPendingNotice()
	}
	if m.overlayHost != nil {
		m.overlayHost.Close(signatureHelpID)
	}
}

func (s *signatureHelpState) finishPendingNotice() {
	if s.status != nil && s.notice != "" {
		s.status.Dismiss(s.notice)
		s.notice = ""
	}
}

func (m *App) requestSignatureHelpCmd() tea.Cmd {
	return m.requestSignatureHelp(false, insight.LSPSignatureContext{})
}

func (m *App) requestSignatureHelp(automatic bool, trigger insight.LSPSignatureContext) tea.Cmd {
	m.closeSignatureHelp()
	ed := m.EditorState.Editor
	service := m.ws.LSPMgr()
	if ed == nil || !ed.IsOpen() || service == nil || automatic && !service.AssistanceCapabilities(ed.FilePath()).SignatureHelp {
		if !automatic {
			m.Feedback.NotifyInfo("No language server runs for this file. Open Language Tools in Settings to set one up.")
		}
		return nil
	}
	source, current := ed.CurrentInsightSource()
	if !current {
		if !automatic {
			m.Feedback.NotifyInfo("The file is still updating. Try again.")
		}
		return nil
	}
	base, generation := m.lspRequestContext()
	ctx, cancel := context.WithTimeout(base, 5*time.Second)
	line, col := ed.LSPCursorPosition()
	state := &signatureHelpState{editor: ed, path: ed.FilePath(), revision: ed.Revision(), generation: generation, source: source,
		line: line, col: col, deadline: time.Now().Add(5 * time.Second), cancel: cancel, automatic: automatic, trigger: trigger,
		width: m.readerWidth(), theme: m.Theme, paths: m.fileLabels().Paths, pictures: m.readerPictures(ctx)}
	m.lsp.signature = state
	state.status = m.ws.Status()
	if state.status != nil && !automatic {
		state.notice = state.status.Notify(statuscenter.NotificationRecord{
			Owner:  statuscenter.ResourceRef{Kind: statuscenter.ResourceEditor, ID: state.path},
			Source: "parameter-information", Severity: statuscenter.SeverityInfo,
			Summary: "Requesting parameter information", Read: true, Transient: true,
		})
	}
	return func() tea.Msg {
		defer cancel()
		help, err := service.RequestSignatureHelp(ctx, state.path, line, col, trigger)
		return signatureHelpResultMsg{owner: state, help: help, rows: signatureHelpRows(help, !state.automatic, state.width, state.theme, state.pictures, state.paths), err: err}
	}
}

// signatureHelpRows lays out parameter information: the signature, the
// active parameter with its documentation and, when full, the signature's
// documentation and the other signatures. Documentation renders as Markdown
// when the server sent Markdown. Run it off the UI goroutine.
func signatureHelpRows(help insight.LSPSignatureHelp, full bool, width int, th *theme.Theme, pictures chatprojection.PictureSource, paths *rendering.ProjectPaths) []chatprojection.PaintLine {
	if len(help.Signatures) == 0 || help.ActiveSignature < 0 || help.ActiveSignature >= len(help.Signatures) {
		return nil
	}
	var rows []chatprojection.PaintLine
	section := func(part []chatprojection.PaintLine) {
		if len(part) == 0 {
			return
		}
		if len(rows) > 0 {
			rows = append(rows, chatprojection.MarkdownBlockSeparator(width))
		}
		rows = append(rows, part...)
	}
	active := help.Signatures[help.ActiveSignature]
	section(chatprojection.TextRows(literalControls(active.Label), width, nil))
	if active.ActiveParameter >= 0 && active.ActiveParameter < len(active.Parameters) {
		p := active.Parameters[active.ActiveParameter]
		part := chatprojection.TextRows(literalControls(fmt.Sprintf("Active parameter %d of %d: %s", active.ActiveParameter+1, len(active.Parameters), p.Label)), width, nil)
		section(append(part, documentationRows(p.Documentation, p.DocumentationMarkdown, width, th, pictures, paths)...))
	} else if full {
		section(chatprojection.TextRows("No parameters declared by this signature.", width, nil))
	}
	if !full {
		return rows
	}
	section(documentationRows(active.Documentation, active.DocumentationMarkdown, width, th, pictures, paths))
	if len(help.Signatures) > 1 {
		var other strings.Builder
		other.WriteString("Other signatures:")
		for i, signature := range help.Signatures {
			if i != help.ActiveSignature {
				fmt.Fprintf(&other, "\n%d. %s", i+1, literalControls(signature.Label))
			}
		}
		section(chatprojection.TextRows(other.String(), width, nil))
	}
	return rows
}

func (m *App) handleSignatureHelpResult(msg signatureHelpResultMsg) {
	m.syncSignatureHelp()
	if m.lsp.signature != msg.owner {
		return
	}
	if msg.err != nil {
		m.closeSignatureHelp()
		if !msg.owner.automatic {
			if errors.Is(msg.err, insight.ErrSignatureHelpUnsupported) {
				m.Feedback.NotifyInfo(insight.ErrSignatureHelpUnsupported.UserText())
			} else {
				m.Feedback.NotifyFailure("Could not get parameter information", msg.err)
			}
		}
		return
	}
	m.lsp.signature.result = &msg
	m.syncSignatureHelp()
}

// Only Update invokes this lifecycle reconciliation. A remote result may lead
// its replica's context publication; retain one bounded result until that exact
// cursor arrives, never paint it against an older or replacement context.
func (m *App) syncSignatureHelp() {
	state := m.lsp.signature
	if state == nil {
		return
	}
	valid := m.acceptsLSPDocument(state.generation, state.path, state.editor, state.revision) &&
		state.editor.MatchesInsightSource(state.source)
	line, col := state.editor.LSPCursorPosition()
	ownWindow := m.overlayHost != nil && m.overlayHost.IsOpen(signatureHelpID)
	ownsInput := m.focusTarget() == FocusEditor && !m.termDockOwnsKeys() && !m.sessionDeckCapturesInput()
	if ownWindow && m.focusedPopup() == m.overlayHost.Window(signatureHelpID) {
		ownsInput = !m.termDockOwnsKeys() && !m.sessionDeckCapturesInput()
	} else {
		ownsInput = ownsInput && m.focusedPopup() == nil
	}
	if state.automatic {
		ownsInput = ownsInput && !editorHasUserSelection(state.editor)
	}
	if !valid || line != state.line || col != state.col || m.ws.LSPMgr() == nil || state.automatic && !m.ws.LSPMgr().AssistanceCapabilities(state.path).SignatureHelp || !ownsInput {
		m.closeSignatureHelp()
		return
	}
	if !state.shown && time.Now().After(state.deadline) {
		m.closeSignatureHelp()
		if !state.automatic {
			m.Feedback.NotifyInfo("Could not load parameter information. Try again.")
		}
		return
	}
	if state.result == nil {
		return
	}
	owner, contextGeneration := m.ws.LSPMgr().ContextCursor(state.source.Path)
	boundary := state.result.help.Boundary
	if owner == "" || owner != boundary.Source.WorkspaceGeneration ||
		contextGeneration > boundary.Context.Generation || boundary.Source != state.source {
		m.closeSignatureHelp()
		return
	}
	if contextGeneration < boundary.Context.Generation {
		return
	}
	if state.shown {
		return
	}
	state.finishPendingNotice()
	if len(state.result.rows) == 0 {
		m.closeSignatureHelp()
		if !state.automatic {
			m.Feedback.NotifyInfo("No parameter information at this position")
		}
		return
	}
	reader := m.newRichReader("lsp-signature/reader", state.result.rows)
	title := "Parameter information"
	if state.automatic {
		title += " · Alt+I details"
	}
	state.preferredWidth = readerFrameWidth(title, state.result.rows)
	bounds, visible := m.editorReaderBoundsAvoiding(state.editor, editor.Position{Line: state.editor.CursorLine(), Col: state.editor.CursorCol()},
		reader, state.preferredWidth, m.signatureHelpAvoidance(state.editor))
	if !visible {
		m.closeSignatureHelp()
		return
	}
	var focus ui.ComponentID
	if !state.automatic {
		focus = reader.ID()
	}
	_, fw := m.newEditorPopover(signatureHelpID, title, reader, focus, bounds)
	policy := ui.PopoverPolicy(true)
	policy.Passive = state.automatic
	m.overlayHost.Open(signatureHelpID, fw, policy, func() {
		if m.lsp.signature == state {
			m.lsp.signature = nil
			state.cancel()
			state.finishPendingNotice()
		}
	})
	state.shown = true
}
