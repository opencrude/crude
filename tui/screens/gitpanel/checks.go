package gitpanel

import (
	"crude/workspace/gitrepo"

	"crude/tui/screens/gitdiff"
	"crude/tui/ui"
)

// ChangeRow is one row of Changes with the rows that an action on it takes:
// the row alone, or every checked row of its kind when it is checked itself.
type ChangeRow struct {
	Root    string // empty in the list of one repository
	Change  gitrepo.Change
	Checked bool
	Stale   bool // its repository could not be read, so nothing may change it
	Sets    []RepositoryChangeSet
}

// Paths lists the files of every set.
func (row ChangeRow) Paths() []string {
	var paths []string
	for _, set := range row.Sets {
		paths = append(paths, changePaths(set.Changes)...)
	}
	return paths
}

// ChangeListID is the change list that is shown: one repository or all of them.
func (panel *Panel) ChangeListID() ui.ComponentID {
	if panel.allChanges {
		return AllChangesID
	}
	return ListID
}

// ChangeRowAt returns the change at a row of the shown list.
func (panel *Panel) ChangeRowAt(localY int) (ChangeRow, bool) {
	if !panel.allChanges {
		change, ok := panel.ChangeAt(localY)
		return panel.ChangeRow("", change), ok
	}
	list := panel.allList
	index := list.scroll.Offset() + localY
	if localY < 0 || index >= len(list.entries) || list.entries[index].header {
		return ChangeRow{}, false
	}
	item := list.entries[index]
	row := panel.ChangeRow(list.groups[item.group].Root, item.change)
	row.Stale = list.groups[item.group].Stale
	return row, true
}

// ChangeRow describes a change of the shown list. root is empty in the list of
// one repository.
func (panel *Panel) ChangeRow(root string, change gitrepo.Change) ChangeRow {
	row := ChangeRow{Root: root, Change: change, Sets: []RepositoryChangeSet{{Root: root, Changes: []gitrepo.Change{change}}}}
	staged := change.Area == gitrepo.AreaStaged
	alike := func(other gitrepo.Change) bool { return (other.Area == gitrepo.AreaStaged) == staged }
	if root != "" {
		row.Checked = panel.allList.checked[root][gitdiff.ChangeKey(change)]
		if row.Checked {
			row.Sets = panel.allList.checkedSets(alike)
		}
		return row
	}
	row.Checked = panel.ChangeChecked(change)
	if row.Checked {
		sections := []section{sectionChanges, sectionUntracked}
		if staged {
			sections = []section{sectionStaged}
		}
		row.Sets = []RepositoryChangeSet{{Changes: panel.list.checkedChanges(sections...)}}
	}
	return row
}

// SetRowChecked checks or clears one row, as its check box does.
func (panel *Panel) SetRowChecked(row ChangeRow, on bool) {
	if row.Root == "" {
		panel.SetChangeChecked(row.Change, on)
		return
	}
	panel.allList.check(row.Root, gitdiff.ChangeKey(row.Change), row.Change.Area, on)
	panel.syncCommit()
}

// AnyChecked reports whether the shown list has a checked row.
func (panel *Panel) AnyChecked() bool {
	if panel.allChanges {
		return panel.allList.checkedWorking+panel.allList.checkedIndex > 0
	}
	return panel.list.anyChecked()
}

// CheckAllChanges checks every file that is not staged, as Ctrl+A does.
func (panel *Panel) CheckAllChanges() {
	if panel.allChanges {
		panel.allList.setStageSelection(true)
		return
	}
	panel.list.setStageSelection(true)
}

// ClearChecks clears every check of the shown list, as Esc does.
func (panel *Panel) ClearChecks() {
	if panel.allChanges {
		panel.allList.setStageSelection(false)
		return
	}
	clear(panel.list.checked[:])
	panel.syncCommit()
}
