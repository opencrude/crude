package viewmodel

import (
	"path/filepath"
	"slices"
	"testing"

	"crude/tui/ui"
	"crude/tui/viewstate"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"
)

func TestGitBranchFavoritesViewMemoryIsPrivateToExactWorktree(t *testing.T) {
	app := newFullTestApp(t)
	outer := t.TempDir()
	nested := filepath.Join(outer, "nested")
	branch := gitrepo.BranchSummary{Name: "work"}
	remote := gitrepo.BranchSummary{Name: "work", Remote: true}
	other := gitrepo.BranchSummary{Name: "main", Current: true}
	branches := []gitrepo.BranchSummary{other, remote, branch}
	before := app.viewMemoryMarks()
	app.git.branchFavorites.set(nested, branch.Name, true)
	if app.viewMemoryMarks() == before {
		t.Fatal("setting a favorite did not mark view memory dirty")
	}
	saved := app.captureViewMemory()
	app.git.branchFavorites.set(nested, branch.Name, false)
	app.installViewMemory(saved)
	favorites := &app.git.branchFavorites
	if !slices.Equal(favorites.order(nested, branches), []gitrepo.BranchSummary{branch, other, remote}) ||
		!slices.Equal(favorites.order(outer, branches), branches) || favorites.has(nested, remote) {
		t.Fatalf("restored favorite was not limited to local branch in %q: %+v", nested, favorites.capture())
	}
	if !slices.Equal(branches, []gitrepo.BranchSummary{other, remote, branch}) {
		t.Fatal("favorites reordered the repository's published snapshot")
	}
	app.installViewMemory(viewstate.Memory{})
	if favorites.has(nested, branch) {
		t.Fatal("the next view memory inherited a favorite")
	}
}

func TestEditorLineHistoryRefusesDirtyAndChangedSelection(t *testing.T) {
	app, _ := newInputContractEditorApp(t, "main.go")
	ed := app.EditorState.Editor
	lineHistory := func() (ui.ContextMenuItem, bool) {
		menu := app.buildEditorContextMenu(tea.Mouse{})
		git, _ := contextMenuItem(menu, "Git")
		return contextMenuItem(git.Submenu, "Show line history")
	}
	if _, ok := lineHistory(); ok {
		t.Fatal("line history appeared without a selection")
	}
	ed.SetSelection(0, 0, 0, 7)
	item, ok := lineHistory()
	if !ok || item.Disabled || item.Action == nil {
		t.Fatalf("saved selection line history item = %+v, found %t", item, ok)
	}
	ed.SetSelection(0, 0, 0, 4)
	before := app.git.lineHistory.sequence
	item.Action()
	if app.git.lineHistory.sequence != before || app.git.lineHistory.cancel != nil {
		t.Fatal("a stale selection started a Git read")
	}
	ed.ApplyFormatted("changed\n")
	ed.SetSelection(0, 0, 0, 4)
	item, ok = lineHistory()
	if !ok || !item.Disabled || item.Action != nil || item.Detail != "Save the file first" {
		t.Fatalf("dirty selection line history item = %+v, found %t", item, ok)
	}
}
