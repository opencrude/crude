package problems

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/insight"
)

func TestProblemPreviewExpandsInPlaceAndKeepsFullCopy(t *testing.T) {
	for _, width := range []int{40, 80, 160} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			p := Problem{Path: "/w/main.go", Line: 7, Col: 2, Severity: Error, Source: "compiler",
				Message: strings.Repeat("This explanation includes the cause and the way to fix the problem. ", 32) + "FINAL_SENTENCE."}
			s, host := mount(t, width, 12, Model{Checked: true, Problems: []Problem{p}})
			before := strings.Join(paint(host, width, 12), "\n")
			if len(s.rows) != 4 || strings.Contains(before, "FINAL_SENTENCE") || !strings.Contains(before, "…") {
				t.Fatalf("long problem must show three preview lines and overflow: rows=%d\n%s", len(s.rows), before)
			}
			for _, y := range []int{listTop + 1, listTop + 2, listTop + 3} {
				if strings.TrimSpace(paint(host, width, 12)[y]) == "" {
					t.Fatalf("preview line %d is empty", y)
				}
			}
			host.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
			host.Handle(tea.KeyPressMsg{Code: tea.KeyRight})
			host.Handle(tea.KeyPressMsg{Code: tea.KeyEnd})
			expanded := strings.Join(paint(host, width, 12), "\n")
			if !strings.Contains(expanded, "FINAL_SENTENCE.") || !s.scrollbar.Needed() {
				t.Fatalf("expanded message tail is not readable with the native scroll owner:\n%s", expanded)
			}
			if got := s.SelectionText(); got != Line(p) {
				t.Fatalf("a continuation row lost or duplicated copy text: %q", got)
			}
			if got := s.OpenSelected(); got == nil || got().(OpenMsg).Problem.Message != p.Message {
				t.Fatal("opening from a continuation row lost its problem")
			}
			host.Handle(tea.KeyPressMsg{Code: tea.KeyLeft})
			paint(host, width, 12)
			if len(s.rows) != 4 {
				t.Fatal("Left did not restore the three-line preview")
			}
			// The visible disclosure uses the same expansion path.
			host.Handle(tea.MouseClickMsg{X: s.list.Bounds().X, Y: listTop + 1, Button: tea.MouseLeft})
			result := host.Handle(tea.MouseReleaseMsg{X: s.list.Bounds().X, Y: listTop + 1, Button: tea.MouseLeft})
			if result.Cmd != nil || len(s.rows) <= 4 {
				t.Fatal("disclosure opened the file or failed to expand in place")
			}
			s.SetModel(Model{Checked: true, Problems: []Problem{p}})
			paint(host, width, 12)
			if len(s.rows) <= 4 {
				t.Fatal("an unchanged publication collapsed the message")
			}
			s.SetModel(Model{Checked: true})
			paint(host, width, 12)
			if len(s.rows) != 0 {
				t.Fatal("removed diagnostics kept stale disclosure state")
			}
		})
	}
}

func fixture() Model {
	return Model{
		Checked: true,
		Status:  Status{Text: "2 language servers running", Action: "language:settings", ActionLabel: "Language settings"},
		Problems: []Problem{
			{Path: "/w/b/util.go", Folder: "b", Line: 9, Col: 2, Severity: Warning, Message: "unused variable x", Source: "vet"},
			{Path: "/w/a/main.go", Folder: "a", Line: 30, Col: 4, Severity: Error, Message: "undefined: helper", Source: "compiler"},
			{Path: "/w/a/main.go", Folder: "a", Line: 4, Col: 12, Severity: Warning, Message: "shadowed  name\n  here", Source: "vet"},
			{Path: "/w/a/main.go", Folder: "a", Line: 7, Col: 1, Severity: Error, Message: "expected declaration", Source: "compiler"},
			{Path: "/w/z.go", Line: 1, Col: 1, Severity: Error, Message: "old error", Note: "Out of date"},
		},
	}
}

func mount(t *testing.T, w, h int, model Model) (*Screen, *ui.Host) {
	t.Helper()
	th := theme.DefaultDark()
	th.Tree.Config.UseNerdFont = new(false)
	screen := New(th)
	host := ui.NewHost(th, screen)
	screen.SetFocusHandler(func(id ui.ComponentID) { host.Focus(id) })
	screen.SetModel(model)
	host.Resize(w, h)
	host.Layout()
	host.Focus(ListID)
	return screen, host
}

func paint(host *ui.Host, w, h int) []string {
	buf := surface.NewCellBuffer(w, h)
	host.Layout()
	host.Paint(buf)
	lines := make([]string, h)
	for y := range h {
		var b strings.Builder
		for x := range w {
			c := buf.Get(x, y)
			switch {
			case c.Width == 0 && c.Char == 0 && x > 0:
				continue
			case c.Char == 0:
				b.WriteByte(' ')
			default:
				b.WriteRune(c.Char)
			}
		}
		lines[y] = strings.TrimRight(b.String(), " ")
	}
	return lines
}

// Files with errors come first; inside a file errors come before warnings,
// then by line. A file row carries its counts; each problem shows message,
// source and position, with positions right-aligned in one column.
func TestProblemsAreGroupedAndOrdered(t *testing.T) {
	_, host := mount(t, 140, 14, fixture())
	lines := paint(host, 140, 14)
	want := []string{"main.go", "expected declaration", "undefined: helper", "shadowed name here", "z.go", "old error", "util.go", "unused variable x"}
	for i, text := range want {
		if !strings.Contains(lines[listTop+i], text) {
			t.Fatalf("row %d = %q, want %q\n%s", i, lines[listTop+i], text, strings.Join(lines, "\n"))
		}
	}
	if !strings.Contains(lines[listTop], "a") || !strings.Contains(lines[listTop], "2E") || !strings.Contains(lines[listTop], "1W") {
		t.Fatalf("file row lacks folder or counts: %q", lines[listTop])
	}
	end := -1
	for _, i := range []int{1, 2, 3, 5, 7} {
		line := lines[listTop+i]
		if end >= 0 && len([]rune(line)) != end {
			t.Fatalf("positions are not right-aligned:\n%s", strings.Join(lines, "\n"))
		}
		end = len([]rune(line))
	}
	if !strings.Contains(lines[listTop+5], "Out of date") {
		t.Fatalf("an out-of-date problem does not say so: %q", lines[listTop+5])
	}
}

func TestSeverityCountsKeepGlyphsAfterDigits(t *testing.T) {
	_, host := mount(t, 140, 8, fixture())
	th := theme.DefaultDark()
	th.Tree.Config.UseNerdFont = new(true)
	host.SetTheme(th)
	lines := paint(host, 140, 8)
	if !strings.Contains(lines[0], ui.ErrorIcon.Prefix(true, "3 errors")) || !strings.Contains(lines[0], ui.WarningIcon.Prefix(true, "2 warnings")) ||
		!strings.Contains(lines[listTop], "2\uf00d") || !strings.Contains(lines[listTop], "1\uf071") {
		t.Fatalf("severity and number must stay together:\n%s", strings.Join(lines, "\n"))
	}
}

// Only findings and controls belong in the header.
func TestHeaderShowsCountsAndControlsWithoutStatus(t *testing.T) {
	screen, host := mount(t, 140, 8, fixture())
	screen.SetDockHeaderInset(10)
	host.MarkLayout()
	header := paint(host, 140, 8)[0]
	for _, text := range []string{"3 errors", "2 warnings", "Language settings"} {
		if !strings.Contains(header, text) {
			t.Fatalf("header %q lacks %q", header, text)
		}
	}
	if strings.Contains(header, "information") || strings.Contains(header, "0 ") || strings.Contains(header, "language servers running") {
		t.Fatalf("header shows status or zero counters: %q", header)
	}
	if len([]rune(header)) > 140-10 {
		t.Fatalf("header runs under the dock buttons: %q", header)
	}
	link := screen.link.Bounds()
	result := host.Handle(tea.MouseClickMsg{X: link.X + 1, Y: 0, Button: tea.MouseLeft})
	if result.Cmd == nil {
		t.Fatal("the status action is not clickable")
	}
	if msg, ok := result.Cmd().(ActionMsg); !ok || msg.Action != "language:settings" {
		t.Fatalf("status action sent %#v", result.Cmd())
	}
}

func TestProblemsStatusActionsShareHoverAndKeyboard(t *testing.T) {
	model := fixture()
	model.Refresh = true
	for _, width := range []int{160, 81} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			screen, host := mount(t, width, 10, model)
			paint(host, width, 10)
			// Find the painted action rather than using a private hit-test map.
			var x, y int
			for row, text := range paint(host, width, 10) {
				if before, _, ok := strings.Cut(text, "Refresh"); ok {
					x, y = len([]rune(before)), row
					break
				}
			}
			if x == 0 {
				t.Fatal("Refresh is not painted")
			}
			host.Handle(tea.MouseMotionMsg{X: x, Y: y})
			buf := surface.NewCellBuffer(width, 10)
			host.Paint(buf)
			if buf.Get(x, y).BG != screen.tokens.Color(ui.ColorHover) || host.Focused() != ListID {
				t.Fatal("hover must use the shared fill and leave keyboard focus alone")
			}
			host.Focus(FilterID)
			for range 5 {
				if host.Focused() == host.HitTest(x, y) {
					break
				}
				host.Handle(tea.KeyPressMsg{Code: tea.KeyTab})
			}
			result := host.Handle(tea.KeyPressMsg{Code: tea.KeySpace})
			if result.Cmd == nil || result.Cmd().(ActionMsg).Action != RefreshAction {
				t.Fatal("Tab and Space did not activate Refresh")
			}
		})
	}
}

// Refresh stays in the header at both sizes and sends its own action.
func TestRefreshLinkAsksForFreshResults(t *testing.T) {
	model := fixture()
	model.Refresh = true
	screen, host := mount(t, 160, 8, model)
	screen.SetDockHeaderInset(10)
	host.MarkLayout()
	header := paint(host, 160, 8)[0]
	if !strings.Contains(header, "Refresh") || !strings.Contains(header, "Language settings") || strings.Contains(header, "servers running") {
		t.Fatalf("header = %q", header)
	}
	for _, tc := range []struct {
		rect ui.Rect
		want string
	}{{screen.refresh.Bounds(), RefreshAction}, {screen.link.Bounds(), "language:settings"}} {
		result := host.Handle(tea.MouseClickMsg{X: tc.rect.X + 1, Y: tc.rect.Y, Button: tea.MouseLeft})
		if result.Cmd == nil {
			t.Fatalf("%s link is not clickable", tc.want)
		}
		if msg, ok := result.Cmd().(ActionMsg); !ok || msg.Action != tc.want {
			t.Fatalf("link sent %#v, want %s", msg, tc.want)
		}
	}

	narrow, narrowHost := mount(t, 81, 12, model)
	narrow.SetDockHeaderInset(10)
	narrowHost.MarkLayout()
	lines := paint(narrowHost, 81, 12)
	if !strings.Contains(lines[0], "Refresh") || !strings.Contains(lines[listTop], "main.go") {
		t.Fatalf("first list row = %q, header = %q", lines[listTop], lines[0])
	}
	result := narrowHost.Handle(tea.MouseClickMsg{X: narrow.refresh.Bounds().X + 1, Y: narrow.refresh.Bounds().Y, Button: tea.MouseLeft})
	if result.Cmd == nil {
		t.Fatal("Refresh on the status row is not clickable")
	}
	if msg, ok := result.Cmd().(ActionMsg); !ok || msg.Action != RefreshAction {
		t.Fatalf("status-row Refresh sent %#v", msg)
	}
}

func TestEmptyStatesSpeakPlainly(t *testing.T) {
	for _, tc := range []struct {
		model Model
		want  string
	}{
		{Model{}, "No results yet."},
		{Model{Checked: true}, "No problems."},
		{Model{Checked: true, Incomplete: true}, "No problems reported."},
	} {
		_, host := mount(t, 100, 6, tc.model)
		if page := strings.Join(paint(host, 100, 6), "\n"); !strings.Contains(page, strings.TrimSuffix(tc.want, ".")) {
			t.Fatalf("the page does not say %q:\n%s", tc.want, page)
		}
	}
}

// A double-click opens a problem; one click selects it. A file row folds on one click.
func TestClickOpensProblemAndFoldsFile(t *testing.T) {
	screen, host := mount(t, 140, 14, fixture())
	y := listTop + 2 // undefined: helper
	host.Handle(tea.MouseClickMsg{X: 10, Y: y, Button: tea.MouseLeft})
	result := host.Handle(tea.MouseReleaseMsg{X: 10, Y: y, Button: tea.MouseLeft})
	if result.Cmd != nil {
		t.Fatal("single click opened a problem instead of selecting it")
	}
	host.Handle(tea.MouseClickMsg{X: 10, Y: y, Button: tea.MouseLeft})
	result = host.Handle(tea.MouseReleaseMsg{X: 10, Y: y, Button: tea.MouseLeft})
	if result.Cmd == nil {
		t.Fatal("double-click did not open the problem")
	}
	if msg, ok := result.Cmd().(OpenMsg); !ok || msg.Problem.Message != "undefined: helper" {
		t.Fatalf("click opened %#v", result.Cmd())
	}
	host.Handle(tea.MouseClickMsg{X: 10, Y: listTop, Button: tea.MouseLeft})
	host.Handle(tea.MouseReleaseMsg{X: 10, Y: listTop, Button: tea.MouseLeft})
	if lines := paint(host, 140, 14); !strings.Contains(lines[listTop+1], "z.go") {
		t.Fatalf("file row did not fold:\n%s", strings.Join(lines, "\n"))
	}
	// An out-of-date problem cannot be opened.
	screen.list.cursor, screen.list.anchor = 2, 2
	if cmd := screen.OpenSelected(); cmd != nil {
		t.Fatal("an out-of-date problem opened")
	}
}

// Text is selectable: a drag or Shift+arrows select rows and Ctrl+C copies
// them as plain lines; a file row stands for its problems.
func TestProblemsContextTargetsClickedRowWithoutMovingSelection(t *testing.T) {
	screen, host := mount(t, 140, 14, fixture())
	host.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
	original, ok := screen.Selected()
	if !ok {
		t.Fatal("first problem not selected")
	}
	hit, copyText, ok := screen.ContextRow(10, listTop+2)
	if !ok || hit.Message != "undefined: helper" || copyText != Line(hit) {
		t.Fatalf("clicked problem = %+v, copy = %q", hit, copyText)
	}
	if selected, _ := screen.Selected(); selected.Message != original.Message {
		t.Fatal("the menu moved keyboard selection")
	}
}

func TestDragAndShiftSelectRowsForCopy(t *testing.T) {
	screen, host := mount(t, 140, 14, fixture())
	host.Handle(tea.MouseClickMsg{X: 10, Y: listTop + 1, Button: tea.MouseLeft})
	host.Handle(tea.MouseMotionMsg{X: 10, Y: listTop + 3, Button: tea.MouseLeft})
	if result := host.Handle(tea.MouseReleaseMsg{X: 10, Y: listTop + 3, Button: tea.MouseLeft}); result.Cmd != nil {
		t.Fatal("a drag opened a problem")
	}
	text := screen.SelectionText()
	want := "/w/a/main.go:7:1  error  expected declaration  (compiler)\n" +
		"/w/a/main.go:30:4  error  undefined: helper  (compiler)\n" +
		"/w/a/main.go:4:12  warning  shadowed  name\n  here  (vet)"
	if text != want {
		t.Fatalf("drag copy =\n%s\nwant\n%s", text, want)
	}
	if result := host.Handle(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}); result.Cmd == nil {
		t.Fatal("Ctrl+C did not copy")
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyHome})
	host.Handle(tea.KeyPressMsg{Code: tea.KeyDown, Mod: tea.ModShift})
	// Messages are copied exactly, line breaks included.
	if n := strings.Count(screen.SelectionText(), "/w/a/main.go:"); n != 3 {
		t.Fatalf("file row plus Shift+Down copied %d problems, want the file's 3", n)
	}
}

// The pointer highlights the row under it, as in every list.
func TestHoverFollowsPointer(t *testing.T) {
	screen, host := mount(t, 140, 14, fixture())
	host.Handle(tea.MouseMotionMsg{X: 10, Y: listTop + 4})
	if screen.list.hover != 4 {
		t.Fatalf("hover = %d, want 4", screen.list.hover)
	}
	host.Handle(tea.MouseMotionMsg{X: 10, Y: listTop + 6})
	if screen.list.hover != 6 {
		t.Fatalf("hover = %d, want 6", screen.list.hover)
	}
}

func TestProblemsSearchShallowFirstKeepsInspectionOrder(t *testing.T) {
	s, host := mount(t, 80, 14, fixture())
	before := s.Inspect()
	// A later problem in the old first file has no corresponding index in
	// the new first file. Never carry row offsets across the reorder.
	for range 3 {
		host.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
	}
	host.Focus(FilterID)
	host.Handle(tea.PasteMsg{Content: ".go"})
	filtered := s.Inspect()
	for range 2 {
		if got := paint(host, 80, 14)[listTop]; !strings.Contains(got, "z.go") {
			t.Fatalf("first filtered file: %q, want root file", got)
		}
		s.SetModel(fixture())
	}
	for range ".go" {
		host.Handle(tea.KeyPressMsg{Code: tea.KeyBackspace})
	}
	if got := paint(host, 80, 14)[listTop]; !strings.Contains(got, "main.go") {
		t.Fatalf("unfiltered order was not restored: %q", got)
	}
	for i, snapshot := range []Inspection{before, filtered, s.Inspect()} {
		var first string
		snapshot.Rows(func(p Problem, _ bool) bool { first = p.Path; return false })
		if want := []string{"/w/a/main.go", "/w/z.go", "/w/a/main.go"}[i]; first != want {
			t.Fatalf("inspection %d starts at %q, want %q", i, first, want)
		}
	}
}

// Typing in the filter narrows the list; Tab moves between filter and list.
func TestFilterNarrowsAndTabMovesFocus(t *testing.T) {
	_, host := mount(t, 140, 14, fixture())
	host.Handle(tea.KeyPressMsg{Code: tea.KeyTab})
	if host.Focused() != FilterID {
		t.Fatalf("Tab from the list focused %q", host.Focused())
	}
	for _, r := range "unused" {
		host.Handle(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	lines := paint(host, 140, 14)
	if !strings.Contains(lines[listTop], "util.go") || !strings.Contains(lines[listTop+1], "unused variable x") || lines[listTop+2] != "" {
		t.Fatalf("filter did not narrow:\n%s", strings.Join(lines, "\n"))
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
	if host.Focused() != ListID {
		t.Fatalf("Down from the filter focused %q", host.Focused())
	}
}

// A refresh keeps the selected problem selected.
func TestRefreshKeepsSelection(t *testing.T) {
	screen, host := mount(t, 140, 14, fixture())
	host.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
	host.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
	model := fixture()
	model.Problems = append(model.Problems, Problem{Path: "/w/0.go", Line: 1, Col: 1, Severity: Error, Message: "new"})
	screen.SetModel(model)
	if p, ok := screen.Selected(); !ok || p.Message != "undefined: helper" {
		t.Fatalf("selection moved to %+v", p)
	}
}

func TestNarrowProblemsKeepsFirstFileAndTrustAction(t *testing.T) {
	model := fixture()
	model.Status = Status{Text: "Language servers do not run in restricted mode.", Attention: true, Action: "language:trust", ActionLabel: "Trust folder"}
	screen, host := mount(t, 81, 12, model)
	screen.SetDockHeaderInset(10)
	host.MarkLayout()
	lines := paint(host, 81, 12)
	if strings.Contains(strings.Join(lines, "\n"), "Language servers do not run") ||
		!strings.Contains(lines[0], "Trust folder") || !strings.Contains(lines[listTop], "main.go") {
		t.Fatal(strings.Join(lines, "\n"))
	}
	link := screen.link.Bounds()
	result := host.Handle(tea.MouseClickMsg{X: link.X + 1, Y: link.Y, Button: tea.MouseLeft})
	if result.Cmd == nil || result.Cmd().(ActionMsg).Action != "language:trust" {
		t.Fatal("Trust folder does not work in the header")
	}
}

// Only two clicks on the same current problem may navigate. Selection,
// stale diagnostics and a drag must not trigger navigation.
func TestProblemDoubleClickRequiresSameCurrentRow(t *testing.T) {
	screen, host := mount(t, 140, 14, fixture())
	click := func(y int) ui.EventResult {
		host.Handle(tea.MouseClickMsg{X: 10, Y: y, Button: tea.MouseLeft})
		return host.Handle(tea.MouseReleaseMsg{X: 10, Y: y, Button: tea.MouseLeft})
	}
	if click(listTop+1).Cmd != nil || click(listTop+2).Cmd != nil {
		t.Fatal("different rows opened on single clicks")
	}
	screen.list.lastClickAt = time.Now().Add(-time.Second)
	if click(listTop+2).Cmd != nil {
		t.Fatal("an expired click opened a problem")
	}
	if click(listTop+2).Cmd == nil {
		t.Fatal("double click did not open the selected problem")
	}
	for range 2 {
		if click(listTop+5).Cmd != nil {
			t.Fatal("out-of-date problem opened")
		}
	}
}

// A clean replacement can arrive between real pointer events. Do not
// activate a row that was removed, or index an empty result list.
func TestProblemReleaseAfterCleanReportDoesNotActivate(t *testing.T) {
	model := Model{Checked: true, Problems: []Problem{{Path: "/w/file.go", Line: 1, Col: 1, Message: "first"}}}
	screen, host := mount(t, 120, 14, model)
	host.Handle(tea.MouseClickMsg{X: 10, Y: listTop + 1, Button: tea.MouseLeft})
	if !screen.list.pressing {
		t.Fatal("fixture did not press a problem")
	}
	model.Problems = nil
	screen.SetModel(model)
	if result := host.Handle(tea.MouseReleaseMsg{X: 10, Y: listTop + 1, Button: tea.MouseLeft}); result.Cmd != nil {
		t.Fatal("release on a removed row dispatched an action")
	}
	if screen.list.pressing || len(screen.rows) != 0 {
		t.Fatal("the cleared report left a live gesture or row")
	}
}

func TestProblemRowsDoNotMoveWhenCheckStatusChanges(t *testing.T) {
	model := fixture()
	model.Refresh = true
	screen, host := mount(t, 40, 12, model)
	before := strings.Join(paint(host, 40, 12), "\n")
	model.Status.Text = "Restricted mode"
	model.Status.Progress = []string{"typescript-language-server 7/24", "gopls 2/8"}
	firstGroup := &screen.groups[0]
	screen.SetCheckStatus(model.Status, model.Checked, model.Incomplete, model.Refresh)
	if &screen.groups[0] != firstGroup {
		t.Fatal("a status update rebuilt the finding rows")
	}
	host.MarkLayout()
	if after := strings.Join(paint(host, 40, 12), "\n"); after != before {
		t.Fatalf("check status changed the Problems body:\nbefore: %s\nafter: %s", before, after)
	}
}

// An out-of-date result is listed, but it does not count as an error: the
// header names it apart. Freshness does not move a file in the list: it
// changes while servers work, and a file that jumped to the end and back
// made the list twitch (audit, 70-file branch switch).
func TestOutOfDateProblemsAreListedApartAndNotCounted(t *testing.T) {
	model := Model{Checked: true, Problems: []Problem{
		{Path: "/w/old.go", Line: 1, Col: 1, Severity: Error, Message: "fixed long ago", Freshness: insight.FreshOutOfDate, Note: "Out of date"},
		{Path: "/w/old.go", Line: 2, Col: 1, Severity: Error, Message: "also fixed", Freshness: insight.FreshOutOfDate, Note: "Out of date"},
		{Path: "/w/new.go", Line: 3, Col: 1, Severity: Warning, Message: "current warning", Freshness: insight.FreshCurrent},
		{Path: "/w/edit.go", Line: 4, Col: 1, Severity: Error, Message: "being checked", Freshness: insight.FreshRechecking, Note: "Rechecking"},
	}}
	screen, host := mount(t, 140, 12, model)
	lines := paint(host, 140, 12)
	header := lines[0]
	for _, text := range []string{"1 warning", "2 files awaiting reports"} {
		if !strings.Contains(header, text) {
			t.Fatalf("header %q lacks %q", header, text)
		}
	}
	if strings.Contains(header, "1 error") {
		t.Fatalf("out-of-date problems were counted as errors: %q", header)
	}
	order := []string{"edit.go", "old.go", "new.go", "current warning"}
	for i, text := range order {
		if !strings.Contains(lines[listTop+i], text) {
			t.Fatalf("row %d = %q, want %q\n%s", i, lines[listTop+i], text, strings.Join(lines, "\n"))
		}
	}
	if !strings.Contains(lines[listTop], "Rechecking") {
		t.Fatalf("a rechecking problem does not say so: %q", lines[listTop])
	}
	if strings.Contains(strings.Join(lines, "\n"), "fixed long ago") || strings.Contains(screen.AllText(), "fixed long ago") {
		t.Fatal("an obsolete message was painted or copied")
	}
}

// Only out-of-date problems left: the header still says what they are.
func TestOnlyOutOfDateProblemsDoNotReadAsClean(t *testing.T) {
	_, host := mount(t, 120, 8, Model{Checked: true, Problems: []Problem{
		{Path: "/w/old.go", Line: 1, Col: 1, Severity: Error, Message: "fixed long ago", Freshness: insight.FreshOutOfDate, Note: "Out of date"},
	}})
	header := paint(host, 120, 8)[0]
	if !strings.Contains(header, "1 file awaiting reports") || strings.Contains(header, "No problems") || strings.Contains(header, "error") {
		t.Fatalf("header = %q", header)
	}
}

// A header the server cannot find in an untouched file is setup: listed
// after the code's problems with a Setup tag, not counted as an error, and
// still openable.
func TestSetupProblemsAreListedApartAndNotCounted(t *testing.T) {
	model := Model{Checked: true, Problems: []Problem{
		{Path: "/w/codec_impl.c", Line: 1, Col: 10, Severity: Error, Message: "'codec.h' file not found", Source: "clang", Freshness: insight.FreshCurrent, Setup: true},
		{Path: "/w/main.go", Line: 3, Col: 1, Severity: Error, Message: "undefined: x", Source: "compiler", Freshness: insight.FreshCurrent},
	}}
	screen, host := mount(t, 140, 12, model)
	lines := paint(host, 140, 12)
	header := lines[0]
	if !strings.Contains(header, "1 error") || !strings.Contains(header, "1 setup") || strings.Contains(header, "2 errors") {
		t.Fatalf("header = %q", header)
	}
	if !strings.Contains(lines[listTop], "main.go") || !strings.Contains(lines[listTop+2], "codec_impl.c") {
		t.Fatalf("setup problems are not listed after the code's:\n%s", strings.Join(lines, "\n"))
	}
	if !strings.Contains(lines[listTop+3], "Setup") {
		t.Fatalf("a setup problem does not say so: %q", lines[listTop+3])
	}
	screen.list.cursor, screen.list.anchor = 3, 3
	if screen.OpenSelected() == nil {
		t.Fatal("a setup problem cannot be opened")
	}
}

// At an 80-column shell the dock can be 40 columns wide beside the tree.
// A long server status must not crowd the warning count out of the header.
func TestNarrowProblemHeaderKeepsWarningCount(t *testing.T) {
	model := Model{Checked: true, Refresh: true, Problems: []Problem{{Path: "/w/main.go", Severity: Warning, Message: "printf warning"}},
		Status: Status{Text: "Project checks:", Servers: "1 server running, 1 stopped with an error", Progress: []string{"another server: Could not start"}}}
	_, host := mount(t, 40, 12, model)
	if got := paint(host, 40, 12)[0]; !strings.Contains(got, "1W") {
		t.Fatalf("warning count disappeared: %q", got)
	}
}

func TestNarrowProblemsKeepsRestartAndFindingsReachable(t *testing.T) {
	model := Model{Checked: true,
		Problems: []Problem{{Path: "/w/main.go", Severity: Warning, Message: "Check this declaration."}},
		Status:   Status{Action: "lsp:restart-failed", ActionLabel: "Restart failed servers"}}
	screen, host := mount(t, 40, 9, model)
	screen.SetDockHeaderInset(9)
	host.MarkLayout()
	lines := paint(host, 40, 9)
	if !strings.Contains(lines[0], "1W") || !strings.Contains(lines[1], "Restart failed servers") ||
		!strings.Contains(lines[3], "main.go") {
		t.Fatalf("the narrow view lost its action, count or first file:\n%s", strings.Join(lines, "\n"))
	}
	link := screen.link.Bounds()
	if link.Y != 1 || link.Empty() {
		t.Fatalf("restart is not on the wrapped action row: %v", link)
	}
	result := host.Handle(tea.MouseClickMsg{X: link.X + 1, Y: link.Y, Button: tea.MouseLeft})
	if result.Cmd == nil || result.Cmd().(ActionMsg).Action != "lsp:restart-failed" {
		t.Fatal("the wrapped restart action is not clickable")
	}
	host.Focus(ListID)
	host.Handle(tea.KeyPressMsg{Code: tea.KeyTab})
	host.Handle(tea.KeyPressMsg{Code: tea.KeyTab})
	result = host.Handle(tea.KeyPressMsg{Code: tea.KeySpace})
	if result.Cmd == nil || result.Cmd().(ActionMsg).Action != "lsp:restart-failed" {
		t.Fatal("the wrapped restart action is not keyboard reachable")
	}
	host.Resize(100, 9)
	lines = paint(host, 100, 9)
	if screen.link.Bounds().Y != 0 || !strings.Contains(lines[2], "main.go") {
		t.Fatalf("widening did not restore the single-row header:\n%s", strings.Join(lines, "\n"))
	}
	host.Resize(40, 9)
	lines = paint(host, 40, 9)
	if screen.link.Bounds().Y != 1 || !strings.Contains(lines[3], "main.go") {
		t.Fatalf("narrowing lost the action or first file:\n%s", strings.Join(lines, "\n"))
	}
}

func TestUnverifiedProblemsStayVisibleWithoutConfirmedCount(t *testing.T) {
	screen, host := mount(t, 40, 12, Model{Checked: true, Problems: []Problem{{Path: "/w/main.ts", Severity: Error,
		Message: "possibly an error", Freshness: insight.FreshUnverified, Note: "Not confirmed"}}})
	lines := paint(host, 40, 12)
	if !strings.Contains(lines[0], "1 not confirmed") || strings.Contains(lines[0], "1 error") ||
		!strings.Contains(strings.Join(lines, "\n"), "possibly an error") || screen.OpenSelected() != nil {
		t.Fatalf("unverified finding was hidden or treated as confirmed:\n%s", strings.Join(lines, "\n"))
	}
}

// A file whose problems wait for a new answer is grey: its name, its icon
// and its severity glyph. Old errors must not look like current ones while
// a server checks them again.
func TestWaitingFileRowIsGrey(t *testing.T) {
	model := Model{Checked: true, Problems: []Problem{
		{Path: "/w/stale.go", Line: 1, Col: 1, Severity: Error, Message: "old", Freshness: insight.FreshRechecking, Note: "Rechecking"},
		{Path: "/w/live.go", Line: 2, Col: 1, Severity: Error, Message: "current", Freshness: insight.FreshCurrent},
	}}
	screen, host := mount(t, 100, 10, model)
	buf := surface.NewCellBuffer(100, 10)
	host.Layout()
	host.Paint(buf)
	muted, fg := screen.tokens.Color(ui.ColorMuted), screen.tokens.Color(ui.ColorFg)
	found := map[string]bool{}
	for y := range 10 {
		var line strings.Builder
		for x := range 100 {
			line.WriteRune(buf.Get(x, y).Char)
		}
		text := line.String()
		for _, name := range []string{"stale.go", "live.go"} {
			x := strings.Index(text, name)
			if x < 0 || strings.Contains(text, "stale.go") && name == "live.go" {
				continue
			}
			x = len([]rune(text[:x]))
			found[name] = true
			ink := buf.Get(x, y).FG
			if name == "stale.go" && ink != muted {
				t.Fatalf("a rechecking file name is not grey: %q", text)
			}
			if name == "live.go" && ink != fg {
				t.Fatalf("a current file name lost its color: %q", text)
			}
		}
	}
	if !found["stale.go"] || !found["live.go"] {
		t.Fatalf("rows missing: %v", found)
	}
}

func TestProblemsFilterAndRowsUseFullPanel(t *testing.T) {
	for _, w := range []int{42, 141} {
		s, h := mount(t, w, 5, fixture())
		paint(h, w, 5)
		filter, list, bar := s.filter.Bounds(), s.list.Bounds(), s.scrollbar.Bounds()
		if filter.X != 0 || list.X != 0 || list.W != w-1 || bar.X != list.W || bar.W != 1 || h.HitTest(w-2, listTop) != ListID {
			t.Fatalf("width %d: filter %v list %v track %v", w, filter, list, bar)
		}
	}
}

func TestProblemMetadataLeavesOneCellAtPanelEdge(t *testing.T) {
	for _, w := range []int{38, 110} {
		for _, height := range []int{5, 17} {
			s, host := mount(t, w, height, fixture())
			rows := paint(host, w, height)
			edge := s.list.Bounds().W
			for _, i := range []int{listTop, listTop + 1} {
				text := []rune(rows[i])
				if n := len([]rune(strings.TrimRight(string(text[:min(len(text), edge)]), " "))); n != edge-1 || host.HitTest(edge-1, i) != ListID {
					t.Fatalf("width %d edge %d, row %q ends at %d", w, edge, rows[i], n)
				}
			}
		}
	}
}

func TestRevealFileMovesToTheFirstProblem(t *testing.T) {
	s, h := mount(t, 80, 10, fixture())
	h.Focus(FilterID)
	h.Handle(tea.PasteMsg{Content: "unused"})
	if !s.RevealFile("/w/a/main.go") {
		t.Fatal("file hidden by search")
	}
	if got, ok := s.Selected(); !ok || got.Path != "/w/a/main.go" {
		t.Fatalf("wrong row: %+v", got)
	}
}
