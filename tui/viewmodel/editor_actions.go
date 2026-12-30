package viewmodel

import (
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/editor"
	"crude/tui/screens/markdownview"
	"crude/tui/ui"
	"crude/types/insight"
	"crude/workspace/docsave"
)

func (m *App) runEditorAction(ed *editor.Editor, token string, id ui.ActionID) tea.Cmd {
	if m.EditorState == nil || m.EditorState.Editor != ed || ed == nil || !ed.IsOpen() || ed.ActionToken() != token {
		m.Feedback.NotifyInfo("The editor changed. Select the command again.")
		return nil
	}
	cmd, _ := m.runEditorContextAction(id)
	return cmd
}

// A rendered view can edit ordinary text. Only operations on source syntax,
// source positions or the editor gutter require the code view.
func needsEditorSource(id ui.ActionID) bool {
	switch id {
	case "edit.blame", "edit.gotoLine", "edit.format", "edit.formatSelection", "edit.toggleComment",
		"edit.insertSnippet", "edit.expandAbbreviation", "edit.wrapAbbreviation", "ai.suggest",
		"lsp.definition", "lsp.typeDefinition", "lsp.implementation", "lsp.references", "lsp.signature",
		"lsp.codeActions", "lsp.inlayInspect", "lsp.inlayShow", "lsp.inlayRefresh", "lsp.rename",
		"lsp.outline", "lsp.hover", "lsp.completion", "lsp.nextError", "lsp.previousError",
		"git.lineHistory", "git.lineChanges", "git.rollback", "editor.diagnostics",
		"move.matchingBracket", "select.matchingBracket", "select.expand", "select.shrink",
		"select.nextOccurrence", "select.allOccurrences", "select.caretAbove", "select.caretBelow",
		"select.caretsAtLineEnds", "select.singleCaret", "select.cursorUndo", "select.cursorRedo",
		"view.indentation", "view.indentationDetect", "view.indentationInherit", "edit.indentToSpaces", "edit.indentToTabs":
		return true
	}
	return strings.HasPrefix(string(id), "view.fold") || strings.HasPrefix(string(id), "view.unfold")
}

// Switch the active tab in place, never reopen the file or move a sibling's
// caret. A split with focus on the source already shows the command target.
func (m *App) prepareEditorAction(id ui.ActionID) {
	if !needsEditorSource(id) {
		return
	}
	if m.activeNotebook() != nil {
		m.toggleNotebookSource()
		return
	}
	md := m.activeMarkdown()
	if md == nil || md.Mode() == markdownview.Source || md.Mode() == markdownview.Split && m.mainHost().Focused() != md.PreviewFocus() {
		return
	}
	ed := m.EditorState.Editor
	// Blame annotates the viewport, not just the caret. Preserve a reader's
	// scroll position even when the caret was left on an earlier page.
	top := -1
	if live := md.Live(); live != nil && id == "edit.blame" {
		first, last := live.VisibleOffsets()
		_, caret := ed.CaretOffsets()
		if last > first && (caret < first || caret > last) {
			top = ed.OffsetLine(first)
		}
	}
	m.setMarkdownMode(markdownview.Source)
	if top >= 0 {
		ed.ScrollToLine(float64(top))
	}
}

// editorMenuCommand binds a menu to the view and selection that opened it.
func (m *App) editorMenuCommand(ed *editor.Editor, token string, id ui.ActionID) func() {
	return func() { m.runDetachedAsyncCmd(m.runEditorAction(ed, token, id)) }
}

// editorSourceMenu retains the exact target of a menu command with a
// payload (a hunk, line or diagnostic) until the person chooses it.
func (m *App) editorSourceMenu(ed *editor.Editor, token string, id ui.ActionID, run func()) func() {
	return func() {
		if m.EditorState.Editor != ed || !ed.IsOpen() || ed.ActionToken() != token {
			return
		}
		m.prepareEditorAction(id)
		run()
	}
}

func (m *App) runNativeEditorAction(ed *editor.Editor, id ui.ActionID) tea.Cmd {
	m.closeCompletionPopup()
	m.closeSignatureHelp()
	if id == "edit.insertSnippet" {
		cmd, _ := m.requestTemplate(ed, false)
		return cmd
	}
	if id == "edit.wrapAbbreviation" {
		m.openAbbreviationWrap(ed)
		return nil
	}
	if id == "edit.expandAbbreviation" {
		if cmd, ok := m.requestAbbreviation(ed, nil); ok {
			return cmd
		}
		m.Feedback.NotifyInfo("No abbreviation at the caret.")
		return nil
	}
	if id == "edit.toggleComment" && !ed.ReadOnly() {
		if language, ok := ed.CommentsHere(); !ok {
			m.Feedback.NotifyInfo(language + " has no comments.")
			return nil
		}
	}
	return ed.HandleEvent(editor.ActionMsg{ID: id})
}

func (m *App) openEditorActions() tea.Cmd {
	if m.EditorState == nil || m.EditorState.Editor == nil || !m.EditorState.Editor.IsOpen() {
		return nil
	}
	ed := m.EditorState.Editor
	token := ed.ActionToken()
	model := newCommandPaletteModel(m.Theme, func(id string) tea.Cmd {
		m.overlayHost.Close(ui.OverlayCommandPalette)
		return m.runEditorAction(ed, token, ui.ActionID(id))
	}, m.actionRegistry)
	model.items = nil
	for _, action := range ui.EditorActions() {
		if ed.ReadOnly() && action.MutatesText {
			continue
		}
		model.items = append(model.items, cmdEntry{ID: string(action.ID), Label: action.Label, Shortcut: ui.FormatShortcut(m.actionRegistry.HintFor(action.ID)), Category: "Edit"})
	}
	model.applyFilter()
	_, cmd := m.openCommandPicker(model, "Editor actions")
	return cmd
}

// runEditorContextAction runs an editor action of the registry on the active
// editor. Its key and the command palette share this one owner.
func (m *App) runEditorContextAction(id ui.ActionID) (tea.Cmd, bool) {
	m.prepareEditorAction(id)
	m.closeEditorGhost()
	if _, native := ui.FindEditorAction(id); native {
		return m.runNativeEditorAction(m.EditorState.Editor, id), true
	}
	if m.handleMarkdownCommand(string(id)) {
		return nil, true
	}
	switch id {
	case "file.save":
		return m.requestActiveEditorSave(docsave.Manual), true
	case "edit.blame":
		m.toggleEditorBlame(m.EditorState.Editor)
		return nil, true
	case "edit.actions":
		return m.openEditorActions(), true
	case "edit.undo":
		m.EditorState.Editor.Undo()
		return nil, true
	case "edit.redo":
		m.EditorState.Editor.Redo()
		return nil, true
	case "edit.find":
		m.openFindReplace(false)
		return nil, true
	case "edit.replace":
		m.openFindReplace(true)
		return nil, true
	case "edit.gotoLine":
		m.openGoToLine()
		return nil, true
	case "lsp.rename":
		return m.startRenameCmd(), true
	case "lsp.outline":
		return m.requestDocumentSymbolsCmd(), true
	case "lsp.hover":
		return m.requestLSPHoverCmd(), true
	case "lsp.completion":
		return m.requestCompletionCmd(), true
	case "lsp.nextError":
		ed := m.EditorState.Editor
		if ed.CursorLine() == 0 && ed.CursorCol() == 0 && ed.FirstError() != nil {
			m.gotoFirstDiagnostic()
		} else {
			m.jumpToNextError()
		}
		return nil, true
	case "lsp.previousError":
		m.jumpToPrevError()
		return nil, true
	case "lsp.inlayShow", "lsp.inlayRefresh":
		m.setInlayViewHidden(false)
		return m.syncInlayHints(), true
	case "lsp.definition":
		return m.requestNavigationCmd(insight.LSPNavigationDefinition), true
	case "lsp.typeDefinition":
		return m.requestNavigationCmd(insight.LSPNavigationTypeDefinition), true
	case "lsp.implementation":
		return m.requestNavigationCmd(insight.LSPNavigationImplementation), true
	case "lsp.references":
		return m.requestNavigationCmd(insight.LSPNavigationReferences), true
	case "lsp.signature":
		return m.requestSignatureHelpCmd(), true
	case "lsp.codeActions":
		return m.requestCodeActionsCmd(), true
	case "ai.ask":
		return tea.Batch(m.askCrude(askAttach, false, "")...), true
	case "ai.suggest":
		return m.requestSuggestionNow(), true
	case "edit.format":
		return m.requestActiveEditorFormat(), true
	case "edit.formatProject":
		return m.requestProjectFormat(), true
	case "lsp.inlayInspect":
		return m.openInlayInspectorCmd(), true
	case "plan.addComment":
		return m.editPlanCommentAtCaret(), true
	case "plan.nextComment":
		m.stepPlanComment(true)
		return nil, true
	case "plan.previousComment":
		m.stepPlanComment(false)
		return nil, true
	}
	return nil, false
}
