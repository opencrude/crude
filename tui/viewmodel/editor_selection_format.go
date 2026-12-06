package viewmodel

import (
	tea "charm.land/bubbletea/v2"
	"context"
	"crude/core/shellport"
	"crude/text/indentation"
	"crude/tui/editor"
	"crude/types/insight"
	"slices"
	"time"
)

type selectionFormatState struct {
	ed                   *editor.Editor
	workspace            shellport.Workspace
	generation, revision uint64
	path                 string
	selections           []editor.SourceSelection
	policy               indentation.Choices
	ctx                  context.Context
	cancel               context.CancelFunc
	loading              bool
	result               *selectionFormatResult
	source               insight.Source
}
type selectionFormatResult struct {
	owner  *selectionFormatState
	result insight.LSPFormattingResult
	err    error
}

func (m *App) requestSelectionFormat(ed *editor.Editor) tea.Cmd {
	if ed == nil || !ed.IsOpen() || ed.ReadOnly() {
		m.Feedback.NotifyInfo("Open an editable file first.")
		return nil
	}
	if !ed.HasSelection() {
		m.Feedback.NotifyInfo("Select text to format.")
		return nil
	}
	if _, ok := m.ws.(shellport.SelectionFormatter); !ok {
		m.Feedback.NotifyInfo("Selection formatting needs a connected language server.")
		return nil
	}
	if m.editor.selectionFormat != nil {
		m.Feedback.NotifyInfo("Selection formatting is already running.")
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	m.editor.selectionFormat = &selectionFormatState{ed: ed, workspace: m.ws, generation: m.workspaces.switchGen.Load(), revision: ed.Revision(), path: ed.FilePath(), selections: ed.SourceSelections(), policy: ed.Indentation(), ctx: ctx, cancel: cancel}
	m.Feedback.NotifyInfo("Formatting selection…")
	return m.syncSelectionFormatting()
}
func (m *App) selectionFormatCurrent(s *selectionFormatState) bool {
	return s != nil && m.editor.selectionFormat == s && s.workspace == m.ws && s.generation == m.workspaces.switchGen.Load() && m.EditorState != nil && m.EditorState.Editor == s.ed && s.ed.IsOpen() && !s.ed.ReadOnly() && s.ed.FilePath() == s.path && s.ed.Revision() == s.revision && s.ed.Indentation() == s.policy && slices.Equal(s.ed.SourceSelections(), s.selections)
}
func (e *editorFeature) cancelSelectionFormatting() {
	if s := e.selectionFormat; s != nil {
		s.cancel()
		e.selectionFormat = nil
	}
}
func (m *App) syncSelectionFormatting() tea.Cmd {
	s := m.editor.selectionFormat
	if s == nil {
		return nil
	}
	if !m.selectionFormatCurrent(s) {
		m.editor.cancelSelectionFormatting()
		return nil
	}
	if s.ctx.Err() != nil {
		m.editor.cancelSelectionFormatting()
		m.Feedback.NotifyInfo("Selection formatting timed out. Try again.")
		return nil
	}
	if s.result != nil {
		m.finishSelectionFormatting(*s.result)
		return nil
	}
	if s.loading {
		return nil
	}
	source, ready := s.ed.CurrentInsightSource()
	if !ready {
		return nil
	} // ordinary edit queue flushes first
	s.source = source
	s.loading = true
	in := insight.LSPFormattingRequest{Source: source, Options: insight.LSPFormattingOptions{TabSize: s.policy.Size, InsertSpaces: s.policy.Style != indentation.Tabs}}
	for _, r := range s.selections {
		a, b := min(r.Anchor, r.Cursor), max(r.Anchor, r.Cursor)
		if a != b {
			in.Ranges = append(in.Ranges, insight.LSPFormattingSpan{Start: a, End: b})
		}
	}
	port := s.workspace.(shellport.SelectionFormatter)
	return m.clientIOCommand(s.ctx, func(ctx context.Context) tea.Msg {
		result, err := port.RequestSelectionFormatting(ctx, in)
		return selectionFormatResult{s, result, err}
	})
}
func (m *App) applySelectionFormatting(msg selectionFormatResult) {
	if !m.selectionFormatCurrent(msg.owner) {
		return
	}
	msg.owner.result = &msg
	m.finishSelectionFormatting(msg)
}

func (m *App) finishSelectionFormatting(msg selectionFormatResult) {
	s := msg.owner
	if !m.selectionFormatCurrent(s) {
		return
	}
	if msg.err == nil {
		generation, version := m.ws.LSPMgr().ContextCursor(s.path)
		// A fast reply may precede its context topic. Retain it until that exact
		// publication arrives; do not reject valid work or apply it speculatively.
		if generation == "" || generation == msg.result.Boundary.Source.WorkspaceGeneration && version < msg.result.Boundary.Context.Generation {
			return
		}
		if generation != msg.result.Boundary.Source.WorkspaceGeneration || version > msg.result.Boundary.Context.Generation {
			m.editor.cancelSelectionFormatting()
			m.Feedback.NotifyInfo("The language server changed. Format the selection again.")
			return
		}
	}
	defer m.editor.cancelSelectionFormatting()
	if msg.err != nil {
		m.Feedback.NotifyErrorDetail("Could not format the selection. Check the language server and try again.", msg.err.Error())
		return
	}
	if s.ctx.Err() != nil || msg.result.Boundary.Source != s.source || !s.ed.MatchesInsightSource(s.source) {
		return
	}
	if msg.result.Unsupported {
		m.Feedback.NotifyInfo("This language server cannot format selections. Use Format Document if needed.")
		return
	}
	if len(msg.result.Edits) == 0 {
		m.Feedback.NotifyInfo("No formatting changes were needed.")
		return
	}
	if err := s.ed.ApplySourceEdits(s.revision, msg.result.Edits); err != nil {
		m.Feedback.NotifyErrorDetail("Could not apply formatting. Select the text and try again.", err.Error())
		return
	}
	m.Feedback.NotifyInfo("Formatted selection.")
}
