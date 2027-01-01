package gitpanel

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/theme"
	"crude/workspace/gitrepo"
)

func TestCommitFilesJoinSingleFolders(t *testing.T) {
	tree := PrepareCommitFiles([]gitrepo.CommitFile{
		{Path: "z.md", Added: 1}, {Path: "a/b/c/two.go", Added: 2}, {Path: "a/b/c/one.go", Removed: 3},
		{Path: "a.go"}, {Path: "tui/x.go"}, {Path: "tui/deep/only/y.go"},
	})
	var got []string
	for _, node := range tree.visible(nil) {
		got = append(got, strings.Repeat(">", node.depth)+node.rowID())
	}
	want := "a/b/c/ >a/b/c/one.go >a/b/c/two.go tui/ >tui/deep/only/ >>tui/deep/only/y.go >tui/x.go a.go z.md"
	if text := strings.Join(got, " "); text != want {
		t.Fatalf("tree\n%s\nwant\n%s", text, want)
	}
	if tree.added != 3 || tree.removed != 3 {
		t.Fatalf("+%d −%d", tree.added, tree.removed)
	}
	if rows := tree.visible(map[string]bool{"tui": true}); len(rows) != 6 {
		t.Fatalf("a closed folder leaves %d rows", len(rows))
	}
}

// The half beside the log names the files of the selected commit. Folders open
// and close with the arrow keys, and a file opens its own change.
func TestCommitDetailsOpenOneFile(t *testing.T) {
	p := New(theme.DefaultDark())
	p.SetSnapshot(twoCommits())
	p.SetMode(ModeHistory)
	h, _ := mount(t, p, 160, 30)
	commit, ok := p.WantedCommitDetails()
	if !ok || commit.Hash != "aaa111" {
		t.Fatalf("wanted %+v, %t", commit, ok)
	}
	p.BeginCommitDetails(commit)
	if _, again := p.WantedCommitDetails(); again {
		t.Fatal("the same commit is wanted twice")
	}
	files := []gitrepo.CommitFile{{Path: "app/one.go", Code: "M", Added: 2, Removed: 1}, {Path: "app/two.go", Code: "A", Added: 4}}
	p.SetCommitDetails(gitrepo.CommitOverview{Commit: gitrepo.CommitSummary{Hash: "bbb222"}}, PrepareCommitFiles(files[:1]))
	if len(p.CommitFileRows().Items()) != 0 {
		t.Fatal("the files of another commit show")
	}
	p.SetCommitDetails(gitrepo.CommitOverview{Commit: commit, Message: "First subject\n\nThe body.", Parents: []string{"bbb222"}, Files: files}, PrepareCommitFiles(files))
	h.MarkLayout()
	text := repaint(h, 160, 30)
	for _, want := range []string{"2 files", "+6", "−1", "app", "one.go", "two.go", "First subject", "The body."} {
		if !strings.Contains(text, want) {
			t.Fatalf("no %q:\n%s", want, text)
		}
	}
	h.Focus(CommitFilesID)
	h.Handle(tea.KeyPressMsg{Code: tea.KeyLeft})
	if rows := p.CommitFileRows().Items(); len(rows) != 1 {
		t.Fatalf("Left left %d rows", len(rows))
	}
	h.Handle(tea.KeyPressMsg{Code: tea.KeyRight})
	h.Handle(tea.KeyPressMsg{Code: tea.KeyRight})
	result := h.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	if result.Action == nil || result.Action.ID != ActionCommitFile {
		t.Fatalf("Enter on a file: %+v", result.Action)
	}
	if intent := result.Action.Payload.(CommitFileIntent); intent.Commit.Hash != "aaa111" || intent.Parent != "bbb222" || intent.File.Path != "app/one.go" {
		t.Fatalf("intent = %+v", intent)
	}
	h.Resize(70, 30)
	if repaint(h, 70, 30); p.CommitDetailsShown() {
		t.Fatal("a narrow panel has no room for two halves")
	}
}

func TestPullRangeLoadsBeforeHistoryLayout(t *testing.T) {
	p := New(theme.DefaultDark())
	p.SetSnapshot(twoCommits())
	p.SetMode(ModeHistory)
	p.SetPull(gitrepo.Pull{Base: "before", Tip: "aaa111", Commits: 2}, "")
	if pull, ok := p.WantedPullDetails(); !ok || pull.Tip != "aaa111" {
		t.Fatal("a pull must not need mouse motion to start its file read")
	}
}

func TestCompactProjectKeepsHistorySelection(t *testing.T) {
	p := New(theme.DefaultDark())
	p.SetSnapshot(twoCommits())
	p.SetMode(ModeHistory)
	h, _ := mount(t, p, 60, 21)
	before, _ := p.SelectedCommit()
	other := gitrepo.CommitSummary{Hash: "bbb222", ShortHash: "bbb222"}
	p.BrowseCommit(other)
	h.MarkLayout()
	repaint(h, 60, 21)
	if c, ok := p.WantedCommitDetails(); !ok || c.Hash != other.Hash {
		t.Fatalf("wrong commit: %v", c)
	}
	p.BeginCommitDetails(other)
	p.SetCommitDetails(gitrepo.CommitOverview{Commit: other}, CommitFiles{})
	asked, ok := p.WantedProjectFolder()
	if !ok {
		t.Fatal("missing project")
	}
	p.SetProjectFolder(asked, gitrepo.RevisionPage{Entries: []gitrepo.RevisionEntry{{Name: "notes.md"}}}, "")
	h.MarkLayout()
	if text := repaint(h, 60, 21); !strings.Contains(text, "notes.md") {
		t.Fatal(text)
	}
	h.Handle(tea.KeyPressMsg{Code: tea.KeyEsc})
	repaint(h, 60, 21)
	if c, _ := p.SelectedCommit(); c.Hash != before.Hash || p.CommitDetailsShown() {
		t.Fatalf("did not return to selected row: %v", c)
	}
}
