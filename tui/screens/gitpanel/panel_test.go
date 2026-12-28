package gitpanel

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/tui/rendering"
	"crude/tui/screens/gitdiff"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

func snapshot(changes ...gitrepo.Change) gitrepo.Snapshot {
	return gitrepo.Snapshot{RepositoryRoot: "/repo", Branch: "main", Changes: changes}
}

func TestHistoryKeepsSubjectsReadableBeforeDates(t *testing.T) {
	panel := New(theme.DefaultDark())
	panel.SetMode(ModeHistory)
	rows := []gitrepo.LogEntry{{
		Hash: "abcdef012345", ShortHash: "abcdef01", Subject: "Routine history 56",
		When: time.Date(2024, 2, 2, 0, 0, 0, 0, time.UTC)}}
	panel.SetLog(rows, PrepareHistoryGraph(rows), "Current branch", false)
	host, _ := mount(t, panel, 33, 12)
	if paint := repaint(host, 33, 12); !strings.Contains(paint, "Routine history 56") || !strings.Contains(paint, "abcdef01") {
		t.Fatalf("the date took space needed by the subject and hash:\n%s", paint)
	}
}

func working(path string) gitrepo.Change {
	return gitrepo.Change{Path: path, AbsolutePath: "/repo/" + path, Area: gitrepo.AreaWorking, Code: "M"}
}

func staged(path string) gitrepo.Change {
	return gitrepo.Change{Path: path, AbsolutePath: "/repo/" + path, Area: gitrepo.AreaStaged, Code: "M"}
}

func mount(t *testing.T, panel *Panel, width, height int) (*ui.Host, string) {
	t.Helper()
	host := ui.NewHost(panel.th, panel)
	panel.SetFocusHandler(host.Focus, host.Focused)
	host.Resize(width, height)
	host.Layout()
	return host, repaint(host, width, height)
}

func repaint(host *ui.Host, width, height int) string {
	host.Layout()
	buf := surface.NewCellBuffer(width, height)
	host.Paint(buf)
	var text strings.Builder
	for row := range height {
		for column := range width {
			current := buf.Get(column, row)
			switch {
			case current.Content != "":
				text.WriteString(current.Content)
			case current.Char == 0:
				text.WriteByte(' ')
			case current.Width > 0:
				text.WriteRune(current.Char)
			}
		}
		text.WriteByte('\n')
	}
	return text.String()
}

func key(code rune, text string) tea.KeyPressMsg { return tea.KeyPressMsg{Code: code, Text: text} }

func TestDiscardIconTargetsWorkingFile(t *testing.T) {
	th := theme.DefaultDark()
	th.Tree.Config.UseNerdFont = new(true)
	panel := New(th)
	panel.SetSnapshot(snapshot(working("changed.go"), working("kept.go")))
	host, text := mount(t, panel, 140, 20)
	for y, row := range strings.Split(text, "\n") {
		if before, _, ok := strings.Cut(row, "\uf0e2"); ok && strings.Contains(row, "changed.go") {
			result := changeClick(host, rendering.VisibleWidth(before), y)
			if result.Action == nil || result.Action.ID != ActionDiscard || result.Action.Payload.(gitrepo.Change).Path != "changed.go" {
				t.Fatalf("undo arrow sent %+v", result.Action)
			}
			return
		}
	}
	t.Fatalf("no undo arrow on the working file:\n%s", text)
}

func TestPanelGroupsChangesAndPreviewsSelection(t *testing.T) {
	panel := New(theme.DefaultDark())
	panel.SetSnapshot(snapshot(staged("README.md"), working("src/main.go"), working("src/util.go")))
	panel.SetPrepared(gitdiff.PrepareChanges([]gitrepo.ChangeComparison{{
		Change:     staged("README.md"),
		Comparison: gitrepo.Comparison{Path: "README.md", Area: gitrepo.AreaStaged, Before: []byte("old\n"), After: []byte("new title\n"), BeforePresent: true, AfterPresent: true},
	}}))
	_, text := mount(t, panel, 140, 20)
	for _, want := range []string{"Changes 3", "History", "Branches", "main", "Staged  1", "Changes  2", "[ ] Select all", "Stage 2", "Review all", "main.go", "src", "Commit 1 staged file", "new title"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q:\n%s", want, text)
		}
	}
	for _, idle := range []string{"[ Stage 0 ]", "Stage selected", "Unstage selected"} {
		if strings.Contains(text, idle) {
			t.Fatalf("%q shows while nothing is checked:\n%s", idle, text)
		}
	}
	if strings.Index(text, "README.md") > strings.Index(text, "main.go") {
		t.Fatal("staged section must lead")
	}
}

func TestPanelSpaceChecksSelectionAndStagesOnlyOnRequest(t *testing.T) {
	panel := New(theme.DefaultDark())
	panel.SetSnapshot(snapshot(working("a.go"), working("b.go"), working("c.go")))
	host, _ := mount(t, panel, 140, 20)
	host.Focus(ListID)
	host.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
	result := host.Handle(key(tea.KeySpace, " "))
	if result.Action != nil || !strings.Contains(repaint(host, 140, 20), "[-] Select all") {
		t.Fatalf("Space did not just check the focused row: %+v", result.Action)
	}
	assertChangeAction(t, clickChangeControl(t, host, StageSelectedID), ActionStage, "b.go")
	// After staging b.go the cursor lands on the next change, not the top.
	panel.SetSnapshot(snapshot(staged("b.go"), working("a.go"), working("c.go")))
	if change, _ := panel.SelectedChange(); change.Path != "a.go" && change.Path != "c.go" {
		t.Fatalf("cursor jumped to %q", change.Path)
	}
	if change, _ := panel.SelectedChange(); change.Path == "b.go" {
		t.Fatal("cursor followed the staged file instead of staying in place")
	}
}

// assertNoChangeControl checks that a control which cannot act is not there.
func assertNoChangeControl(t *testing.T, h *ui.Host, id ui.ComponentID) {
	t.Helper()
	if r, ok := h.ScreenRect(id); ok && !r.Empty() {
		t.Fatalf("%s shows although it cannot act", id)
	}
}

func clickChangeControl(t *testing.T, h *ui.Host, id ui.ComponentID) ui.EventResult {
	t.Helper()
	r, ok := h.ScreenRect(id)
	if !ok || r.Empty() {
		t.Fatalf("control %s is not mounted", id)
	}
	return changeClick(h, r.X+r.W/2, r.Y)
}

func changeClick(h *ui.Host, x, y int) ui.EventResult {
	result := h.Handle(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	h.Handle(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
	return result
}

func assertChangeAction(t *testing.T, result ui.EventResult, action string, paths ...string) {
	t.Helper()
	if result.Action == nil || result.Action.ID != action {
		t.Fatalf("expected %s, got %+v", action, result.Action)
	}
	var actual []string
	for _, change := range result.Action.Payload.([]gitrepo.Change) {
		actual = append(actual, change.Path)
	}
	if strings.Join(actual, ",") != strings.Join(paths, ",") {
		t.Fatalf("%s acted on %v, want %v", action, actual, paths)
	}
}

func TestPanelCommitRequestIsTheVisibleSet(t *testing.T) {
	panel := New(theme.DefaultDark())
	panel.SetSnapshot(snapshot(staged("a.go"), working("b.go")))
	mount(t, panel, 140, 20)
	result := panel.HandleAction(ui.EventContext{}, ui.Action{ID: ActionCommit})
	if result.Action != nil {
		t.Fatal("empty message committed")
	}
	panel.SetMessage("Ship it")
	result = panel.HandleAction(ui.EventContext{}, ui.Action{ID: ActionCommit})
	request, ok := result.Action.Payload.(CommitRequest)
	if !ok || len(request.Stage) != 0 || len(request.Paths) != 1 || request.Paths[0] != "a.go" {
		t.Fatalf("staged commit request=%+v", result.Action)
	}
	if result := panel.HandleAction(ui.EventContext{}, ui.Action{ID: ActionCommit}); result.Action != nil {
		t.Fatal("a second commit started while the first is running")
	}
	panel.CompleteCommit(request)
	if panel.Message() != "" {
		t.Fatal("committed draft was not cleared")
	}

	panel.SetSnapshot(snapshot(working("b.go"), working("c.go")))
	panel.SetMessage("Everything")
	result = panel.HandleAction(ui.EventContext{}, ui.Action{ID: ActionCommit})
	request = result.Action.Payload.(CommitRequest)
	if strings.Join(request.Stage, ",") != "b.go,c.go" || strings.Join(request.Paths, ",") != "b.go,c.go" {
		t.Fatalf("commit-all request=%+v", request)
	}
}

// The checks decide what Commit records. The button counts exactly those
// files, and Generate describes them. It says "all" only without a choice.
func TestCommitRecordsTheStagedAndCheckedFiles(t *testing.T) {
	for _, c := range []struct {
		name         string
		changes      []gitrepo.Change
		check        []string
		label        string
		stage, paths string
	}{
		{"no choice", []gitrepo.Change{working("a"), working("b"), working("c")}, nil, "Stage and commit all 3 files", "a,b,c", "a,b,c"},
		{"two of four", []gitrepo.Change{working("a"), working("b"), working("c"), working("d")}, []string{"a", "b"}, "Stage and commit 2 files", "a,b", "a,b"},
		{"one", []gitrepo.Change{working("a"), working("b")}, []string{"b"}, "Stage and commit 1 file", "b", "b"},
		{"every file", []gitrepo.Change{working("a"), working("b")}, []string{"a", "b"}, "Stage and commit 2 files", "a,b", "a,b"},
		{"staged only", []gitrepo.Change{staged("a"), working("b")}, nil, "Commit 1 staged file", "", "a"},
		{"staged and checked", []gitrepo.Change{staged("a"), working("b"), working("c")}, []string{"c"}, "Stage 1 and commit 2 files", "c", "a,c"},
		{"both parts of one file", []gitrepo.Change{staged("a"), working("a"), working("b")}, []string{"a"}, "Stage 1 and commit 1 file", "a", "a"},
	} {
		t.Run(c.name, func(t *testing.T) {
			panel := New(theme.DefaultDark())
			panel.SetSnapshot(snapshot(c.changes...))
			panel.SetMessage("Ship it")
			host, _ := mount(t, panel, 140, 20)
			toggle := func(path string) {
				for index, item := range panel.list.entries {
					if !item.header && item.section != sectionStaged && item.change.Path == path {
						panel.list.selected = index
						host.Focus(ListID)
						host.Handle(key(tea.KeySpace, " "))
						return
					}
				}
				t.Fatalf("no row for %s", path)
			}
			for _, path := range c.check {
				toggle(path)
			}
			host.RefreshLayout()
			if text := repaint(host, 140, 20); !strings.Contains(text, c.label+" ]") {
				t.Errorf("no %q:\n%s", c.label, text)
			}
			if generate := panel.HandleAction(ui.EventContext{}, ui.Action{ID: ActionGenerate}).Action.Payload.(GenerateRequest); strings.Join(generate.Stage, ",") != c.stage {
				t.Errorf("Generate describes %v", generate.Stage)
			}
			request, ok := panel.CommitRequest()
			if !ok || strings.Join(request.Stage, ",") != c.stage || strings.Join(request.Paths, ",") != c.paths {
				t.Errorf("request=%+v", request)
			}
			for _, path := range c.check { // without a choice again
				toggle(path)
			}
			if again, _ := panel.CommitRequest(); len(c.check) != 0 && strings.Join(again.Paths, ",") == c.paths && c.name != "every file" && c.name != "both parts of one file" {
				t.Errorf("the checks went, the request stays: %+v", again)
			}
		})
	}
}

func TestPanelRefusesCommitWithConflicts(t *testing.T) {
	panel := New(theme.DefaultDark())
	conflict := gitrepo.Change{Path: "x.go", Area: gitrepo.AreaConflict, Code: "U"}
	panel.SetSnapshot(snapshot(staged("a.go"), conflict))
	panel.SetMessage("merge")
	if result := panel.HandleAction(ui.EventContext{}, ui.Action{ID: ActionCommit}); result.Action != nil {
		t.Fatal("commit allowed with unresolved conflicts")
	}
}

func TestPanelCleanTreeAndNarrowLayout(t *testing.T) {
	panel := New(theme.DefaultDark())
	panel.SetSnapshot(snapshot())
	_, text := mount(t, panel, 60, 16)
	if !strings.Contains(text, "Working tree clean") {
		t.Fatalf("clean state:\n%s", text)
	}
	panel.SetSnapshot(snapshot(working("a.go")))
	host, _ := mount(t, panel, 60, 16)
	if host.Component(PreviewID) != nil && !host.Component(PreviewID).Bounds().Empty() {
		t.Fatal("narrow panel must give the list the full width")
	}
	host.Focus(ListID)
	if result := host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter}); result.Action == nil || result.Action.ID != ActionReview {
		t.Fatalf("Enter must open the full review on narrow panels: %+v", result.Action)
	}
}

func TestPanelPreviewResizeKeepsChangesAndActionsInPlace(t *testing.T) {
	panel := New(nil)
	state := snapshot(working("version.txt"))
	state.Remotes, state.Upstream = []string{"origin"}, "origin/main"
	panel.SetSnapshot(state)
	panel.SetPrepared(gitdiff.PrepareChanges([]gitrepo.ChangeComparison{{
		Change: state.Changes[0],
		Comparison: gitrepo.Comparison{Path: "version.txt", Area: gitrepo.AreaWorking,
			Before: []byte("before\n"), After: []byte("after\n"), BeforePresent: true, AfterPresent: true, Fingerprint: "fixture"},
	}}))
	host, _ := mount(t, panel, 140, 18)
	host.Focus(ListID)
	sawPreview, sawListOnly := false, false
	var lastWidth, lastAction int
	for width := 126; width >= 37; width-- {
		host.Resize(width, 18)
		text := repaint(host, width, 18)
		if !strings.Contains(text, "version.txt") || !strings.Contains(text, "Commit message") || !strings.Contains(text, "Select all") {
			t.Fatalf("width %d lost the changes or draft:\n%s", width, text)
		}
		if width == 117 && (!strings.Contains(text, "[ Stage ]") || !strings.Contains(text, "[ Stage hunk ]")) {
			t.Fatalf("desktop dock lost the inline preview stage actions:\n%s", text)
		}
		list := panel.list.Bounds()
		preview := !panel.preview.Bounds().Empty()
		if preview && lastWidth != 0 && (list.W > lastWidth || lastWidth-list.W > 1) {
			t.Fatalf("at width %d the file list jumped from %d to %d columns", width, lastWidth, list.W)
		}
		if !preview && list.W != width {
			t.Fatalf("at width %d the file list has %d columns and nothing beside it", width, list.W)
		}
		line := strings.Split(text, "\n")[list.Y+1]
		label, _, found := strings.Cut(line, "[ ]")
		if !found {
			t.Fatalf("width %d lost the checkbox: %q", width, line)
		}
		action := len([]rune(label))
		if lastAction != 0 && action != lastAction {
			t.Fatalf("at width %d the checkbox jumped from %d to %d", width, lastAction, action)
		}
		lastWidth, lastAction = list.W, action
		sawPreview = sawPreview || !panel.preview.Bounds().Empty()
		sawListOnly = sawListOnly || panel.preview.Bounds().Empty()
	}
	if !sawPreview || !sawListOnly {
		t.Fatal("resize did not cross the inline preview boundary")
	}
	if result := host.Handle(key(tea.KeyEnter, "")); result.Action == nil || result.Action.ID != ActionReview {
		t.Fatalf("narrow list no longer opens full review: %+v", result.Action)
	}
}

func TestPanelCommitDraftUsesExtraRowsOnlyWhenNeeded(t *testing.T) {
	panel := New(nil)
	panel.SetSnapshot(snapshot(working("version.txt")))
	host, _ := mount(t, panel, 110, 22)
	if h := panel.messageBox.Bounds().H; h != 1 {
		t.Fatalf("empty draft uses %d rows, want 1", h)
	}
	if !host.Focus(MessageID) {
		t.Fatal("commit draft does not take focus")
	}
	host.Handle(tea.PasteMsg{Content: "Write summary\n\nExplain the change"})
	text := repaint(host, 110, 22)
	if !strings.Contains(text, "Write summary") || !strings.Contains(text, "Explain the change") {
		t.Fatalf("pasting a real multiline draft did not grow the field:\n%s", text)
	}
	panel.SetMessage("")
	host.RefreshLayout()
	repaint(host, 110, 22)
	if h := panel.messageBox.Bounds().H; h != 1 {
		t.Fatalf("cleared draft still uses %d rows, want 1", h)
	}
}

func TestPanelStreamsGeneratedMessageAndRestoresDraftOnFailure(t *testing.T) {
	panel := New(theme.DefaultDark())
	panel.SetSnapshot(snapshot(working("a.go")))
	host, _ := mount(t, panel, 140, 20)
	panel.SetMessage("my own draft")
	result := panel.HandleAction(ui.EventContext{}, ui.Action{ID: ActionGenerate})
	request, ok := result.Action.Payload.(GenerateRequest)
	if !ok || len(request.Stage) != 1 {
		t.Fatalf("generate with nothing staged must describe everything: %+v", result.Action)
	}
	panel.BeginWriting()
	panel.AppendWriting("Fix ")
	panel.AppendWriting("parser")
	text := repaint(host, 140, 20)
	if panel.Message() != "Fix parser" || !strings.Contains(text, "Errand is writing") || !strings.Contains(text, "[ Stop ]") {
		t.Fatalf("streaming state message=%q:\n%s", panel.Message(), text)
	}
	if result := panel.HandleAction(ui.EventContext{}, ui.Action{ID: ActionCommit}); result.Action != nil {
		t.Fatal("commit allowed while the message is still being written")
	}
	panel.FinishWriting("", context.Canceled)
	if panel.Message() != "my own draft" || panel.Writing() {
		t.Fatalf("stop did not restore the draft: %q", panel.Message())
	}
	panel.BeginWriting()
	panel.FinishWriting("Fix parser edge case", nil)
	if panel.Message() != "Fix parser edge case" || !strings.Contains(repaint(host, 140, 20), "[ Generate ]") {
		t.Fatal("finished draft was not installed")
	}
}

func TestPanelDividerDragsBetweenListAndPreview(t *testing.T) {
	panel := New(theme.DefaultDark())
	panel.SetSnapshot(snapshot(working("a.go")))
	host, _ := mount(t, panel, 140, 20)
	before := panel.splitter.Bounds().X
	bounds := panel.splitter.Bounds()
	host.Handle(tea.MouseClickMsg{X: bounds.X, Y: bounds.Y + 4, Button: tea.MouseLeft})
	host.Handle(tea.MouseMotionMsg{X: bounds.X + 12, Y: bounds.Y + 4, Button: tea.MouseLeft})
	host.Handle(tea.MouseReleaseMsg{X: bounds.X + 12, Y: bounds.Y + 4, Button: tea.MouseLeft})
	repaint(host, 140, 20)
	if after := panel.splitter.Bounds().X; after != before+12 {
		t.Fatalf("divider %d → %d, want +12", before, after)
	}
}

// The status row offers the controls the repository state needs, and the
// one that finishes a merge survives a narrow panel.
func TestStatusRowControlsFollowRepositoryState(t *testing.T) {
	panel := New(theme.DefaultDark())
	snapshot := gitrepo.Snapshot{RepositoryRoot: "/r", Branch: "main", Upstream: "origin/main", Ahead: 2, Behind: 1, Remotes: []string{"origin"}}
	panel.SetSnapshot(snapshot)
	labels := func() []string {
		panel.Layout(ui.LayoutContext{}, ui.Rect{W: 60, H: 20})
		var out []string
		for _, button := range panel.statusButtons() {
			if !button.Bounds().Empty() {
				out = append(out, button.Semantics().Label)
			}
		}
		return out
	}
	if got := strings.Join(labels(), ","); got != "Pull ↓1,Push ↑2" && got != "Fetch,Pull ↓1,Push ↑2" {
		t.Fatalf("sync controls = %q", got)
	}
	snapshot.Operation = gitrepo.OperationMerge
	snapshot.Changes = []gitrepo.Change{{Path: "a.go", Area: gitrepo.AreaConflict}}
	panel.SetSnapshot(snapshot)
	if got := strings.Join(labels(), ","); got != "Resolve 1,Abort" {
		t.Fatalf("conflict controls = %q", got)
	}
	snapshot.Changes = []gitrepo.Change{{Path: "a.go", Area: gitrepo.AreaStaged}}
	panel.SetSnapshot(snapshot)
	if got := strings.Join(labels(), ","); got != "Complete,Abort" {
		t.Fatalf("resolved controls = %q", got)
	}
	panel.SetRemoteBusy("Push")
	if got := strings.Join(labels(), ","); got != "Stop" {
		t.Fatalf("busy controls = %q", got)
	}
}

// Either side of the split view can be hidden and restored; the other side
// takes the whole width meanwhile.
func TestSplitSidesCollapseAndRestore(t *testing.T) {
	panel := New(theme.DefaultDark())
	panel.SetSnapshot(gitrepo.Snapshot{RepositoryRoot: "/r", Branch: "main", Changes: []gitrepo.Change{{Path: "a.go", Area: gitrepo.AreaWorking, Code: "M"}}})
	layout := func() { panel.Layout(ui.LayoutContext{}, ui.Rect{W: 140, H: 30}) }
	key := func(k string) {
		panel.Handle(ui.EventContext{}, ui.KeyEvent(tea.KeyPressMsg{Code: rune(k[0]), Text: k}))
		layout()
	}
	layout()
	if panel.list.Bounds().Empty() || panel.preview.Bounds().Empty() {
		t.Fatal("split view not showing both sides")
	}
	key("[")
	if !panel.list.Bounds().Empty() || panel.preview.Bounds().W < 130 {
		t.Fatalf("list not hidden: list=%v preview=%v", panel.list.Bounds(), panel.preview.Bounds())
	}
	key("[")
	key("]")
	if !panel.preview.Bounds().Empty() || panel.list.Bounds().W < 130 {
		t.Fatalf("preview not hidden: list=%v preview=%v", panel.list.Bounds(), panel.preview.Bounds())
	}
	key("]")
	if panel.list.Bounds().Empty() || panel.preview.Bounds().Empty() {
		t.Fatal("split view not restored")
	}
}

func TestPreparationAndHistoryFailureNeverLeaveLoadingText(t *testing.T) {
	panel := New(nil)
	panel.SetSnapshot(snapshot(working("a.txt")))
	panel.SetPreparationError(context.DeadlineExceeded)
	h, text := mount(t, panel, 140, 20)
	if strings.Contains(text, "Preparing diff") || strings.Contains(text, "deadline exceeded") ||
		!strings.Contains(text, "Could not read the file changes") || !strings.Contains(text, "timed out") {
		t.Fatalf("failed diff:\n%s", text)
	}
	panel.SetSnapshot(snapshot())
	panel.SetPrepared(nil)
	text = repaint(h, 140, 20)
	if strings.Contains(text, "Preparing diff") || !strings.Contains(text, "Working tree clean") {
		t.Fatalf("clean diff:\n%s", text)
	}
	panel.SetMode(ModeHistory)
	state := snapshot()
	state.RecentCommits = []gitrepo.CommitSummary{{Hash: "commit", ShortHash: "abc", Subject: "a commit"}}
	panel.SetSnapshot(state)
	panel.RequestEvidence("commit")
	panel.SetEvidenceError()
	_, text = mount(t, panel, 140, 20)
	if panel.evidenceLoading != "" || strings.Contains(text, "loading…") || !strings.Contains(text, "Could not read the changes") {
		t.Fatalf("history failure:\n%s", text)
	}
}

func TestHistoryGraphJoinsLoadedParentsWithoutMovingSelection(t *testing.T) {
	panel := New(nil)
	panel.SetSnapshot(snapshot())
	panel.SetMode(ModeHistory)
	row := func(hash string, parents ...string) gitrepo.LogEntry {
		return gitrepo.LogEntry{Hash: hash, Subject: hash, Parents: parents}
	}
	entries := []gitrepo.LogEntry{row("Merge topic", "Main change", "Topic change"), row("Main change", "Base"), row("Topic change", "Base"), row("Base")}
	panel.SetLog(entries[:2], PrepareHistoryGraph(entries[:2]), "Current branch", false)
	host, _ := mount(t, panel, 120, 18)
	panel.SetLog(entries, PrepareHistoryGraph(entries), "Current branch", true)
	for _, width := range []int{120, 60} {
		host.Resize(width, 18)
		text := repaint(host, width, 18)
		for _, want := range []string{"╭●╮  Merge topic", "├●│  Main change", "│ ├● Topic change", "╰●╯  Base"} {
			if !strings.Contains(text, want) {
				t.Fatalf("missing graph row %q at width %d:\n%s", want, width, text)
			}
		}
		if selected, ok := panel.SelectedCommit(); !ok || selected.Hash != "Merge topic" {
			t.Fatalf("pagination changed selection: %+v", selected)
		}
	}
	filtered := []gitrepo.LogEntry{entries[0], entries[3]}
	panel.SetLog(filtered, PrepareHistoryGraph(filtered), "Filtered", false)
	if text := repaint(host, 60, 18); strings.Contains(text, "╭●") || !strings.Contains(text, "●  Merge topic") {
		t.Fatalf("filtered graph invented an edge:\n%s", text)
	}
}

func TestNonRepositoryPreviewDoesNotClaimCleanOrPending(t *testing.T) {
	panel := New(nil)
	panel.SetSnapshot(gitrepo.Snapshot{})
	panel.SetPrepared(nil)
	_, text := mount(t, panel, 140, 20)
	if strings.Contains(text, "Preparing diff") || strings.Contains(text, "Working tree clean") || !strings.Contains(text, "not a Git repository") {
		t.Fatalf("non-repository state:\n%s", text)
	}
}

func TestUntrackedSectionFoldsWithoutChangingStageScope(t *testing.T) {
	p := New(theme.DefaultDark())
	fresh := working("new.txt")
	fresh.Area, fresh.Code = gitrepo.AreaUntracked, "U"
	p.SetSnapshot(snapshot(working("existing.txt"), fresh))
	host, text := mount(t, p, 70, 22)
	rows := strings.Split(text, "\n")
	row, col := -1, -1
	for y, line := range rows {
		if before, _, ok := strings.Cut(line, "Untracked"); ok {
			row = y
			col = len([]rune(before))
			break
		}
	}
	if row < 0 {
		t.Fatalf("missing Untracked group:\n%s", text)
	}
	host.Handle(tea.MouseClickMsg{X: col, Y: row, Button: tea.MouseLeft})
	text = repaint(host, 70, 22)
	if strings.Contains(text, "new.txt") || !strings.Contains(text, "existing.txt") {
		t.Fatal(text)
	}
	p.SetSnapshot(snapshot(working("existing.txt"), working("also.txt"), fresh))
	if strings.Contains(repaint(host, 70, 22), "new.txt") {
		t.Fatal("refresh unfolded group")
	}
	host.Focus(ListID)
	clickChangeControl(t, host, SelectAllID)
	assertChangeAction(t, clickChangeControl(t, host, StageSelectedID), ActionStage, "existing.txt", "also.txt", "new.txt")
	host.Focus(ListID)
	host.Handle(key(tea.KeyEnter, ""))
	if !strings.Contains(repaint(host, 70, 22), "new.txt") {
		t.Fatal("keyboard did not reopen section")
	}
}

func TestCheckboxOwnsThePaintedCellsAndLeavesScrollbarAlone(t *testing.T) {
	p := New(theme.DefaultDark())
	files := make([]gitrepo.Change, 40)
	for i := range files {
		files[i] = working(fmt.Sprintf("file-%02d", i))
	}
	p.SetSnapshot(snapshot(files...))
	h, _ := mount(t, p, 70, 20)
	h.Focus(ListID)
	text := repaint(h, 70, 20)
	rect, _ := h.ScreenRect(ListID)
	row := rect.Y + 1
	line := strings.Split(text, "\n")[row]
	prefix, _, ok := strings.Cut(line, "[ ]")
	if !ok {
		t.Fatal(line)
	}
	box := len([]rune(prefix))
	bar, _ := h.ScreenRect(p.list.bar.ID())
	for x := box; x < box+3; x++ {
		r := changeClick(h, x, row)
		if r.Action != nil {
			t.Fatalf("checkbox cell %d ran a command: %+v", x, r.Action)
		}
		want := "[x]"
		if (x-box)%2 != 0 {
			want = "[ ]"
		}
		if line := strings.Split(repaint(h, 70, 20), "\n")[row]; !strings.HasPrefix(line[box:], want) {
			t.Fatalf("checkbox cell %d did not toggle: %s", x, line)
		}
	}
	if h.HitTest(bar.X, row) != p.list.bar.ID() {
		t.Fatal("checkbox stole the scrollbar")
	}
}

func TestChangeCheckboxHeadersAndExactScopes(t *testing.T) {
	p := New(nil)
	fresh := working("new.txt")
	fresh.Area, fresh.Code = gitrepo.AreaUntracked, "??"
	conflict := working("conflict.txt")
	conflict.Area = gitrepo.AreaConflict
	state := snapshot(conflict, staged("same.txt"), working("same.txt"), working("other.txt"), fresh)
	p.SetSnapshot(state)
	h, _ := mount(t, p, 34, 20)
	row := func(offset int) int { r, _ := h.ScreenRect(ListID); return r.Y + offset }
	draw := func() []string { return strings.Split(repaint(h, 34, 20), "\n") }
	if !strings.Contains(strings.Join(draw(), "\n"), "[ ] Select all") {
		t.Fatal("missing Select all at the minimum list width")
	}
	assertNoChangeControl(t, h, StageSelectedID)
	assertNoChangeControl(t, h, UnstageSelectedID)
	first := row(0)
	changeClick(h, 2, row(5)) // Working copy of same.txt.
	lines := draw()
	if row(0) != first {
		t.Fatal("a check moved the list")
	}
	if !strings.HasPrefix(lines[row(4)], " [-]") || !strings.HasPrefix(lines[row(2)], " [ ]") {
		t.Fatalf("mixed working selection affected staged selection:\n%s", strings.Join(lines, "\n"))
	}
	assertChangeAction(t, clickChangeControl(t, h, StageSelectedID), ActionStage, "same.txt")
	changeClick(h, 2, row(4)) // Mixed section becomes all.
	if !strings.HasPrefix(draw()[row(4)], " [x]") {
		t.Fatal("section header did not select all")
	}
	changeClick(h, 2, row(4)) // All becomes none.
	draw()
	assertNoChangeControl(t, h, StageSelectedID)
	changeClick(h, 2, row(2)) // Staged section.
	draw()
	assertChangeAction(t, clickChangeControl(t, h, UnstageSelectedID), ActionUnstage, "same.txt")
	clickChangeControl(t, h, SelectAllID)
	draw()
	assertChangeAction(t, clickChangeControl(t, h, StageSelectedID), ActionStage, "same.txt", "other.txt", "new.txt")
	// A refresh does not select newly added files, and switching repositories
	// never carries over checks even for identical paths.
	state.Changes = append(state.Changes, working("appeared.txt"))
	p.SetSnapshot(state)
	if !strings.Contains(strings.Join(draw(), "\n"), "[-] Select all") {
		t.Fatal("new file was silently selected")
	}
	assertChangeAction(t, clickChangeControl(t, h, StageSelectedID), ActionStage, "same.txt", "other.txt", "new.txt")
	state.RepositoryRoot = "/other"
	p.SetSnapshot(state)
	h.MarkLayout()
	draw()
	assertNoChangeControl(t, h, StageSelectedID)
}

// One click on a row, or on a section, is enough to change what the next
// commit has.
func TestChangeRowsStageWithoutACheck(t *testing.T) {
	p := New(nil)
	fresh := working("new.txt")
	fresh.Area, fresh.Code = gitrepo.AreaUntracked, "??"
	p.SetSnapshot(snapshot(staged("ready.txt"), working("one.txt"), working("two.txt"), fresh))
	h, _ := mount(t, p, 72, 24)
	click := func(row, label string) ui.EventResult {
		t.Helper()
		find := func() (int, string) {
			for y, line := range strings.Split(repaint(h, 72, 24), "\n") {
				if strings.Contains(line, row) {
					return y, line
				}
			}
			t.Fatalf("no row %q", row)
			return 0, ""
		}
		y, _ := find()
		h.Handle(tea.MouseMotionMsg{X: 20, Y: y})
		_, line := find()
		before, _, ok := strings.Cut(line, "[ "+label+" ]")
		if !ok {
			t.Fatalf("%q has no %s: %q", row, label, line)
		}
		return changeClick(h, rendering.VisibleWidth(before)+2, y)
	}
	assertChangeAction(t, click("one.txt", "Stage"), ActionStage, "one.txt")
	assertChangeAction(t, click("new.txt", "Stage"), ActionStage, "new.txt")
	assertChangeAction(t, click("ready.txt", "Unstage"), ActionUnstage, "ready.txt")
	assertChangeAction(t, click("Changes  2", "Stage all"), ActionStage, "one.txt", "two.txt")
	assertChangeAction(t, click("Staged  1", "Unstage all"), ActionUnstage, "ready.txt")
	p.SetStatusStale(true)
	h.MarkLayout()
	if r := click("one.txt", "Stage"); r.Action != nil {
		t.Fatalf("a row acted on an old status: %+v", r.Action)
	}
}

func TestHistoryKeepsSyncCountsAndAlignedSubjects(t *testing.T) {
	panel := New(theme.DefaultDark())
	s := snapshot()
	s.Branch = strings.Repeat("long/", 13)
	s.Upstream = "origin/main"
	s.Head = "ours"
	s.Ahead = 12345
	s.Behind = 6789
	panel.SetSnapshot(s)
	panel.SetMode(ModeHistory)
	entries := []gitrepo.LogEntry{
		{Hash: "ours", Tracking: "local", Subject: "Local subject", Parents: []string{"base"}},
		{Hash: "theirs", Tracking: "incoming", Subject: "Other subject", Parents: []string{"base"}},
		{Hash: "base", Tracking: "shared", Subject: "Shared subject"},
	}
	panel.SetLog(entries, PrepareHistoryGraph(entries), "Current branch", false)
	host, _ := mount(t, panel, 120, 14)
	for _, w := range []int{120, 38, 28} {
		host.Resize(w, 12)
		text := repaint(host, w, 12)
		if !strings.Contains(text, "↑12345  ↓6789") || strings.Contains(text, "Synced") {
			t.Fatalf("%d: %s", w, text)
		}
		start := -1
		lines := strings.Split(text, "\n")
		for i, entry := range entries {
			row := lines[panel.history.Bounds().Y+i]
			left, _, found := strings.Cut(row, entry.Subject)
			if !found {
				t.Fatalf("missing %q at width %d: %s", entry.Subject, w, row)
			}
			pos := rendering.VisibleWidth(left)
			if start != -1 && start != pos {
				t.Fatalf("unaligned subjects at %d: %s", w, text)
			}
			start = pos
		}
	}
}

// On a phone each changed file is one touch row: a tap opens its review;
// once a file is checked a tap changes checks instead, and the selection
// actions show as touch buttons only while files are checked.
func TestPhoneChangesListIsTouchRows(t *testing.T) {
	th := theme.DefaultDark()
	panel := New(th)
	panel.SetSnapshot(snapshot(working("a.go"), working("b.go"), working("c.go")))
	host := ui.NewHost(th, panel)
	panel.SetFocusHandler(host.Focus, host.Focused)
	host.SetCoarsePointer(true)
	host.SetViewportWidth(45)
	host.Resize(45, 40)
	host.Layout()
	list, _ := host.ScreenRect(ListID)
	rowOf := func(path string) int {
		list, _ = host.ScreenRect(ListID) // the selection actions move it
		for y := 0; y < list.H; y++ {
			if change, ok := panel.ChangeAt(y); ok && change.Path == path {
				return list.Y + y
			}
		}
		t.Fatalf("no row for %s", path)
		return -1
	}
	// Every line of a touch row is the same file.
	first := rowOf("a.go")
	for line := range ui.PhoneTargetRows {
		if change, ok := panel.ChangeAt(first - list.Y + line); !ok || change.Path != "a.go" {
			t.Fatalf("line %d of a.go's row is %q", line, change.Path)
		}
	}
	tap := func(y int) ui.EventResult {
		res := host.Handle(tea.MouseClickMsg{X: list.X + 6, Y: y, Button: tea.MouseLeft})
		host.Handle(tea.MouseReleaseMsg{X: list.X + 6, Y: y, Button: tea.MouseLeft})
		host.Layout()
		return res
	}
	if r, ok := host.ScreenRect(StageSelectedID); ok && !r.Empty() {
		t.Fatalf("selection actions show with nothing checked: %+v", r)
	}
	res := tap(rowOf("b.go") + ui.PhoneTargetRows - 1)
	if res.Action == nil || res.Action.ID != ActionReview || res.Action.Payload != gitdiff.ChangeKey(working("b.go")) {
		t.Fatalf("a tap on b.go: %+v, want its review", res.Action)
	}
	panel.SetChangeChecked(working("a.go"), true)
	host.MarkLayout() // as the shell does after the menu's Select
	host.Layout()
	if !panel.ChangeChecked(working("a.go")) {
		t.Fatal("a.go is not checked")
	}
	stage, ok := host.ScreenRect(StageSelectedID)
	if !ok || stage.H != ui.PhoneTargetRows {
		t.Fatalf("Stage with a checked file: %+v (mounted %v), want a touch button", stage, ok)
	}
	if res := tap(rowOf("c.go") + 1); res.Action != nil && res.Action.ID == ActionReview {
		t.Fatal("a tap in selection mode opened a review")
	}
	if !panel.ChangeChecked(working("c.go")) {
		t.Fatal("a tap in selection mode did not check c.go")
	}
}

// A touch viewer slides rows that are out of view. They are the rows that a
// scroll shows, over their full width.
func TestPhoneChangesPaintAhead(t *testing.T) {
	th := theme.DefaultDark()
	panel := New(th)
	var changes []gitrepo.Change
	for i := range 30 {
		changes = append(changes, working(fmt.Sprintf("folder/file-%02d.go", i)))
	}
	panel.SetSnapshot(snapshot(changes...))
	host := ui.NewHost(th, panel)
	host.SetCoarsePointer(true)
	host.SetViewer(true) // it draws the scroll position itself
	host.SetViewportWidth(45)
	host.Resize(45, 40)
	host.Layout()
	paint := func() *surface.CellBuffer {
		buf := surface.NewCellBuffer(45, 40)
		host.Paint(buf)
		return buf
	}
	paint()
	found, ok := host.AheadArea()
	if !ok || found.Painter.ID() != ListID {
		t.Fatalf("the changes are not painted ahead: %+v", found)
	}
	step, first := found.Scroll.Step(), 4*found.Scroll.Step()
	ahead := surface.NewCellBuffer(found.Area.W, found.Area.H)
	host.PaintAhead(found, ahead, first, found.Area.H)
	if !found.Painter.AheadReady(first) || found.Painter.AheadReady(31*step) {
		t.Fatal("the rows that have content are wrong")
	}
	found.Scroll.ScrollTo(first / step)
	host.Layout()
	buf, status := paint(), false
	for y := range found.Area.H {
		for x := range found.Area.W {
			want, got := buf.Get(found.Area.X+x, found.Area.Y+y), ahead.Get(x, y)
			if want.Char != got.Char || want.Content != got.Content {
				t.Fatalf("(%d, %d) is %q ahead and %q on the screen", x, y, got.Char, want.Char)
			}
			status = status || got.Char == 'M'
		}
	}
	if !status {
		t.Fatal("the rows have no status")
	}
}

// Stage follows the same rule as Commit: the checked files, or every one that
// is not staged while nothing is checked. Checks on staged files are a choice
// too, so Stage then takes nothing.
func TestStageTakesTheCheckedFilesOrAll(t *testing.T) {
	p := New(nil)
	p.SetSnapshot(snapshot(staged("a"), working("b"), working("c"), working("d")))
	h, text := mount(t, p, 140, 20)
	if !strings.Contains(text, "[ Stage all 3 ]") {
		t.Fatalf("no button for every file:\n%s", text)
	}
	assertChangeAction(t, clickChangeControl(t, h, StageSelectedID), ActionStage, "b", "c", "d")
	check := func(path string) {
		p.SelectChange(gitdiff.ChangeKey(working(path)))
		h.Focus(ListID)
		h.Handle(key(tea.KeySpace, " "))
	}
	check("c")
	if text = repaint(h, 140, 20); !strings.Contains(text, "[ Stage 1 ]") || !strings.Contains(text, "Stage 1 and commit 2 files") {
		t.Fatalf("the buttons do not follow the check:\n%s", text)
	}
	assertChangeAction(t, clickChangeControl(t, h, StageSelectedID), ActionStage, "c")
	check("c")
	p.SelectChange(gitdiff.ChangeKey(staged("a")))
	h.Handle(key(tea.KeySpace, " "))
	repaint(h, 140, 20)
	assertNoChangeControl(t, h, StageSelectedID)
	assertChangeAction(t, clickChangeControl(t, h, UnstageSelectedID), ActionUnstage, "a")
}

// Every button on the right of the Changes pane ends on one column, clear of
// the scrollbar, whether the list scrolls or not.
func TestChangesButtonsShareOneRightEdge(t *testing.T) {
	for _, count := range []int{2, 60} {
		p := New(theme.DefaultDark())
		changes := []gitrepo.Change{staged("a.go")}
		for i := range count {
			changes = append(changes, working(fmt.Sprintf("file-%02d.go", i)))
		}
		state := snapshot(changes...)
		state.Upstream, state.Remotes = "origin/main", []string{"origin"}
		p.SetSnapshot(state)
		h, _ := mount(t, p, 140, 24)
		end := func(id ui.ComponentID) int {
			r, ok := h.ScreenRect(id)
			if !ok || r.Empty() {
				t.Fatalf("%s is not on the screen", id)
			}
			return r.X + r.W
		}
		list, _ := h.ScreenRect(ListID)
		want := list.X + list.W - ui.ScrollbarWidth - 1
		if got := []int{end(PushID), end(MessageID), end(ReviewID)}; got[0] != want || got[1] != want || got[2] != want {
			t.Fatalf("%d files: push, message and review end at %v, want %d", count, got, want)
		}
		for index := range p.list.entries {
			for i, action := range p.list.rowActions(index) {
				if last := len(p.list.rowActions(index)) - 1; i == last && list.X+action.X+action.W != want {
					t.Fatalf("%d files: row %d ends at %d, want %d", count, index, list.X+action.X+action.W, want)
				}
			}
		}
		if count == 60 && p.list.bar.Bounds().Empty() {
			t.Fatal("fixture does not scroll")
		}
	}
}

// With files listed, the preview never says that the working tree is clean.
func TestPreviewOfASectionAsksForAFile(t *testing.T) {
	p := New(theme.DefaultDark())
	p.SetSnapshot(snapshot(staged("a.go"), working("b.go")))
	h, _ := mount(t, p, 140, 24)
	p.list.toggleSection(0)
	p.syncPreview()
	if text := repaint(h, 140, 24); strings.Contains(text, "Working tree clean") || !strings.Contains(text, "Select a file to see its changes.") {
		t.Fatalf("preview beside a section title:\n%s", text)
	}
}

func TestToolbarSaysWhenEveryFileIsStaged(t *testing.T) {
	p := New(theme.DefaultDark())
	p.SetSnapshot(snapshot(staged("a.go")))
	h, text := mount(t, p, 140, 24)
	if !strings.Contains(text, "All files are staged") {
		t.Fatalf("no state beside Review all:\n%s", text)
	}
	p.SetSnapshot(snapshot(staged("a.go"), working("b.go")))
	h.MarkLayout()
	if text := repaint(h, 140, 24); strings.Contains(text, "All files are staged") {
		t.Fatalf("an unstaged file is listed:\n%s", text)
	}
}
