package viewmodel

import (
	"cmp"
	"path"
	"strings"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/gitdiff"
	"crude/tui/screens/gitpanel"
	"crude/tui/ui"
)

// gitChangeMenuAt is the menu of the changed file under the pointer in the
// Changes list: a right-click, or a long press on a phone.
func (m *App) gitChangeMenuAt(mouse tea.Mouse) *ui.ContextMenuState {
	if !m.gitPanelOpen() || !m.git.panel.ChangesVisible() {
		return nil
	}
	rect, ok := m.screenRectOf(m.git.panel.ChangeListID())
	if !ok || !rect.Contains(mouse.X, mouse.Y) {
		return nil
	}
	row, ok := m.git.panel.ChangeRowAt(mouse.Y - rect.Y)
	if !ok {
		return nil
	}
	return m.gitChangeMenu(row)
}

// gitChangeMenu lists the actions of one changed file. They are the actions
// of the file's row buttons, check box and keys, with the same rules, so a
// finger reaches every one of them without hover or a keyboard. On a checked
// file, Stage, Unstage and Copy take every checked file; what takes the one
// file then names it.
func (m *App) gitChangeMenu(row gitpanel.ChangeRow) *ui.ContextMenuState {
	change, paths := row.Change, row.Paths()
	run := func(id string, payload any) func() {
		return func() {
			if !m.gitPanelOpen() {
				return
			}
			cmd, _ := m.handleGitPanelAction(ui.Action{ID: id, Payload: payload})
			m.runDetachedAsyncCmd(cmd)
		}
	}
	name, count := "", ""
	if len(paths) > 1 {
		name, count = " "+gitRefStashSubject(path.Base(change.Path)), " "+gitCountNoun(len(paths), "file")
	}
	// The list of every repository names the worktree of each change.
	review, stage, unstage, discard := gitpanel.ActionReview, gitpanel.ActionStage, gitpanel.ActionUnstage, gitpanel.ActionDiscard
	reviewed, one := any(gitdiff.ChangeKey(change)), any(change)
	taken := any(row.Sets[0].Changes)
	if row.Root != "" {
		review, stage, unstage, discard = gitpanel.ActionOpenRepositoryChange, gitpanel.ActionStageRepositories, gitpanel.ActionUnstageRepositories, gitpanel.ActionDiscardRepositoryChange
		reviewed = gitpanel.RepositoryChange{Root: row.Root, Key: gitdiff.ChangeKey(change)}
		one = gitpanel.RepositoryChangeSet{Root: row.Root, Changes: []gitrepo.Change{change}}
		taken = row.Sets
	}
	items := []ui.ContextMenuItem{m.withMenuIcon(ui.CompareIcon, ui.ContextMenuItem{Label: "Review" + cmp.Or(name, " changes"), Action: run(review, reviewed)})}
	if change.AbsolutePath != "" {
		items = append(items, ui.ContextMenuItem{Label: "Open" + cmp.Or(name, " file"), FilePath: change.Path, Action: run(gitpanel.ActionOpenFile, change)})
		if len(paths) == 1 {
			items = append(items, m.desktopRevealItem(change.AbsolutePath, false), m.openInTerminalItem(change.AbsolutePath, false))
		}
	}
	switch {
	case row.Stale:
	case change.Area == gitrepo.AreaConflict:
		if row.Root == "" { // its repository resolves it
			items = append(items, ui.ContextMenuItem{Label: "Mark resolved", Action: run(stage, taken)})
		}
	case change.Area == gitrepo.AreaStaged:
		items = append(items, m.withMenuIcon(ui.UnstageIcon, ui.ContextMenuItem{Label: "Unstage" + count, Action: run(unstage, taken)}))
	default:
		items = append(items, m.withMenuIcon(ui.StageIcon, ui.ContextMenuItem{Label: "Stage" + count, Action: run(stage, taken)}))
	}
	copyLabel := "Copy path"
	if len(paths) > 1 {
		copyLabel = "Copy " + gitCountNoun(len(paths), "path")
	}
	items = append(items, m.withMenuIcon(ui.CopyIcon, ui.ContextMenuItem{Label: copyLabel, Action: func() { m.copyToClipboard(strings.Join(paths, "\n")) }}))
	items = append(items, m.gitPatchItems(row)...)
	menu := ui.QuickMenu(change.Path, items...)
	menu.Sections = append(menu.Sections, ui.ContextMenuSection{Items: m.gitCheckItems(row)})
	if change.Area == gitrepo.AreaWorking && !row.Stale {
		menu.Sections = append(menu.Sections, ui.ContextMenuSection{Items: []ui.ContextMenuItem{
			{Label: "Discard changes" + strings.Replace(name, " ", " in ", 1), Danger: true, Action: run(discard, one)},
		}})
	}
	menu.Build()
	return menu
}

// gitCheckItems are the check actions that every list with checks offers.
func (m *App) gitCheckItems(row gitpanel.ChangeRow) []ui.ContextMenuItem {
	change := func(apply func(*gitpanel.Panel)) func() {
		return func() {
			if m.gitPanelOpen() {
				apply(m.git.panel)
				m.hostFor(m.git.panel.ID()).MarkLayout()
			}
		}
	}
	var items []ui.ContextMenuItem
	if row.Change.Area != gitrepo.AreaConflict && !row.Stale {
		label := "Select"
		if row.Checked {
			label = "Deselect"
		}
		items = append(items, ui.ContextMenuItem{Label: label, Detail: "Space", Action: change(func(panel *gitpanel.Panel) { panel.SetRowChecked(row, !row.Checked) })})
	}
	items = append(items, ui.ContextMenuItem{Label: "Select all", Detail: "Ctrl+A", Action: change((*gitpanel.Panel).CheckAllChanges)})
	if m.git.panel.AnyChecked() {
		items = append(items, ui.ContextMenuItem{Label: "Clear selection", Detail: "Esc", Action: change((*gitpanel.Panel).ClearChecks)})
	}
	return items
}

// gitMoreMenu lists what a finger can do with one file or change of a diff.
// Each row runs the intent of the diff's own button; Discard is apart from
// the actions that lose nothing.
func (m *App) gitMoreMenu(more gitdiff.More, historical bool) *ui.ContextMenuState {
	var items, discard []ui.ContextMenuItem
	for _, item := range more.Items {
		intent := item.Intent
		intent.Historical = intent.Historical || historical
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
