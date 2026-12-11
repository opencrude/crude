package viewmodel

import (
	"context"

	tea "charm.land/bubbletea/v2"
	"crude/text/snippet"
	"crude/tui/editor"
	"crude/tui/ui"
	"crude/types/insight"
)

type templateLookupResult struct {
	editor     *editor.Editor
	generation uint64
	intent     editor.TemplateIntent
	automatic  bool
	rows       []snippet.Template
	err        error
}

type templateInsertionResult struct {
	templateLookupResult
	row  snippet.Template
	text string
	plan *insight.CompletionSnippet
}

func (m *App) requestTemplate(ed *editor.Editor, automatic bool) (tea.Cmd, bool) {
	intent, ok := ed.PrepareTemplate(m.ws.RootPath(), automatic)
	if !ok {
		return nil, false
	}
	m.closeCompletionPopup()
	state := &m.editor.abbreviation
	var tab *pendingEditorTab
	if automatic {
		tab = &pendingEditorTab{editor: ed, intent: intent}
	}
	ctx, sequence := state.beginRequest(tab)
	return m.clientIOCommand(ctx, func(ctx context.Context) tea.Msg {
		if ctx.Err() != nil {
			return nil
		}
		rows, err := intent.Rows(ctx)
		return templateLookupResult{editor: ed, generation: sequence, intent: intent, automatic: automatic, rows: rows, err: err}
	}), true
}

func (m *App) currentTemplate(result templateLookupResult) bool {
	return m.editor.abbreviation.generation == result.generation && m.EditorState.Editor == result.editor &&
		m.focusTarget() == FocusEditor && result.editor.TemplateStillCurrent(result.intent)
}

func (m *App) applyTemplateLookup(result templateLookupResult) tea.Cmd {
	if !m.currentTemplate(result) {
		return nil
	}
	state := &m.editor.abbreviation
	if len(result.rows) == 0 || result.err != nil {
		if result.automatic {
			if cmd, ok := m.requestAbbreviation(result.editor, state.tab); ok {
				return cmd
			}
			return m.interruptEditorAutomation(true)
		}
		state.cancelRequest()
		if result.err != nil {
			m.Feedback.NotifyError("Could not read the snippets.")
		} else {
			m.Feedback.NotifyInfo("No snippets match this file.")
		}
		return nil
	}
	if result.automatic && len(result.rows) == 1 {
		return m.requestTemplateInsertion(result, result.rows[0], state.tab)
	}
	state.cancelRequest()
	model := newCommandPaletteModel(m.Theme, func(id string) tea.Cmd {
		m.overlayHost.Close(ui.OverlayCommandPalette)
		if m.EditorState.Editor != result.editor || !result.editor.TemplateStillCurrent(result.intent) {
			return nil
		}
		for _, row := range result.rows {
			if row.ID == id {
				return m.chooseTemplate(result, row)
			}
		}
		return nil
	}, m.actionRegistry)
	model.items = nil
	model.searchPlaceholder = "search snippets"
	for _, row := range result.rows {
		label := row.Name
		if row.FileTemplate {
			label += " (replace file contents)"
		}
		model.items = append(model.items, cmdEntry{ID: row.ID, Label: label})
	}
	model.applyFilter()
	_, cmd := m.openCommandPicker(model, "Insert snippet")
	return cmd
}

const replaceFileTemplateOverlay ui.OverlayID = "editor-file-template-confirm"

func (m *App) chooseTemplate(result templateLookupResult, row snippet.Template) tea.Cmd {
	if !row.FileTemplate || result.editor.Value() == "" {
		return m.requestTemplateInsertion(result, row, nil)
	}
	frame := ui.BuildConfirmFrame(m.Theme, ui.ConfirmFrameSpec{
		Title: "Replace file contents", Question: "Replace this file with the selected template?",
		Detail: "You can undo this edit.", Severity: ui.ConfirmPromptWarning, Width: min(64, max(32, m.width-4)), FocusedIndex: 1,
		Buttons: []ui.ConfirmButtonSpec{{Label: "Replace", ActionID: ui.ConfirmActionYes}, {Label: "Cancel", ActionID: ui.ConfirmActionCancel}},
	})
	m.openOneShotConfirm(replaceFileTemplateOverlay, frame, func(index int) tea.Cmd {
		if index != 0 || m.EditorState.Editor != result.editor || !result.editor.TemplateStillCurrent(result.intent) {
			return nil
		}
		return m.requestTemplateInsertion(result, row, nil)
	})
	return nil
}

func (m *App) requestTemplateInsertion(result templateLookupResult, row snippet.Template, tab *pendingEditorTab) tea.Cmd {
	ctx, generation := m.editor.abbreviation.beginRequest(tab)
	result.generation = generation
	expand := func(clipboard *string) tea.Cmd {
		return m.clientIOCommand(ctx, func(ctx context.Context) tea.Msg {
			if ctx.Err() != nil {
				return nil
			}
			text, plan, err := result.intent.Expand(row, clipboard)
			current := result
			current.err = err
			return templateInsertionResult{templateLookupResult: current, row: row, text: text, plan: plan}
		})
	}
	if row.NeedsClipboard {
		// Read only for the chosen template, never while filtering or previewing.
		m.enqueueClipboardAsyncRequest(clipboardAsyncRequestMsg{operation: clipboardAsyncReadText, readResult: func(text string, err error) {
			if !m.currentTemplate(result) {
				return
			}
			if err != nil {
				m.Feedback.NotifyError("Could not read the clipboard for this snippet.")
				m.runDetachedAsyncCmd(m.interruptEditorAutomation(true))
				return
			}
			m.runDetachedAsyncCmd(expand(&text))
		}})
		return nil
	}
	return expand(nil)
}

func (m *App) applyTemplateInsertion(result templateInsertionResult) tea.Cmd {
	if !m.currentTemplate(result.templateLookupResult) {
		return nil
	}
	if result.err != nil {
		m.Feedback.NotifyError("Could not insert the snippet.")
		return m.interruptEditorAutomation(true)
	}
	if err := result.editor.ApplyTemplate(result.intent, result.row, result.text, result.plan); err != nil {
		m.Feedback.NotifyError("The snippet does not fit the current selection.")
		return m.interruptEditorAutomation(true)
	}
	m.editor.abbreviation.cancelRequest()
	m.adoptEditorSnippet(result.editor)
	return nil
}
