package gitpanel

import (
	"crude/tui/screens/gitdiff"
	"crude/workspace/gitrepo"
)

// CheckOnly selects this file for the next reviewed commit. Already staged
// paths remain part of that commit, as they do for a hand-checked change.
func (panel *Panel) CheckOnly(path string) bool {
	if path == "" || panel.Writing() || panel.Amending() {
		return false
	}
	var picked gitrepo.Change
	for _, change := range panel.snapshot.Changes {
		if change.Path != path || change.Area == gitrepo.AreaConflict {
			continue
		}
		// A second, unstaged version must be checked to include the saved file.
		picked = change
		if change.Area != gitrepo.AreaStaged {
			break
		}
	}
	if picked.Path == "" || !panel.SelectChange(gitdiff.ChangeKey(picked)) {
		return false
	}
	// The file is an explicit choice even before repository discovery ends.
	panel.scopeChosen = true
	panel.setAllChanges(false)
	panel.SetMode(ModeChanges)
	panel.ClearChecks()
	panel.SetChangeChecked(picked, true)
	panel.focusID(MessageID)
	return true
}
