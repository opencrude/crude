package viewmodel

import (
	"context"
	"errors"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/text/emmet"
	"crude/tui/editor"
	"crude/tui/ui"
)

type abbreviationState struct {
	engine     emmet.Engine
	generation uint64
	cancel     context.CancelFunc
	tab        *pendingEditorTab
}

// pendingEditorTab retains the plain input until an automatic lookup either
// produces its editor action or yields to a subsequent input.
type pendingEditorTab struct {
	editor *editor.Editor
	intent editor.TemplateIntent
}

func (s *abbreviationState) cancelRequest() {
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	s.tab = nil
	s.generation++
}

func (s *abbreviationState) beginRequest(tab *pendingEditorTab) (context.Context, uint64) {
	s.cancelRequest()
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel, s.tab = cancel, tab
	return ctx, s.generation
}

func (m *App) interruptEditorAutomation(keepTab bool) tea.Cmd {
	state := &m.editor.abbreviation
	tab := state.tab
	state.cancelRequest()
	if keepTab {
		return m.applyPlainEditorTab(tab)
	}
	return nil
}

func (m *App) applyPlainEditorTab(tab *pendingEditorTab) tea.Cmd {
	if tab == nil || m.EditorState == nil || m.EditorState.Editor != tab.editor || m.focusTarget() != FocusEditor ||
		!tab.editor.TemplateStillCurrent(tab.intent) {
		return nil
	}
	return tab.editor.HandleEvent(tea.KeyPressMsg{Code: tea.KeyTab})
}

type abbreviationResult struct {
	editor     *editor.Editor
	generation uint64
	intent     editor.AbbreviationIntent
	expansion  emmet.Expansion
	err        error
}

func (m *App) requestAbbreviation(ed *editor.Editor, tab *pendingEditorTab) (tea.Cmd, bool) {
	intent, ok := ed.PrepareAbbreviation()
	if !ok {
		return nil, false
	}
	m.closeCompletionPopup()
	state := &m.editor.abbreviation
	ctx, sequence := state.beginRequest(tab)
	return m.clientIOCommand(ctx, func(ctx context.Context) tea.Msg {
		expansion, err := intent.Expand(ctx, &state.engine)
		return abbreviationResult{editor: ed, generation: sequence, intent: intent, expansion: expansion, err: err}
	}), true
}

func (m *App) applyAbbreviation(result abbreviationResult) tea.Cmd {
	state := &m.editor.abbreviation
	if state.generation != result.generation {
		return nil
	}
	tab := state.tab
	state.cancelRequest()
	ed := result.editor
	if m.EditorState.Editor != ed || m.focusTarget() != FocusEditor || !ed.AbbreviationStillCurrent(result.intent) {
		return nil
	}
	if result.err != nil {
		if tab != nil {
			return m.applyPlainEditorTab(tab)
		}
		if errors.Is(result.err, emmet.ErrNoAbbreviation) {
			m.Feedback.NotifyInfo("No abbreviation at the caret.")
		} else {
			m.Feedback.NotifyError("Could not expand the abbreviation.")
		}
		return nil
	}
	if err := ed.ApplyAbbreviation(result.intent, result.expansion); err == nil {
		m.adoptEditorSnippet(ed)
	} else if tab != nil {
		return m.applyPlainEditorTab(tab)
	} else {
		m.Feedback.NotifyError("Could not expand the abbreviation.")
	}
	return nil
}

func (m *App) openAbbreviationWrap(ed *editor.Editor) {
	intent, request, ok := ed.PrepareAbbreviationWrap()
	if !ok {
		m.Feedback.NotifyInfo("Select markup text to wrap.")
		return
	}
	prompt := ui.NewTextPromptState(ui.TextPromptAbbreviation, "Wrap with abbreviation", "Abbreviation", "")
	anchor := m.anchorEditorPopover(ed, ui.TextPromptPopupWidth(prompt), ui.TextPromptPopupHeight(prompt), func() bool {
		return ed.TemplateStillCurrent(intent)
	})
	prompt.SubmitCommand = func(value string) (tea.Cmd, error) {
		if !anchor.current(m) {
			return nil, errors.New("the selection changed. Open Wrap with abbreviation again")
		}
		if strings.TrimSpace(value) == "" {
			return nil, errors.New("enter an abbreviation")
		}
		request.Abbreviation = value
		state := &m.editor.abbreviation
		ctx, generation := state.beginRequest(nil)
		result := templateLookupResult{editor: ed, intent: intent, generation: generation}
		return m.clientIOCommand(ctx, func(ctx context.Context) tea.Msg {
			expansion, err := state.engine.Expand(ctx, request)
			current := result
			current.err = err
			return templateInsertionResult{templateLookupResult: current, text: expansion.Text, plan: expansion.Snippet}
		}), nil
	}
	m.mountEditorTextPrompt(prompt, anchor)
}
