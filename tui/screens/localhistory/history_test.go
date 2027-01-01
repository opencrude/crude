package localhistory

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/rendering"
	"crude/tui/screens/gitdiff"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/workspace/gitrepo"
	model "crude/workspace/localhistory"
)

func paint(t *testing.T, host *ui.Host, w, h int) string {
	t.Helper()
	host.Resize(w, h)
	host.MarkLayout()
	host.Layout()
	buf := surface.NewCellBuffer(w, h)
	host.Paint(buf)
	var text strings.Builder
	for y := range h {
		text.WriteString(plain(buf, y))
		text.WriteString("\n")
	}
	return text.String()
}

func plain(buf *surface.CellBuffer, y int) string {
	out := ""
	for x := 0; x < buf.Width(); x++ {
		c := buf.Get(x, y)
		if c.Char != 0 {
			out += string(c.Char)
		}
	}
	return out
}

// answer delivers msg as the plan of the dialog's current preview.
func answer(s *Screen, msg PlanMsg) {
	msg.Generation = s.Request().Generation
	s.Handle(ui.EventContext{}, ui.CustomEvent(msg))
}

func reviewPlan() PlanMsg {
	return PlanReady(model.RestorePlan{ID: "plan", Changes: []model.Change{
		{Path: "safe.go", Action: model.ChangeRestore, TextDiff: "--- a/safe.go\n+++ b/safe.go\n@@ -1 +1 @@\n-later\n+earlier\n"},
		{Path: "conflict.go", Action: model.ChangeRestore, ConflictReason: "changed later", ExactAllowed: true},
		{Path: "escape", Action: model.ChangeRestore, UnsafeReason: "link points outside the workspace"},
	}}, 0)
}

func TestRestorePreviewDividerResizesWithoutChangingChoices(t *testing.T) {
	s := New(theme.DefaultDark())
	host := ui.NewHost(theme.DefaultDark(), s)
	s.Begin(PreviewRequest{SnapshotID: "snap"})
	answer(s, reviewPlan())
	paint(t, host, 110, 24)
	x, y := s.diff.Bounds().X-1, s.list.Bounds().Y+1
	host.Handle(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	host.Handle(tea.MouseReleaseMsg{X: x - 10, Y: y, Button: tea.MouseLeft})
	if screen := paint(t, host, 110, 24); s.diff.Bounds().X != x-9 || !strings.Contains(screen, "[x] safe.go") || !strings.Contains(screen, "+ earlier") {
		t.Fatalf("drag must move the diff without changing the selected file:\n%s", screen)
	}
	paint(t, host, 72, 24)
	if s.diff.Bounds().X != 0 || s.diff.Bounds().Y <= s.list.Bounds().Y {
		t.Fatal("narrow review did not stack the list and diff")
	}
	paint(t, host, 110, 24)
	if s.diff.Bounds().X != x-9 {
		t.Fatal("responsive layout lost the wide split position")
	}
}

// The review shows every file with a check box and the selected file's diff.
// Space ticks files, E replaces a file that changed later, and only Restore
// applies; Cancel is focused, so a stray Enter on the action row never does.
func TestRestorePreviewChoosesFilesAndRestoresOnlyWithRestore(t *testing.T) {
	s := New(theme.DefaultDark())
	host := ui.NewHost(theme.DefaultDark(), s)
	s.Begin(PreviewRequest{SnapshotID: "snap", Heading: "Restore every file to Today 10:42?"})
	answer(s, reviewPlan())
	screen := paint(t, host, 110, 24)
	for _, want := range []string{"Restore every file to Today 10:42?", "[x] safe.go", "[ ] conflict.go", "cannot restore", "− later", "+ earlier", "Restore 1 file", "Cancel"} {
		if !strings.Contains(screen, want) {
			t.Fatalf("review is missing %q:\n%s", want, screen)
		}
	}
	if !s.selected["safe.go"] || s.selected["conflict.go"] || s.selected["escape"] {
		t.Fatalf("default selection=%v", s.selected)
	}
	host.Focus(ListID)
	host.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
	host.Handle(tea.KeyPressMsg{Code: 'e', Text: "e"})
	if !s.exact["conflict.go"] || !s.selected["conflict.go"] {
		t.Fatalf("exact=%v selected=%v", s.exact, s.selected)
	}
	screen = paint(t, host, 110, 24)
	if !strings.Contains(screen, "Later edits in 1 file will be lost") || !strings.Contains(screen, "Restore 2 files") {
		t.Fatalf("replacing a later edit is not called out:\n%s", screen)
	}
	host.Focus(ActionsID)
	if result := host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter}); result.Action != nil && result.Action.ID == ActionApply {
		t.Fatal("Enter on the focused Cancel restored files")
	}
	result := s.HandleAction(ui.EventContext{}, ui.Action{ID: barRestore})
	if result.Action == nil || result.Action.ID != ActionApply {
		t.Fatalf("Restore did not apply: %+v", result.Action)
	}
	request := result.Action.Payload.(ApplyRequest)
	if request.PlanID != "plan" || len(request.Choices) != 2 || !request.Choices[1].Exact {
		t.Fatalf("choices=%+v", request.Choices)
	}
	for range 3 {
		if again := s.HandleAction(ui.EventContext{}, ui.Action{ID: barRestore}); again.Action != nil {
			t.Fatal("a restore in flight allowed another restore")
		}
	}
}

func TestRestorePreviewStatesUseTheUsersWords(t *testing.T) {
	s := New(theme.DefaultDark())
	host := ui.NewHost(theme.DefaultDark(), s)
	s.Begin(PreviewRequest{Heading: "Undo “Bisi changed 2 files”?"})
	if screen := paint(t, host, 80, 16); !strings.Contains(screen, "Preparing the restore preview") || !strings.Contains(screen, "Cancel") {
		t.Fatalf("loading state:\n%s", screen)
	}
	answer(s, PlanMsg{Error: "the snapshot is no longer kept"})
	if screen := paint(t, host, 80, 16); !strings.Contains(screen, "the snapshot is no longer kept") || !strings.Contains(screen, "Close") {
		t.Fatalf("error state:\n%s", screen)
	}
	s.Begin(PreviewRequest{Heading: "Undo the changes of this message?"})
	answer(s, PlanMsg{Plan: model.RestorePlan{ID: "empty", MessageID: "m"}})
	if screen := paint(t, host, 80, 16); !strings.Contains(screen, "already undone") || strings.Contains(screen, "Restore") && strings.Contains(screen, "Restore files") {
		t.Fatalf("empty state:\n%s", screen)
	}
	for _, internal := range []string{"after_message", "snapshot_id", "plan"} {
		if strings.Contains(paint(t, host, 80, 16), internal) {
			t.Fatalf("the dialog shows internal text %q", internal)
		}
	}
}

func TestAppliedRestoreOffersUndoThroughItsSafetyCopy(t *testing.T) {
	s := New(theme.DefaultDark())
	host := ui.NewHost(theme.DefaultDark(), s)
	s.Handle(ui.EventContext{}, ui.CustomEvent(AppliedMsg{Result: model.RestoreResult{SafetySnapshotID: "safety", Paths: []string{"a", "b"}}}))
	if screen := paint(t, host, 80, 16); !strings.Contains(screen, "Restored 2 files.") || !strings.Contains(screen, "Undo this restore") {
		t.Fatalf("result state:\n%s", screen)
	}
	res := s.Handle(ui.EventContext{}, ui.KeyEvent(tea.KeyPressMsg{Code: 'u', Text: "u"}))
	if res.Action == nil || res.Action.ID != ActionPreview || res.Action.Payload.(PreviewRequest).SnapshotID != "safety" {
		t.Fatalf("undo action=%+v", res.Action)
	}
}

// An unresolved original restore allows only checking that request; a known
// partial restore keeps its safety Undo instead of a fresh Apply.
func TestRestoreFailureEvidenceGatesFurtherMutation(t *testing.T) {
	s := New(theme.DefaultDark())
	host := ui.NewHost(theme.DefaultDark(), s)
	answer(s, reviewPlan())
	if got := s.HandleAction(ui.EventContext{}, ui.Action{ID: barRestore}); got.Action == nil || got.Action.ID != ActionApply {
		t.Fatal("initial restore absent")
	}
	s.Handle(ui.EventContext{}, ui.CustomEvent(AppliedMsg{RequestID: "original", Error: "The reply did not arrive. Check the result before you restore again."}))
	s.Begin(PreviewRequest{SnapshotID: "other"})
	answer(s, reviewPlan())
	if got := s.HandleAction(ui.EventContext{}, ui.Action{ID: barRestore}); got.Action != nil {
		t.Fatalf("unresolved restore offered %q", got.Action.ID)
	}
	screen := paint(t, host, 80, 16)
	if !strings.Contains(screen, "Check the result") || strings.Contains(screen, "Restore 1 file") {
		t.Fatalf("unresolved restore screen:\n%s", screen)
	}
	if got := s.HandleAction(ui.EventContext{}, ui.Action{ID: barCheck}); got.Action == nil || got.Action.ID != ActionCheck || got.Action.Payload != "original" {
		t.Fatalf("check action=%+v", got.Action)
	}
	s.Handle(ui.EventContext{}, ui.CustomEvent(AppliedMsg{Result: model.RestoreResult{SafetySnapshotID: "safety", Paths: []string{"file"}}, Warning: "publication failed", Incomplete: true}))
	if s.requestID != "" || !strings.Contains(s.status, "The restore did not complete") {
		t.Fatalf("committed partial restore status=%q request=%q", s.status, s.requestID)
	}
	res := s.Handle(ui.EventContext{}, ui.KeyEvent(tea.KeyPressMsg{Code: 'u', Text: "u"}))
	if res.Action == nil || res.Action.ID != ActionPreview || res.Action.Payload.(PreviewRequest).SnapshotID != "safety" {
		t.Fatalf("committed partial restore lost its safety Undo: %+v", res.Action)
	}
}

// The timeline names what happened and who did it, never capture kinds or
// message identifiers; the filter names whose edits the list shows.
func TestPanelTimelineUsesUserLanguageAndFilter(t *testing.T) {
	tokens := ui.NewTokenSet(theme.DefaultDark())
	p := NewPanel(tokens)
	host := ui.NewHost(theme.DefaultDark(), p)
	now := time.Now()
	p.SetAgentNames(map[string]string{"a1": "Bisi"})
	p.BeginTimeline("")
	p.SetActivity([]float64{0, 1, 3, 0, 5})
	p.SetTimeline("", []model.Event{
		{ID: "e3", BaseID: "e2", CreatedAt: now.UnixNano(), Kind: "after_message", SessionID: "s", MessageID: "client-8bceda086ff50f2410d9", AgentIDs: []string{"a1"}, Paths: []string{"a.go", "b.go"}},
		{ID: "e2", BaseID: "e1", CreatedAt: now.Add(-time.Minute).UnixNano(), Kind: "external_change", Paths: []string{"c.go"}},
		{ID: "e1", CreatedAt: now.AddDate(0, 0, -1).UnixNano(), Kind: "baseline"},
	}, "3 changes recorded since Nov 26 · 3.0 MB on disk", "")
	screen := paint(t, host, 120, 14)
	if line := strings.Split(screen, "\n")[p.eventsBox.Bounds().Y]; !strings.HasPrefix(line, " Bisi changed") {
		t.Fatalf("timeline starts after the filter column: %q", line)
	}
	for _, want := range []string{"All changes ▾", "Bisi changed 2 files", "Changed outside agents · 1 file", "History started", "3 changes recorded", "Undo changes…", "Restore to here…"} {
		if !strings.Contains(screen, want) {
			t.Fatalf("timeline is missing %q:\n%s", want, screen)
		}
	}
	for _, internal := range []string{"client-8bceda", "external_change", "after_message"} {
		if strings.Contains(screen, internal) {
			t.Fatalf("timeline shows internal text %q:\n%s", internal, screen)
		}
	}
	host.Focus(EventsID)
	host.Handle(tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
	screen = paint(t, host, 120, 14)
	if strings.Count(screen, "[x]") != 3 || !strings.Contains(screen, "[ Copy 3 ]") || !strings.Contains(screen, "[ Clear ]") || strings.Contains(screen, "Undo changes…") || strings.Contains(screen, "Restore to here…") {
		t.Fatalf("timeline group must offer Copy and Clear, not a single restore:\n%s", screen)
	}
	for _, w := range []int{24, 40} {
		narrow := paint(t, host, w, 7)
		if !strings.HasPrefix(narrow, "[ All changes") || !strings.Contains(narrow, "3 selected") ||
			!strings.Contains(narrow, "[ Copy 3 ]  [ Clear ]") || !strings.Contains(narrow, "[x]") {
			t.Fatalf("selection controls or rows lost at %d:\n%s", w, narrow)
		}
	}
	paint(t, host, 120, 14)
	var copied string
	host.SetClipboardCopy(func(text string) tea.Cmd { copied = text; return nil })
	for _, action := range []string{ui.SelectionCopy, ui.SelectionClear} {
		button, ok := p.selection.ButtonBounds(action)
		if !ok || button.Empty() {
			t.Fatalf("missing selection action %s", action)
		}
		x := p.selection.Bounds().X + button.X + 2
		host.Handle(tea.MouseClickMsg{X: x, Y: 0, Button: tea.MouseLeft})
		host.Handle(tea.MouseReleaseMsg{X: x, Y: 0, Button: tea.MouseLeft})
		host.Layout()
	}
	if strings.Count(copied, "\n") != 2 || !strings.Contains(copied, "Bisi changed") || !strings.Contains(copied, "History started") || p.events.Marks().Count() != 0 || p.restore.Bounds().Empty() {
		t.Fatalf("copy or deselect failed: %q", copied)
	}
	p.SetMode(ModeAgent)
	p.SetAgent(AgentRef{SessionID: "s", AgentID: "a1", Name: "Bisi"})
	if screen = paint(t, host, 120, 14); !strings.Contains(screen, "Bisi's edits ▾") || !strings.Contains(screen, "Undo latest changes…") {
		t.Fatalf("agent filter:\n%s", screen)
	}
}

// Tab reaches every action in reading order: the filter and Kept for review,
// the row actions above a narrow list or in the preview heading of a wide
// one, and the list. Unavailable actions are skipped.
func TestPanelFocusOrderReachesEveryAction(t *testing.T) {
	p := NewPanel(ui.NewTokenSet(theme.DefaultDark()))
	host := ui.NewHost(theme.DefaultDark(), p)
	p.SetSafetyAvailable(true)
	p.BeginTimeline("")
	now := time.Now()
	p.SetTimeline("", []model.Event{
		{ID: "e2", BaseID: "e1", CreatedAt: now.UnixNano(), Kind: "external_change", Paths: []string{"c.go"}},
		{ID: "e1", CreatedAt: now.Add(-time.Hour).UnixNano(), Kind: "baseline"},
	}, "2 changes recorded", "")
	paint(t, host, 140, 20)
	want := []ui.ComponentID{FilterID, KeptID, EventsID, UndoButtonID, RestoreButtonID, PanelPreviewID}
	if got := p.FocusOrder(); strings.Join(ids(got), " ") != strings.Join(ids(want), " ") {
		t.Fatalf("wide focus order = %v, want %v", got, want)
	}
	want = []ui.ComponentID{FilterID, KeptID, UndoButtonID, RestoreButtonID, EventsID}
	for _, w := range []int{20, 32, 80} {
		screen := paint(t, host, w, 7)
		if got := p.FocusOrder(); strings.Join(ids(got), " ") != strings.Join(ids(want), " ") {
			t.Fatalf("narrow focus order = %v, want %v\n%s", got, want, screen)
		}
		if !strings.HasPrefix(screen, "[ All changes") || p.eventsBox.Bounds().H < 2 {
			t.Fatalf("narrow history lost the filter or list:\n%s", screen)
		}
	}
	// The baseline has nothing earlier to undo.
	p.SelectEvent("e1")
	paint(t, host, 80, 20)
	for _, id := range p.FocusOrder() {
		if id == UndoButtonID {
			t.Fatal("Tab reaches Undo changes on a point that cannot be undone")
		}
	}
}

func TestTimelineFoldsFilesAndKeepsChoicesOnlyForTheCurrentPoint(t *testing.T) {
	th := theme.DefaultDark()
	nerd := true
	th.Tree.Config.UseNerdFont = &nerd
	panel := NewPanel(ui.NewTokenSet(th))
	host := ui.NewHost(th, panel)
	files := gitdiff.PrepareComparisons([]gitrepo.Comparison{
		{Path: "src/one.go", After: []byte("firstChange\n"), AfterPresent: true, Historical: true},
		{Path: "src/two.css", After: []byte("secondChange\n"), AfterPresent: true, Historical: true},
	})
	panel.BeginPreview("one", "Changed two files", "Today", false)
	panel.SetPreview("one", files, "", "")
	panel.previewOnly = true // The history list has already opened the preview.
	for _, width := range []int{120, 76} {
		picture := func() string { return paint(t, host, width, 16) }
		click := func(label string) {
			t.Helper()
			for y, line := range strings.Split(picture(), "\n") {
				if x := strings.Index(line, label); x >= 0 {
					x = rendering.VisibleWidth(line[:x])
					host.Handle(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
					host.Handle(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
					return
				}
			}
			t.Fatalf("%q was not painted", label)
		}
		if text := picture(); !strings.Contains(text, "\ue627  one.go") || !strings.Contains(text, "\ue749  two.css") ||
			strings.Contains(text, "firstChange") || strings.Contains(text, "secondChange") {
			t.Fatalf("width %d: want file-type labels without hunks:\n%s", width, text)
		}
		click(" Expand all ")
		if text := picture(); !strings.Contains(text, "firstChange") || !strings.Contains(text, "secondChange") {
			t.Fatalf("width %d: expand should reveal both files:\n%s", width, text)
		}
		click(" Collapse all ")
		if text := picture(); strings.Contains(text, "firstChange") || strings.Contains(text, "secondChange") {
			t.Fatalf("width %d: collapse left a hunk visible:\n%s", width, text)
		}
		click("one.go")
		panel.BeginPreview("one", "Changed two files", "Today", false)
		panel.SetPreview("one", files, "", "")
		if text := picture(); !strings.Contains(text, "firstChange") || strings.Contains(text, "secondChange") {
			t.Fatalf("width %d: refresh lost the individual fold:\n%s", width, text)
		}
		panel.BeginPreview("two", "Changed two files again", "Today", false)
		panel.SetPreview("two", files, "", "")
		if text := picture(); strings.Contains(text, "firstChange") {
			t.Fatalf("width %d: a new timeline point inherited the old fold:\n%s", width, text)
		}
		panel.BeginPreview("one", "Changed two files", "Today", false)
		panel.SetPreview("one", files, "", "")
	}
}

// A long title stays whole: the row actions move beside its time instead of
// cutting it.
func TestPanelHeadingKeepsALongTitleWhole(t *testing.T) {
	p := NewPanel(ui.NewTokenSet(theme.DefaultDark()))
	host := ui.NewHost(theme.DefaultDark(), p)
	p.BeginTimeline("")
	now := time.Now()
	p.SetTimeline("", []model.Event{
		{ID: "e2", BaseID: "e1", CreatedAt: now.UnixNano(), Kind: "external_change", Paths: []string{"c.go"}},
		{ID: "e1", CreatedAt: now.Add(-time.Hour).UnixNano(), Kind: "baseline"},
	}, "2 changes recorded", "")
	title := "Main Agent changed 12 files in the workspace"
	p.BeginPreview("e2", title, "Today 13:19:56", false)
	p.SetPreview("e2", nil, "", "No files")
	screen := paint(t, host, 120, 20)
	if !strings.Contains(screen, title) {
		t.Fatalf("the preview title is cut:\n%s", screen)
	}
	for _, want := range []string{"Today 13:19:56", "Undo changes…", "Restore to here…"} {
		if !strings.Contains(screen, want) {
			t.Fatalf("the heading lost %q:\n%s", want, screen)
		}
	}
	undo, okUndo := host.ScreenRect(UndoButtonID)
	restore, okRestore := host.ScreenRect(RestoreButtonID)
	if !okUndo || !okRestore || undo.Y != restore.Y || undo.Empty() {
		t.Fatalf("row actions are not on one row: %v %v", undo, restore)
	}
	if preview := p.preview.Bounds(); p.headerRow.X != preview.X+1 || restore.X+restore.W != preview.X+preview.W-ui.ScrollbarWidth-1 {
		t.Fatalf("heading and actions must meet the columns of the file headers: %v %v over %v", p.headerRow, restore, preview)
	}
}

func ids(list []ui.ComponentID) []string {
	out := make([]string, len(list))
	for i, id := range list {
		out[i] = string(id)
	}
	return out
}

// A plan read for an earlier preview never fills a later one: the user
// could otherwise restore the earlier files under the later heading.
func TestRestorePreviewDropsAPlanForAnEarlierPreview(t *testing.T) {
	s := New(theme.DefaultDark())
	host := ui.NewHost(theme.DefaultDark(), s)
	s.Begin(PreviewRequest{SnapshotID: "first", Heading: "Restore every file to 10:00?"})
	first := s.Request().Generation
	s.Begin(PreviewRequest{SnapshotID: "second", Heading: "Restore every file to 11:00?"})
	stale := reviewPlan()
	stale.Generation = first
	s.Handle(ui.EventContext{}, ui.CustomEvent(stale))
	if screen := paint(t, host, 120, 20); strings.Contains(screen, "safe.go") || !strings.Contains(screen, "Preparing the restore preview") {
		t.Fatalf("a stale plan filled the later preview:\n%s", screen)
	}
	answer(s, reviewPlan())
	if screen := paint(t, host, 120, 20); !strings.Contains(screen, "safe.go") || !strings.Contains(screen, "11:00") {
		t.Fatalf("the current plan is not shown:\n%s", screen)
	}
}

func TestNarrowTurnReviewOpensSingleDiffAndKeepsScope(t *testing.T) {
	th := theme.DefaultDark()
	p := NewPanel(ui.NewTokenSet(th))
	host := ui.NewHost(th, p)
	p.SetMode(ModeAgent)
	ref := AgentRef{SessionID: "session", AgentID: "worker", RunID: "attempt", Name: "June"}
	p.SetAgent(ref)
	paint(t, host, 44, 10)
	page := model.RunChangePage{Changes: []model.RunChange{{OperationID: "edit", Path: "one.go"}}}
	p.SetReceipts(ref.Query(), page, "")
	action := p.SelectionAction()
	if action == nil || action.ID != ActionSelectReceipt {
		t.Fatal("review did not request the first diff")
	}
	q := action.Payload.(model.AgentReceiptQuery)
	if q.RunID != ref.RunID || q.Path != "one.go" || q.OperationID != "edit" {
		t.Fatal(q)
	}
	p.BeginPreview(ReceiptKey(q), q.Path, "This turn", false)
	p.SetPreview(ReceiptKey(q), gitdiff.PrepareComparisons([]gitrepo.Comparison{{Path: q.Path, After: []byte("new code\n"), AfterPresent: true, Historical: true}}), "", "")
	screen := paint(t, host, 44, 10)
	if !strings.Contains(screen, "new code") || p.back.Bounds().Empty() || strings.Contains(screen, "Undo latest") {
		t.Fatal(screen)
	}
	back := p.back.Bounds()
	host.Handle(tea.MouseClickMsg{X: back.X + 1, Y: back.Y, Button: tea.MouseLeft})
	if screen = paint(t, host, 44, 10); !strings.Contains(screen, "one.go") || !p.preview.Bounds().Empty() {
		t.Fatalf("Back did not show the file list: %s", screen)
	}
	list := p.receipts.Bounds()
	host.Handle(tea.MouseClickMsg{X: list.X + 3, Y: list.Y, Button: tea.MouseLeft})
	if screen = paint(t, host, 44, 10); !strings.Contains(screen, "new code") {
		t.Fatalf("tap did not reopen the diff: %s", screen)
	}
	p.SetAgent(AgentRef{SessionID: ref.SessionID, AgentID: ref.AgentID, RunID: "next", Name: ref.Name})
	p.SetReceipts(ref.Query(), page, "")
	if len(p.receipts.Items()) != 0 || len(p.PreviewFiles()) != 0 {
		t.Fatal("another turn's result survived")
	}
}

// A recorded edit outside the project has a long folder. Its name stays whole
// in the list, and the heading keeps the name at the end of the path.
func TestAgentEditsKeepTheFileNameOfALongPath(t *testing.T) {
	const path = "C:/Users/someone/.crude/workspaces/fb777db91a52df30/sessions/2026-12-25_223448/tmp/agent/notes-0930.md"
	th := theme.DefaultDark()
	p := NewPanel(ui.NewTokenSet(th))
	host := ui.NewHost(th, p)
	ref := AgentRef{SessionID: "s", AgentID: "a", Name: "Afolabi", RunID: "r"}
	p.SetMode(ModeAgent)
	p.SetAgent(ref)
	p.SetReceipts(ref.Query(), model.RunChangePage{Changes: []model.RunChange{{OperationID: "edit", Path: path, Source: "write_file"}}}, "")
	p.BeginPreview("key", path, "This turn", false)
	screen := strings.Split(paint(t, host, 120, 12), "\n")
	divider := p.splitter.Bounds().X
	var list, heading string
	for _, row := range screen {
		if cells := []rune(row); len(cells) > divider {
			list += string(cells[:divider])
			heading += string(cells[divider:]) + "\n"
		}
	}
	if !strings.Contains(list, "notes-0930.md  C:/") || !strings.Contains(heading, "notes-0930.md") {
		t.Fatalf("the file name is cut:\n%s", strings.Join(screen, "\n"))
	}
}
