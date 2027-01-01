package gitpanel

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/rendering"
	"crude/tui/screens/gitdiff"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/workspace/gitrepo"
)

func twoCommits(changes ...gitrepo.Change) gitrepo.Snapshot {
	state := snapshot(changes...)
	state.Head = "aaa111"
	state.RecentCommits = []gitrepo.CommitSummary{{Hash: "aaa111", Subject: "First subject"}, {Hash: "bbb222", Subject: "Second subject"}}
	return state
}

// Changes and History are two tabs at every width. Each one has the whole
// panel, keeps its selection while the other is open, and opens its items in a
// main tab.
func TestChangesAndHistoryAreSeparateTabs(t *testing.T) {
	for _, width := range []int{142, 60} {
		p := New(nil)
		state := twoCommits(working("first.go"), working("second.go"))
		p.SetSnapshot(state)
		p.SetMessage("keep draft")
		h, text := mount(t, p, width, 18)
		if !strings.Contains(text, "Changes 2") || !strings.Contains(text, "second.go") || strings.Contains(text, "Second subject") || h.Component(HistoryID) != nil {
			t.Fatalf("width %d: Changes shows the log:\n%s", width, text)
		}
		list := p.list.Bounds()
		if r := changeClick(h, list.X+10, list.Y+2); r.Action == nil || r.Action.ID != ActionReview || r.Action.Payload != gitdiff.ChangeKey(state.Changes[1]) {
			t.Fatalf("width %d: a click did not open the second file: %+v", width, r.Action)
		}
		if r := h.Handle(key('2', "2")); r.Action == nil || r.Action.ID != ActionLogEnter || p.Mode() != ModeHistory {
			t.Fatalf("width %d: 2 did not open History: %+v", width, r.Action)
		}
		h.MarkLayout()
		text = repaint(h, width, 18)
		if !strings.Contains(text, "Second subject") || strings.Contains(text, "second.go") || strings.Contains(text, "keep draft") || h.Component(ListID) != nil {
			t.Fatalf("width %d: History shows the changes:\n%s", width, text)
		}
		log := p.history.Bounds()
		if log.X != 0 || !p.CommitDetailsShown() && log.W < width-ui.ScrollbarWidth {
			t.Fatalf("width %d: the log has %+v", width, log)
		}
		h.Focus(HistoryID)
		if r := h.Handle(tea.KeyPressMsg{Code: tea.KeyDown}); r.Action != nil {
			t.Fatalf("width %d: moving loaded a commit: %+v", width, r.Action)
		}
		if p.CommitDetailsShown() {
			// The commit is on show beside the log; the first click selects it.
			if r := changeClick(h, log.X+8, log.Y); r.Action != nil && r.Action.ID == ActionOpenCommit {
				t.Fatalf("width %d: the first click opened %+v", width, r.Action)
			}
		}
		if r := changeClick(h, log.X+8, log.Y); r.Action == nil || r.Action.ID != ActionOpenCommit || r.Action.Payload.(gitrepo.CommitSummary).Hash != "aaa111" {
			t.Fatalf("width %d: a click did not open the first commit: %+v", width, r.Action)
		}
		p.SetMode(ModeChanges)
		h.MarkLayout()
		if text = repaint(h, width, 18); !strings.Contains(text, "keep draft") {
			t.Fatalf("width %d: the draft is gone:\n%s", width, text)
		}
		if change, _ := p.SelectedChange(); change.Path != "second.go" {
			t.Fatalf("width %d: the selection moved to %q", width, change.Path)
		}
	}
}

// A wide panel has the files on the left. Everything that commits them is on
// the right: the branch with its remote, the message and the actions.
func TestCommitHalfStandsBesideTheFiles(t *testing.T) {
	p := New(theme.DefaultDark())
	state := twoCommits(staged("a.go"), working("b.go"))
	state.Upstream, state.Remotes = "origin/main", []string{"origin"}
	p.SetSnapshot(state)
	p.SetMessage("Ship it")
	h, text := mount(t, p, 150, 20)
	files, _ := h.ScreenRect(ListID)
	for _, id := range []ui.ComponentID{FetchID, PullID, PushID, AmendID, GenerateID, CommitRecentID, MessageID, CommitID, CommitPushID, CommitOptionsID} {
		if r, ok := h.ScreenRect(id); !ok || r.Empty() || r.X <= files.X+files.W {
			t.Errorf("%s is not beside the files: %+v", id, r)
		}
	}
	for _, id := range []ui.ComponentID{SelectAllID, StageSelectedID, ReviewID} {
		if r, ok := h.ScreenRect(id); !ok || r.Empty() || r.X+r.W > files.X+files.W {
			t.Errorf("%s is not above the files: %+v", id, r)
		}
	}
	if t.Failed() {
		t.Fatal(text)
	}
	message, _ := h.ScreenRect(MessageID)
	if message.H < 8 {
		t.Errorf("the message has %d of the 18 rows", message.H)
	}
	// One column at each edge: the message, the rows above and below it end
	// together.
	for _, id := range []ui.ComponentID{PushID, CommitOptionsID} {
		if r, _ := h.ScreenRect(id); r.X+r.W != message.X+message.W {
			t.Errorf("%s ends at %d and the message at %d", id, r.X+r.W, message.X+message.W)
		}
	}
	for _, id := range []ui.ComponentID{AmendID, CommitID} {
		if r, _ := h.ScreenRect(id); r.X != message.X {
			t.Errorf("%s starts at %d and the message at %d", id, r.X, message.X)
		}
	}
	for id, action := range map[ui.ComponentID]string{CommitPushID: ActionCommitPush, CommitRecentID: ActionCommitRecent, CommitOptionsID: ActionCommitOptions, AmendID: ActionAmend} {
		if r := clickChangeControl(t, h, id); r.Action == nil || r.Action.ID != action {
			t.Errorf("%s sent %+v", id, r.Action)
		}
	}
	// Tab goes from the files to the message, not back over the branch.
	h.Focus(ListID)
	var order []ui.ComponentID
	for range 4 {
		h.Handle(tea.KeyPressMsg{Code: tea.KeyTab})
		order = append(order, h.Focused())
	}
	if order[0] != AmendID || order[1] != MessageID || order[2] != CommitID || order[3] != CommitPushID {
		t.Errorf("Tab order after the files: %v", order)
	}
}

// Without room beside the files the same form stands above them.
func TestCommitFormStandsAboveTheFilesInANarrowPanel(t *testing.T) {
	p := New(theme.DefaultDark())
	p.SetSnapshot(twoCommits(working("a.go")))
	p.SetMessage("Ship it")
	const both = minChangesWidth + 1 + minCommitWidth
	h, _ := mount(t, p, both-1, 20)
	files, _ := h.ScreenRect(ListID)
	message, _ := h.ScreenRect(MessageID)
	commit, _ := h.ScreenRect(CommitID)
	if files.W != both-1 || message.H != 1 || message.Y >= commit.Y || commit.Y >= files.Y || h.Component(DividerID) != nil {
		t.Fatalf("files %+v, message %+v, commit %+v", files, message, commit)
	}
	h.Resize(both, 20)
	h.Layout()
	if files, _ = h.ScreenRect(ListID); files.W != minChangesWidth {
		t.Fatalf("one more column does not fit both halves: files %+v", files)
	}
}

// Commit and push needs a branch with a remote.
func TestCommitAndPushNeedsARemoteBranch(t *testing.T) {
	for _, c := range []struct {
		name string
		edit func(*gitrepo.Snapshot)
		on   bool
	}{
		{"remote", func(*gitrepo.Snapshot) {}, true},
		{"no remote", func(s *gitrepo.Snapshot) { s.Remotes = nil }, false},
		{"detached", func(s *gitrepo.Snapshot) { s.Detached = true }, false},
		{"no change", func(s *gitrepo.Snapshot) { s.Changes = nil }, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := New(nil)
			state := twoCommits(staged("a.go"))
			state.Remotes = []string{"origin"}
			c.edit(&state)
			p.SetSnapshot(state)
			p.SetMessage("Ship it")
			h, _ := mount(t, p, 150, 20)
			if r := clickChangeControl(t, h, CommitPushID); (r.Action != nil) != c.on {
				t.Fatalf("sent %+v", r.Action)
			}
		})
	}
	p := New(nil)
	state := twoCommits(staged("a.go"))
	state.Remotes = []string{"origin"}
	p.SetSnapshot(state)
	h, _ := mount(t, p, 150, 20)
	if r := clickChangeControl(t, h, CommitPushID); r.Action != nil || !strings.Contains(repaint(h, 150, 20), "Write a commit message first") {
		t.Fatalf("an empty message: %+v", r.Action)
	}
}

// Amend borrows the message box. The draft comes back when the amend ends, by
// the person or because the commit was replaced.
func TestAmendBorrowsTheMessageBox(t *testing.T) {
	p := New(theme.DefaultDark())
	state := twoCommits(working("a.go"), working("b.go"))
	p.SetSnapshot(state)
	p.SetMessage("my draft")
	h, _ := mount(t, p, 150, 20)
	if r := clickChangeControl(t, h, AmendID); r.Action == nil || r.Action.ID != ActionAmend {
		t.Fatalf("Amend sent %+v", r.Action)
	}
	if p.Amending() || p.amend.Checked() {
		t.Fatal("Amend is on before the message arrived")
	}
	p.BeginAmend("other", "Wrong commit")
	if p.Amending() || p.Message() != "my draft" {
		t.Fatal("the message of another commit was taken")
	}
	p.BeginAmend("aaa111", "First subject")
	h.MarkLayout()
	text := repaint(h, 150, 20)
	if p.Message() != "First subject" || !p.amend.Checked() || !strings.Contains(text, "Amend last commit ]") {
		t.Fatalf("message %q:\n%s", p.Message(), text)
	}
	// The message alone is enough, and nothing is staged without a check.
	request, ok := p.CommitRequest()
	if !ok || !request.Amend || request.Head != "aaa111" || len(request.Paths) != 0 || len(request.Stage) != 0 {
		t.Fatalf("message only: %+v", request)
	}
	p.SetChangeChecked(state.Changes[0], true)
	h.MarkLayout()
	if text = repaint(h, 150, 20); !strings.Contains(text, "Stage 1 and amend with 1 file ]") {
		t.Fatalf("the label hides what the amend takes:\n%s", text)
	}
	if request, _ = p.CommitRequest(); strings.Join(request.Stage, ",") != "a.go" {
		t.Fatalf("checked file: %+v", request)
	}
	if r := clickChangeControl(t, h, AmendID); r.Action != nil || p.Amending() || p.Message() != "my draft" || p.amend.Checked() {
		t.Fatalf("Amend off: %+v, message %q", r.Action, p.Message())
	}
	p.BeginAmend("aaa111", "First subject")
	p.SetSnapshot(state) // a refresh alone changes nothing
	if !p.Amending() {
		t.Fatal("a refresh ended the amend")
	}
	state.Head = "ccc333"
	p.SetSnapshot(state)
	if p.Amending() || p.Message() != "my draft" {
		t.Fatalf("the replaced commit kept the box: %q", p.Message())
	}
	if request, _ = p.CommitRequest(); request.Amend {
		t.Fatalf("the next commit still amends: %+v", request)
	}
}

// Amend has no meaning on a detached commit, during a merge, or for more than
// one repository.
func TestAmendShowsOnlyWhereItCanRun(t *testing.T) {
	for name, edit := range map[string]func(*gitrepo.Snapshot){
		"detached":  func(s *gitrepo.Snapshot) { s.Detached = true },
		"no commit": func(s *gitrepo.Snapshot) { s.Head = "" },
		"merge":     func(s *gitrepo.Snapshot) { s.Operation = gitrepo.OperationMerge },
	} {
		p := New(nil)
		state := twoCommits(staged("a.go"))
		edit(&state)
		p.SetSnapshot(state)
		h, _ := mount(t, p, 150, 20)
		if h.Component(AmendID) != nil {
			t.Errorf("%s: Amend shows", name)
		}
	}
	p, _ := groupedChanges(2)
	h, _ := mount(t, p, 150, 20)
	for _, id := range []ui.ComponentID{AmendID, GenerateID, CommitPushID, CommitRecentID, CommitOptionsID} {
		if h.Component(id) != nil {
			t.Errorf("every repository: %s shows", id)
		}
	}
	if h.Component(CommitID) == nil || h.Component(MessageID) == nil {
		t.Error("every repository: no commit form")
	}
}

// A wide log is a table: subject, author and age start on fixed columns, and
// the search shares the row of the branch. The commit beside it has the hash.
func TestWideHistoryIsATable(t *testing.T) {
	p := New(theme.DefaultDark())
	state := twoCommits()
	p.SetSnapshot(state)
	p.SetMode(ModeHistory)
	now := time.Now()
	entries := []gitrepo.LogEntry{
		{Hash: "aaa111", ShortHash: "aaa111", Author: "Ada Cole", Subject: "Short", When: now.Add(-2 * time.Hour), Parents: []string{"bbb222"}},
		{Hash: "bbb222", ShortHash: "bbb222", Author: "Oluwaseun Afolabi-Adebayo", Subject: strings.Repeat("A long subject ", 12), When: now.AddDate(0, 0, -20)},
	}
	p.SetLog(entries, PrepareHistoryGraph(entries), "Current branch", false)
	h, text := mount(t, p, 140, 16)
	lines := strings.Split(text, "\n")
	search, _ := h.ScreenRect(HistorySearchID)
	if log, _ := h.ScreenRect(HistoryID); search.Y != log.Y-2 || !strings.Contains(lines[search.Y], "main") {
		t.Fatalf("the search and the branch are not on one row:\n%s", text)
	}
	column := func(row, value string) int {
		before, _, ok := strings.Cut(row, value)
		if !ok {
			t.Fatalf("no %q in %q", value, row)
		}
		return rendering.VisibleWidth(before)
	}
	first, second := lines[search.Y+2], lines[search.Y+3]
	if column(first, "Ada Cole") != column(second, "Oluwaseun") {
		t.Fatalf("the columns are not aligned:\n%s\n%s", first, second)
	}
	if end := func(row, age string) int { return column(row, age) + len(age) }; end(first, "2h") != end(second, "20d") {
		t.Fatalf("the ages do not end together:\n%s\n%s", first, second)
	}
	h.Resize(64, 16)
	if text = repaint(h, 64, 16); strings.Contains(text, "Ada Cole") || !strings.Contains(text, "aaa111") {
		t.Fatalf("a narrow log has the wrong columns:\n%s", text)
	}
	// A dock beside a wide sidebar has less room than a whole window. The files
	// of the commit stay, and the hash is with them.
	for _, width := range []int{80, 103} {
		h.Resize(width, 16)
		if text = repaint(h, width, 16); !p.CommitDetailsShown() || strings.Contains(text, "aaa111") || !strings.Contains(text, "2h") {
			t.Fatalf("%d columns do not show the files of the commit:\n%s", width, text)
		}
	}
}

func TestHistoryNamesItsRepository(t *testing.T) {
	p, groups := groupedChanges(2)
	state := snapshot()
	state.RepositoryRoot = groups[1].Root
	p.SetSnapshot(state)
	p.SetMode(ModeHistory)
	if _, text := mount(t, p, 146, 18); !strings.Contains(text, groups[1].Label) {
		t.Fatal(text)
	}
}
