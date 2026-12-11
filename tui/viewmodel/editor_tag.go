package viewmodel

import (
	"context"

	tea "charm.land/bubbletea/v2"
	"crude/tui/editor"
	"crude/types/insight"
)

// tagKeyWork orders the typed key and its followers behind one native analysis.
// The result can commit only against the original editor source and selection.
type tagKeyWork struct {
	editor    *editor.Editor
	intent    editor.TagEditIntent
	key       tea.KeyPressMsg
	followers []tea.KeyPressMsg
	cancel    context.CancelFunc
}

type tagKeyResult struct {
	work *tagKeyWork
	item *insight.CompletionItem
}

func (m *App) requestTagKey(key tea.KeyPressMsg) (tea.Cmd, bool) {
	ed := m.EditorState.Editor
	intent, ok := ed.PrepareTagEdit(key)
	if !ok {
		return nil, false
	}
	ctx, cancel := context.WithCancel(context.Background())
	work := &tagKeyWork{editor: ed, intent: intent, key: key, cancel: cancel}
	m.editor.tagKey = work
	return m.clientIOCommand(ctx, func(ctx context.Context) tea.Msg {
		plan, _ := intent.Plan(ctx)
		return tagKeyResult{work: work, item: plan}
	}), true
}

func (m *App) finishTagKey(work *tagKeyWork, item *insight.CompletionItem) tea.Cmd {
	if work == nil || m.editor.tagKey != work {
		return nil
	}
	m.editor.tagKey = nil
	work.cancel()
	ed := work.editor
	if m.EditorState.Editor != ed || m.focusTarget() != FocusEditor || !work.intent.StillCurrent(ed) {
		return nil
	}
	var cmds []tea.Cmd
	if item == nil || ed.ApplyCompletion(*item) != nil {
		cmds = append(cmds, ed.HandleEvent(work.key))
	}
	for _, next := range work.followers {
		_, cmd := m.dispatchKeyPress(next)
		cmds = append(cmds, cmd)
	}
	return tea.Batch(cmds...)
}

func (m *App) bufferTagKey(key tea.KeyPressMsg) (tea.Cmd, bool) {
	work := m.editor.tagKey
	if work == nil {
		return nil, false
	}
	if key.Mod&(tea.ModCtrl|tea.ModAlt|tea.ModSuper) == 0 && key.Code != tea.KeyEsc && len(work.followers) < 128 {
		if m.EditorState.Editor == work.editor && m.focusTarget() == FocusEditor && work.intent.StillCurrent(work.editor) {
			work.followers = append(work.followers, key)
			return nil, true
		}
	}
	// An unrelated command or focus gesture should not wait for a tag plan.
	return m.flushTagInput(), false
}

func (m *App) flushTagInput() tea.Cmd {
	work := m.editor.tagKey
	if work == nil {
		return nil
	}
	m.editor.tagKey = nil
	work.cancel()
	if m.EditorState.Editor != work.editor || !work.intent.StillCurrent(work.editor) {
		return nil
	}
	cmds := []tea.Cmd{work.editor.HandleEvent(work.key)}
	for _, next := range work.followers {
		cmds = append(cmds, work.editor.HandleEvent(next))
	}
	return tea.Batch(cmds...)
}
