package viewmodel

import (
	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/gitdiff"
	"crude/tui/screens/gitpanel"
	"crude/tui/ui"
)

// gitChangeMenuAt is the menu of the changed file under the pointer in the
// Changes list: a right-click, or a long press on a phone.
func (m *App) gitChangeMenuAt(mouse tea.Mouse) *ui.ContextMenuState {
	if !m.gitPanelOpen() || m.git.panel.Mode() != gitpanel.ModeChanges {
		return nil
	}
	rect, ok := m.screenRectOf(gitpanel.ListID)
	if !ok || !rect.Contains(mouse.X, mouse.Y) {
		return nil
	}
	change, ok := m.git.panel.ChangeAt(mouse.Y - rect.Y)
	if !ok {
		return nil
	}
	return m.gitChangeMenu(change)
}

// gitChangeMenu lists the actions of one changed file. They are the actions
// of the file's row buttons, check box and keys, with the same rules, so a
// finger reaches every one of them without hover or a keyboard.
func (m *App) gitChangeMenu(change gitrepo.Change) *ui.ContextMenuState {
	run := func(action ui.Action) func() {
		return func() {
			if !m.gitPanelOpen() {
				return
			}
			cmd, _ := m.handleGitPanelAction(action)
			m.runDetachedAsyncCmd(cmd)
		}
	}
	items := []ui.ContextMenuItem{{Label: "Review changes", Action: run(ui.Action{ID: gitpanel.ActionReview, Payload: gitdiff.ChangeKey(change)})}}
	if change.AbsolutePath != "" {
		items = append(items, ui.ContextMenuItem{Label: "Open file", Action: run(ui.Action{ID: gitpanel.ActionOpenFile, Payload: change})})
	}
	switch change.Area {
	case gitrepo.AreaConflict:
		items = append(items, ui.ContextMenuItem{Label: "Mark resolved", Action: run(ui.Action{ID: gitpanel.ActionStage, Payload: []gitrepo.Change{change}})})
	case gitrepo.AreaStaged:
		items = append(items, ui.ContextMenuItem{Label: "Unstage", Action: run(ui.Action{ID: gitpanel.ActionUnstage, Payload: []gitrepo.Change{change}})})
	default:
		items = append(items, ui.ContextMenuItem{Label: "Stage", Action: run(ui.Action{ID: gitpanel.ActionStage, Payload: []gitrepo.Change{change}})})
	}
	if change.Area != gitrepo.AreaConflict {
		checked := m.git.panel.ChangeChecked(change)
		label := "Select"
		if checked {
			label = "Deselect"
		}
		items = append(items, ui.ContextMenuItem{Label: label, Action: func() {
			if !m.gitPanelOpen() {
				return
			}
			m.git.panel.SetChangeChecked(change, !checked)
			m.hostFor(m.git.panel.ID()).MarkLayout()
		}})
	}
	items = append(items, ui.ContextMenuItem{Label: "Copy path", Action: func() { m.copyToClipboard(change.Path) }})
	menu := ui.QuickMenu(change.Path, items...)
	if change.Area == gitrepo.AreaWorking {
		menu.Sections = append(menu.Sections, ui.ContextMenuSection{Items: []ui.ContextMenuItem{
			{Label: "Discard changes", Danger: true, Action: run(ui.Action{ID: gitpanel.ActionDiscard, Payload: change})},
		}})
		menu.Build()
	}
	return menu
}

// gitMoreMenu lists what a finger can do with one file or change of a diff.
// Each row runs the intent of the diff's own button; Discard is apart from
// the actions that lose nothing.
func (m *App) gitMoreMenu(more gitdiff.More, historical bool) *ui.ContextMenuState {
	var items, discard []ui.ContextMenuItem
	for _, item := range more.Items {
		intent := item.Intent
		intent.Historical = historical
		row := ui.ContextMenuItem{Label: item.Label, Action: func() { m.runDetachedAsyncCmd(m.handleGitFileIntent(intent)) }}
		if item.Op == gitdiff.OpDiscard || item.Op == gitdiff.OpDiscardHunk {
			discard = append(discard, row)
			continue
		}
		items = append(items, row)
	}
	menu := ui.QuickMenu(more.Title, items...)
	if len(discard) > 0 {
		menu.Sections = append(menu.Sections, ui.ContextMenuSection{Items: discard})
		menu.Build()
	}
	return menu
}
