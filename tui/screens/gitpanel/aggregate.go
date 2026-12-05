package gitpanel

import (
	"fmt"

	"crude/workspace/gitrepo"

	"crude/tui/screens/gitdiff"
	"crude/tui/ui"
)

const (
	// ChangesScopeID toggles between changes in one worktree and all worktrees.
	ChangesScopeID ui.ComponentID = "gitpanel/changes-scope"
	// AllChangesID identifies the grouped workspace Changes list.
	AllChangesID ui.ComponentID = "gitpanel/all-changes"

	// ActionToggleChangesScope requests the other Changes scope.
	ActionToggleChangesScope = "gitpanel.toggle-changes-scope"
	// ActionOpenRepositoryChange opens a change in its owning worktree.
	ActionOpenRepositoryChange = "gitpanel.open-repository-change"
)

// RepositoryChange identifies a change by both its worktree and its path/area key.
type RepositoryChange struct{ Root, Key string }

// RepositoryChanges is one worktree's group in the workspace Changes list.
type RepositoryChanges struct {
	Root, Label string
	Changes     []gitrepo.Change
	Stale       bool
}

// AllRepositoryChanges reports whether the grouped Changes scope is selected.
func (panel *Panel) AllRepositoryChanges() bool { return panel.allChanges }

// SetAllRepositoryChanges switches scope without changing the open repository
// or its commit message. Review and mutation controls still belong to one repo.
func (panel *Panel) SetAllRepositoryChanges(all bool) {
	if all == panel.allChanges {
		return
	}
	panel.allChanges = all
	panel.syncTabs()
	label := "All repositories"
	if all {
		label = "Current repository"
	}
	panel.scope.SetLabel(label)
}

// SetAllChanges installs grouped rows only when their evidence changes. The
// progress text is separate so checking a clean repository cannot move focus.
func (panel *Panel) SetAllChanges(groups []RepositoryChanges, status string, rowsChanged bool) {
	panel.allChangesStatus = status
	if !rowsChanged {
		return
	}
	var rows []ui.ListItem
	for _, group := range groups {
		rows = append(rows, ui.ListItem{Label: group.Label, Header: true})
		for _, change := range group.Changes {
			key := gitdiff.ChangeKey(change)
			detail := change.Description
			if change.Area == gitrepo.AreaStaged {
				detail = "Staged · " + detail
			}
			rows = append(rows, ui.ListItem{ID: group.Root + "\x00" + key, Label: "  " + change.Path, FilePath: change.Path, Detail: detail, Payload: RepositoryChange{Root: group.Root, Key: key}})
		}
		if group.Stale {
			rows = append(rows, ui.ListItem{Label: "  Could not read changes. Press Ctrl+R to try again.", Disabled: true})
		}
	}
	panel.allList.SetItemsStable(rows)
}

func (panel *Panel) layoutAllChanges(ctx ui.LayoutContext, bounds ui.Rect) {
	bar := 0
	if panel.allBar.NeededForViewport(bounds.H) {
		bar = min(ui.ScrollbarWidth, bounds.W)
	}
	panel.allList.Layout(ctx, ui.Rect{X: bounds.X, Y: bounds.Y, W: bounds.W - bar, H: bounds.H})
	panel.allBar.Layout(ctx, ui.Rect{X: bounds.X + bounds.W - bar, Y: bounds.Y, W: bar, H: bounds.H})
}

// AllChangesStatus describes coverage separately from the rows it qualifies.
func AllChangesStatus(remaining, failed, changed int, discovering bool) string {
	switch {
	case discovering:
		return "Finding repositories…"
	case remaining != 0:
		return fmt.Sprintf("Checking %d…", remaining)
	case failed != 0:
		return fmt.Sprintf("%d unavailable", failed)
	case changed != 0:
		return "All changes"
	default:
		return "No changes"
	}
}
