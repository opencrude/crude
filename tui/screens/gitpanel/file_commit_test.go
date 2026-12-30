package gitpanel

import (
	"slices"
	"testing"

	"crude/tui/theme"
	"crude/workspace/gitrepo"
)

func TestCheckOnlyKeepsDraftAndStagedFiles(t *testing.T) {
	p := New(theme.DefaultDark())
	staged := gitrepo.Change{Path: "draft.txt", Area: gitrepo.AreaStaged}
	other := gitrepo.Change{Path: "other.txt", Area: gitrepo.AreaWorking}
	file := gitrepo.Change{Path: "work.txt", Area: gitrepo.AreaWorking}
	p.SetSnapshot(gitrepo.Snapshot{RepositoryRoot: "repo", Changes: []gitrepo.Change{other, file, staged}})
	p.SetMessage("Keep the draft")
	p.CheckAllChanges()
	if !p.CheckOnly(file.Path) || !p.ChangeChecked(file) || p.ChangeChecked(other) || p.ChangeChecked(staged) || p.Message() != "Keep the draft" || p.TakePendingFocus() != MessageID {
		t.Fatal("wrong checks, message or focus")
	}
	// Opening Changes starts discovery. Its first reply must not silently
	// widen this explicit file request to all repositories.
	p.SetRepositories([]RepositoryRow{{Root: "repo", Name: "repo"}, {Root: "other", Name: "other"}}, "")
	if p.AllRepositoryChanges() || !p.ChangeChecked(file) {
		t.Fatal("late repository discovery replaced the selected file")
	}
	if got := p.CommitPaths(); !slices.Equal(got, []string{staged.Path, file.Path}) {
		t.Fatalf("commit paths %v", got)
	}
	if p.CheckOnly("missing") || !p.ChangeChecked(file) {
		t.Fatal("a stale selection changed the checks")
	}
	if !p.CheckOnly(staged.Path) || !p.ChangeChecked(staged) || p.ChangeChecked(file) || !slices.Equal(p.CommitPaths(), []string{staged.Path}) {
		t.Fatal("staged-only selection added unstaged files")
	}
}

func TestCheckOnlyFoldedAndUntracked(t *testing.T) {
	p := New(theme.DefaultDark())
	staged := gitrepo.Change{Path: "draft.txt", Area: gitrepo.AreaStaged}
	work := gitrepo.Change{Path: staged.Path, Area: gitrepo.AreaWorking}
	untracked := gitrepo.Change{Path: "new.txt", Area: gitrepo.AreaUntracked}
	p.SetSnapshot(gitrepo.Snapshot{RepositoryRoot: "repo", Changes: []gitrepo.Change{staged, work, untracked}})
	p.list.folded[sectionChanges] = true
	p.SetAllRepositoryChanges(true)
	if !p.CheckOnly(work.Path) || !p.ChangeChecked(work) || p.ChangeChecked(staged) || p.AllRepositoryChanges() || p.list.folded[sectionChanges] {
		t.Fatal("did not select the working version")
	}
	if !p.CheckOnly(untracked.Path) || !p.ChangeChecked(untracked) || p.ChangeChecked(work) {
		t.Fatal("wrong untracked selection")
	}
}
