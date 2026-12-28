package gitpanel

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/gitdiff"
	"crude/workspace/gitrepo"
)

func TestChangeAndCommitOpenFromTheSamePanel(t *testing.T) {
	p := New(nil)
	state := snapshot(working("first.go"), working("second.go"))
	state.RecentCommits = []gitrepo.CommitSummary{{Hash: "aaa111", Subject: "First subject"}, {Hash: "bbb222", Subject: "Second subject"}}
	p.SetSnapshot(state)
	h, text := mount(t, p, 142, 18)
	left, right := p.list.Bounds(), p.history.Bounds()
	if left.Empty() || right.Empty() || left.X+left.W >= right.X || !strings.Contains(text, "second.go") || !strings.Contains(text, "Second subject") || strings.Contains(text, "Preparing diff") {
		t.Fatalf("Changes and History are not side by side:\n%s", text)
	}
	h.Focus(HistoryID)
	if r := h.Handle(tea.KeyPressMsg{Code: tea.KeyDown}); r.Action != nil {
		t.Fatalf("moving loaded a commit: %+v", r.Action)
	}
	if r := changeClick(h, right.X+8, right.Y); r.Action == nil || r.Action.ID != ActionOpenCommit || r.Action.Payload.(gitrepo.CommitSummary).Hash != "aaa111" {
		t.Fatalf("click did not open the first commit: %+v", r.Action)
	}
	if r := changeClick(h, left.X+10, left.Y+2); r.Action == nil || r.Action.ID != ActionReview || r.Action.Payload != gitdiff.ChangeKey(state.Changes[1]) {
		t.Fatalf("click did not open the second file: %+v", r.Action)
	}
}

func TestCombinedPanelKeepsTheFocusedSideOnResize(t *testing.T) {
	p := New(nil)
	state := snapshot(working("first.go"), working("second.go"))
	state.RecentCommits = []gitrepo.CommitSummary{{Hash: "aaa111", Subject: "First subject"}, {Hash: "bbb222", Subject: "Second subject"}}
	p.SetSnapshot(state)
	p.SetMessage("keep draft")
	h, text := mount(t, p, 148, 18)
	if !strings.Contains(text, "Changes 2 & History") {
		t.Fatal(text)
	}
	h.Focus(HistoryID)
	h.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
	h.Resize(56, 12)
	text = repaint(h, 56, 12)
	if p.ChangesVisible() || !p.HistoryVisible() || !strings.Contains(text, "Second subject") || h.Focused() != HistoryID {
		t.Fatalf("history focus lost: %s\n%s", h.Focused(), text)
	}
	h.Resize(148, 18)
	repaint(h, 148, 18)
	if c, ok := p.SelectedCommit(); !ok || c.Hash != "bbb222" {
		t.Fatal("the commit selection moved")
	}
	h.Focus(ListID)
	h.Resize(48, 12)
	text = repaint(h, 48, 12)
	if p.HistoryVisible() || !p.ChangesVisible() || !strings.Contains(text, "keep draft") {
		t.Fatalf("working list or draft lost:\n%s", text)
	}
}

func TestGroupedOverviewNamesTheLogRepository(t *testing.T) {
	p, groups := groupedChanges(2)
	state := snapshot()
	state.RepositoryRoot = groups[1].Root
	p.SetSnapshot(state)
	p.SetHistorySearch("fix", 0)
	_, text := mount(t, p, 146, 18)
	if !strings.Contains(strings.Split(text, "\n")[p.history.Bounds().Y-2], groups[1].Label) || !strings.Contains(text, "All changes") {
		t.Fatal(text)
	}
}
