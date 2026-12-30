package viewmodel

import (
	tea "charm.land/bubbletea/v2"

	"crude/tui/editor"
	"crude/tui/ui"
	"crude/types/insight"
	"crude/workspace/docsave"
)

func (m *App) runEditorAction(ed *editor.Editor, token string, id ui.ActionID) tea.Cmd {
	if m.EditorState == nil || m.EditorState.Editor != ed || ed == nil || !ed.IsOpen() || ed.ActionToken() != token {
		m.Feedback.NotifyInfo("The editor changed. Select the command again.")
		return nil
	}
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
	m.closeEditorGhost()
	if _, native := ui.FindEditorAction(id); native {
		m.closeCompletionPopup()
		m.closeSignatureHelp()
		return m.EditorState.Editor.HandleEvent(editor.ActionMsg{ID: id}), true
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
