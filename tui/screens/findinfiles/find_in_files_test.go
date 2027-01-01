package findinfiles

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/editor"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/tui/uitest"
	"crude/workspace/fileio"
)

func TestPaintGoldenCellBufferContract(t *testing.T) {
	screen, host := searchHost(t)
	// The recorded frame uses both the icon font and curved controls.
	// Neither capability follows from the operating system.
	th := theme.DefaultDark()
	nerd := true
	th.Tree.Config.UseNerdFont = &nerd
	th.Shapes = theme.RasterCurves
	host.SetTheme(th)
	screen.SetQuery("needle")
	screen.ScheduleSearch()
	screen.ApplySearchResults(screen.generation, []fileio.ProjectSearchMatch{
		{Path: "/root/a.go", RelativePath: "a.go", Line: 1, EndColumn: 6, LineText: "needle alpha"},
		{Path: "/root/b.go", RelativePath: "b.go", Line: 2, EndColumn: 6, LineText: "needle beta"},
	}, nil, 5*time.Millisecond)
	// This golden covers the plain first frame. Syntax is asynchronous and
	// can finish before paint under load; syntax colors have separate tests.
	mountPreview(t, screen, "needle alpha")
	screen.previewSrc.StopSyntax()
	host.Layout()
	buf := surface.NewCellBuffer(80, 24)
	host.Paint(buf)

	if nonEmpty := countNonEmptyCells(buf); nonEmpty == 0 {
		t.Fatal("find in files paint produced no non-empty cells")
	}
	painted := bufferText(buf)
	if note, _ := screen.WindowNote(); note != "2 in 2 files" {
		t.Fatalf("the title says %q", note)
	}
	for _, label := range []string{"needle", "a.go", "b.go", " Open "} {
		if !strings.Contains(painted, label) {
			t.Fatalf("missing FIF label %q:\n%s", label, painted)
		}
	}
	if !bufferHasNonDefaultFG(buf) {
		t.Fatal("find in files paint missing themed foreground")
	}

	// The exact span is the only result highlight source. Both the selected
	// and unselected rows must distinguish it from the surrounding text.
	for _, y := range []int{5, 7} {
		for x := 7; x < 13; x++ {
			c := buf.Get(x, y)
			if c.Attr&cell.AttrBold == 0 || c.FG == buf.Get(15, y).FG {
				t.Fatalf("missing exact highlight at (%d,%d)", x, y)
			}
		}
	}

	// Byte-identical regression. Deterministic: the search root (TempDir) is
	// never rendered; only query, result paths, and status are shown.
	t.Logf("find in files cell projection:\n%s", painted)
	uitest.CheckGolden(t, "findinfiles_dark_80x24", buf)
}

func TestResultActivationCapturesExactMatchAndQueryInvalidatesRows(t *testing.T) {
	s, _ := searchHost(t)
	s.SetQuery("alpha")
	s.ScheduleSearch()
	s.ApplySearchResults(s.generation, []fileio.ProjectSearchMatch{{Path: "a", Line: 1, LineText: "alpha", EndColumn: 5}}, nil, 0)
	mountPreview(t, s, "alpha")
	preview := s.previewSrc
	cmd := s.openSelected()
	s.SetQuery("beta")
	s.ScheduleSearch()
	if got := cmd().(OpenMsg).Match.Path; got != "a" {
		t.Fatalf("activation lost exact identity: %q", got)
	}
	if s.openSelected() != nil || s.previewSrc != nil || len(s.results) != 0 || preview.IsOpen() {
		t.Fatal("stale result remains actionable")
	}
}

func TestPreviewRuntimeThemePreservesExactSourceAndLanding(t *testing.T) {
	s, h := searchHost(t)
	s.SetQuery("target")
	s.ScheduleSearch()
	s.ApplySearchResults(s.generation, []fileio.ProjectSearchMatch{{Path: "a.go", Line: 1, Column: 1, EndColumn: 7, LineText: "\"target\""}}, nil, 0)
	mountPreview(t, s, `"target"`)
	preview := s.previewSrc
	h.SetTheme(theme.DefaultLight())
	h.Layout()
	h.Paint(surface.NewCellBuffer(80, 24))
	if s.previewSrc != preview || preview.Value() != "\"target\"" || preview.Theme().Colors.Fg != theme.DefaultLight().Colors.Fg || preview.Theme().Colors.Bg != theme.DefaultLight().Colors.PopupBg || preview.HasSelection() {
		t.Fatal("runtime theme replaced source/landing or retained obsolete preview palette")
	}
}

func TestPreviewScrollSelectionAndResizeAreInteractive(t *testing.T) {
	s, host := searchHost(t)
	s.SetQuery("target")
	s.ScheduleSearch()
	source := strings.Repeat("source line\n", 8) + "target\n" + strings.Repeat("tail\n", 8)
	s.ApplySearchResults(s.generation, []fileio.ProjectSearchMatch{{Path: "a", Line: 9, LineText: "target", EndColumn: 6}}, nil, 0)
	mountPreview(t, s, source)
	host.Layout()
	buf := surface.NewCellBuffer(80, 24)
	host.Paint(buf)
	if s.previewSrc.HasSelection() {
		t.Fatal("preview landing was destructive selection")
	}
	before := bufferText(buf)
	res := s.preview.Handle(ui.EventContext{LocalX: 12, LocalY: 2}, ui.Event{Kind: ui.EventMouseWheel, MouseWheel: tea.MouseWheelMsg{Button: tea.MouseWheelDown}})
	if !res.Handled {
		t.Fatal("preview wheel unhandled")
	}
	host.Paint(buf)
	if bufferText(buf) == before {
		t.Fatal("preview wheel did not move painted content")
	}
	s.preview.Handle(ui.EventContext{LocalX: 10, LocalY: 1}, ui.Event{Kind: ui.EventMouseClick, MouseClick: tea.MouseClickMsg{Button: tea.MouseLeft}})
	s.preview.Handle(ui.EventContext{LocalX: 16, LocalY: 1}, ui.Event{Kind: ui.EventMouseMotion, MouseMotion: tea.MouseMotionMsg{Button: tea.MouseLeft}})
	if !s.previewSrc.HasSelection() {
		t.Fatal("preview drag did not select text")
	}
	res = s.preview.Handle(ui.EventContext{LocalX: 16, LocalY: 1}, ui.Event{Kind: ui.EventMouseRelease, MouseRelease: tea.MouseReleaseMsg{Button: tea.MouseLeft}})
	if res.Cmd != nil || !s.previewSrc.HasSelection() {
		t.Fatal("preview release must keep the selection without copying")
	}
	copy := s.preview.Handle(ui.EventContext{}, ui.KeyEvent(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}))
	if copy.Cmd == nil {
		t.Fatal("Ctrl+C did not copy the selected source")
	}
	esc := s.preview.Handle(ui.EventContext{}, ui.KeyEvent(tea.KeyPressMsg{Code: tea.KeyEsc}))
	if !esc.Handled || esc.Cmd != nil || esc.Action != nil || s.previewSrc.HasSelection() {
		t.Fatal("Esc must clear the range before closing the search")
	}
	host.Resize(60, 16)
	host.Layout()
	host.Paint(surface.NewCellBuffer(60, 16))
	if s.previewSurf.Width() != s.preview.Bounds().W || s.previewSurf.Height() != s.preview.Bounds().H {
		t.Fatal("preview retained stale larger paint geometry")
	}
}

func TestPreviewStationaryDragRepeatsThroughMountedOwner(t *testing.T) {
	s, host := searchHost(t)
	s.SetQuery("target")
	s.ScheduleSearch()
	text := "target\n" + strings.Repeat("preview source line\n", 80)
	s.ApplySearchResults(s.generation, []fileio.ProjectSearchMatch{{Path: "a", Line: 1, EndColumn: 6, LineText: "target"}}, nil, 0)
	mountPreview(t, s, text)
	host.Paint(surface.NewCellBuffer(80, 24))
	r, ok := host.ScreenRect(PreviewID)
	if !ok || r.H < 4 {
		t.Fatal("preview not mounted")
	}
	host.Handle(tea.MouseClickMsg{X: r.X + 14, Y: r.Y + 2, Button: tea.MouseLeft})
	res := host.Handle(tea.MouseMotionMsg{X: r.X + 14, Y: r.Y + r.H + 2, Button: tea.MouseLeft})
	if res.Cmd == nil {
		t.Fatal("preview edge selection emitted no repeat timer")
	}
	before := s.previewSrc.ScrollY()
	msg := res.Cmd()
	res = host.Deliver(PreviewID, msg)
	if s.previewSrc.ScrollY() <= before || res.Cmd == nil {
		t.Fatal("preview did not handle stationary captured drag")
	}
	host.CancelPointerCapture()
}

func countNonEmptyCells(buf *surface.CellBuffer) int {
	n := 0
	for y := 0; y < buf.Height(); y++ {
		for x := 0; x < buf.Width(); x++ {
			c := buf.Get(x, y)
			if c.Char != 0 && c.Width != 0 {
				n++
			}
		}
	}
	return n
}

func bufferHasNonDefaultFG(buf *surface.CellBuffer) bool {
	for y := 0; y < buf.Height(); y++ {
		for x := 0; x < buf.Width(); x++ {
			if fg := buf.Get(x, y).FG; !fg.IsDefault() {
				return true
			}
		}
	}
	return false
}

func TestFindInFilesFilterPaintsQueryAndStatusAcrossThemes(t *testing.T) {
	for _, th := range []*theme.Theme{theme.DefaultDark(), theme.DefaultLight()} {
		for _, size := range []ui.Size{{W: 42, H: 14}, {W: 100, H: 24}} {
			screen := New(th)
			screen.Open(t.TempDir())
			component := ui.NewComponentWidget(th, screen, size.W, size.H)
			screen.SetFocusHandler(component.Focus)
			screen.FocusQuery()
			host := component.Host()
			host.Resize(size.W, size.H)
			host.Layout()
			buf := surface.NewCellBuffer(size.W, size.H)
			host.Paint(buf)
			painted := bufferText(buf)
			if !strings.Contains(painted, "Search file names and contents") {
				t.Fatalf("theme=%v size=%#v missing placeholder:\n%s", th == theme.DefaultLight(), size, painted)
			}
			// Without a search there is nothing to open: the window says what
			// to do. Its frame has Close.
			if !strings.Contains(painted, "Find in ") || strings.Contains(painted, "Open") || strings.Contains(painted, "Close") {
				t.Fatalf("theme=%v size=%#v before the first word:\n%s", th == theme.DefaultLight(), size, painted)
			}
		}
	}
}

func TestFindInFilesClickClearCancelsPendingQuery(t *testing.T) {
	s, h := searchHost(t)
	s.SetSearchDebounce(0)
	before := s.Options()
	pending := h.Handle(tea.PasteMsg{Content: "agent"}).Cmd().(ui.SearchDebouncedMsg)
	gen := s.Generation()
	r, _ := h.ScreenRect(QueryID)
	buf := surface.NewCellBuffer(80, 24)
	h.Paint(buf)
	clearX := r.X + r.W - 1
	for clearX > r.X && buf.Get(clearX, r.Y).Char != '×' {
		clearX--
	}
	if clearX == r.X {
		t.Fatal("search prompt did not change to clear")
	}
	res := h.Handle(tea.MouseClickMsg{X: clearX, Y: r.Y, Button: tea.MouseLeft})
	if s.Query() != "" || h.Focused() != QueryID || res.Cmd == nil || s.Options() != before || s.HandleSearchDebounced(pending) != nil {
		t.Fatal("clear must cancel the search without changing options or closing Find")
	}
	if cancel, ok := res.Cmd().(SearchCancelMsg); !ok || cancel.Screen != s {
		t.Fatal("clear did not cancel the search on its owner")
	}
	s.ApplySearchResults(gen, []fileio.ProjectSearchMatch{{Path: "/agent.go"}}, nil, 0)
	if len(s.Results()) != 0 {
		t.Fatal("a late result returned after clearing")
	}
}

func TestFindInFilesTypingSchedulesDebouncedSearch(t *testing.T) {
	screen, host := searchHost(t)
	screen.SetQuery("alpha")
	for _, r := range []string{"b", "e", "t", "a"} {
		host.Handle(tea.KeyPressMsg{Code: rune(r[0]), Text: r})
	}

	if got := screen.Query(); got != "alphabeta" {
		t.Fatalf("query=%q", got)
	}
	if screen.generation == 0 {
		t.Fatal("typing should bump generation")
	}
}

func TestFindInFilesNavigationClampsAndOpens(t *testing.T) {
	screen, host := searchHost(t)
	screen.SetQuery("x")
	screen.ScheduleSearch()
	results := []fileio.ProjectSearchMatch{
		{Path: "/root/a.go", RelativePath: "a.go", Line: 1, LineText: "alpha", NameOnly: true},
		{Path: "/root/b.go", RelativePath: "b.go", Line: 2, LineText: "beta", NameOnly: true},
		{Path: "/root/c.go", RelativePath: "c.go", Line: 3, LineText: "gamma", NameOnly: true},
	}
	screen.ApplySearchResults(screen.generation, results, nil, 12*time.Millisecond)
	// Three files → header+match per file: 6 display rows, selection starts
	// on the first MATCH row (row 1), which is result 0.
	if screen.DisplayRowCount() != 6 {
		t.Fatalf("display rows=%d want 6", screen.DisplayRowCount())
	}
	if screen.Selected() != 0 || screen.SelectedRow() != 1 || screen.SelectedRowIsHeader() {
		t.Fatalf("initial selection=%d row=%d header=%v", screen.Selected(), screen.SelectedRow(), screen.SelectedRowIsHeader())
	}
	for _, code := range []rune{tea.KeyDown, tea.KeyUp, tea.KeyTab} {
		host.Handle(tea.KeyPressMsg{Code: code})
		if code == tea.KeyTab { // the folder and the file names come first
			host.Handle(tea.KeyPressMsg{Code: code})
			host.Handle(tea.KeyPressMsg{Code: code})
		}
		if host.Focused() != ListID || screen.SelectedRow() != 1 {
			t.Fatalf("search handoff: focus=%s row=%d", host.Focused(), screen.SelectedRow())
		}
		host.Handle(tea.KeyPressMsg{Code: tea.KeyUp})
		if host.Focused() != QueryID || screen.Query() != "x" {
			t.Fatalf("Up from first match: focus=%s query=%s", host.Focused(), screen.Query())
		}
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
	host.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
	if screen.Selected() != 1 || !screen.SelectedRowIsHeader() {
		t.Fatalf("down onto b.go header: selection=%d header=%v", screen.Selected(), screen.SelectedRowIsHeader())
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
	if screen.Selected() != 1 || screen.SelectedRowIsHeader() {
		t.Fatalf("down onto b.go match: selection=%d header=%v", screen.Selected(), screen.SelectedRowIsHeader())
	}
	for range 3 {
		host.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
	}
	if screen.Selected() != 2 || screen.SelectedRow() != 5 {
		t.Fatalf("clamp at end: selection=%d row=%d", screen.Selected(), screen.SelectedRow())
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyUp})
	if screen.Selected() != 2 || !screen.SelectedRowIsHeader() {
		t.Fatalf("up onto c.go header: selection=%d header=%v", screen.Selected(), screen.SelectedRowIsHeader())
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyHome})
	if screen.Selected() != 0 || screen.SelectedRow() != 0 {
		t.Fatalf("home=%d row=%d", screen.Selected(), screen.SelectedRow())
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyEnd})
	if screen.Selected() != 2 || screen.SelectedRow() != 5 {
		t.Fatalf("end=%d row=%d", screen.Selected(), screen.SelectedRow())
	}
}

func TestFindInFilesEscAndEnterEmitOwnerScreenedMessages(t *testing.T) {
	screen, host := searchHost(t)
	screen.SetQuery("x")
	screen.ScheduleSearch()
	screen.ApplySearchResults(screen.generation, []fileio.ProjectSearchMatch{{
		Path: "/root/x.go", RelativePath: "x.go", Line: 5, LineText: "needle", NameOnly: true,
	}}, nil, 3*time.Millisecond)

	open := host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	if open.Cmd == nil {
		t.Fatal("Enter on result should emit a command")
	}
	if msg, ok := open.Cmd().(OpenMsg); !ok || msg.Match.Path != "/root/x.go" {
		t.Fatalf("open message=%#v", open)
	} else if msg.Screen != screen {
		t.Fatalf("open owner=%p, want %p", msg.Screen, screen)
	}

	close := host.Handle(tea.KeyPressMsg{Code: tea.KeyEsc})
	if close.Cmd == nil {
		t.Fatal("Esc should emit close command")
	}
	if msg, ok := close.Cmd().(CloseMsg); !ok || msg.Screen != screen {
		t.Fatalf("close message=%#v", close)
	}
}

func TestFindInFilesFirstQueryNavigationSynchronizesPreviewAndOpen(t *testing.T) {
	screen, host := searchHost(t)
	screen.SetQuery("x")
	screen.ScheduleSearch()
	screen.ApplySearchResults(screen.generation, []fileio.ProjectSearchMatch{
		{Path: "/root/a.go", RelativePath: "a.go", Line: 1, LineText: "alpha", NameOnly: true},
		{Path: "/root/b.go", RelativePath: "b.go", Line: 2, LineText: "beta", NameOnly: true},
	}, nil, time.Millisecond)

	host.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
	if screen.Selected() != 0 || screen.SelectedRowIsHeader() {
		t.Fatalf("first Down skipped a.go: result=%d row=%d", screen.Selected(), screen.SelectedRow())
	}
	// Rows: a.go header, a.go match, b.go header, b.go match. Stepping onto
	// b.go's header already selects (and previews) its first match.
	host.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
	if screen.Selected() != 1 || !screen.SelectedRowIsHeader() {
		t.Fatalf("down selected=%d header=%v, want result 1 on header", screen.Selected(), screen.SelectedRowIsHeader())
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
	if screen.Selected() != 1 || screen.SelectedRowIsHeader() {
		t.Fatalf("down selected=%d header=%v, want match row", screen.Selected(), screen.SelectedRowIsHeader())
	}

	result := host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	if result.Cmd == nil {
		t.Fatal("Enter should emit an open command")
	}
	msg, ok := result.Cmd().(OpenMsg)
	if !ok || msg.Match.Path != "/root/b.go" || msg.Screen != screen {
		t.Fatalf("open message=%#v", msg)
	}
}

func TestFindInFilesRegexShortcutReschedulesSearch(t *testing.T) {
	screen, host := searchHost(t)
	screen.SetQuery("needle")
	screen.queryField.field.SetDebounce(0)
	host.Handle(tea.KeyPressMsg{Code: tea.KeyDown})

	result := host.Handle(tea.KeyPressMsg{Code: 'r', Mod: tea.ModCtrl})
	if !screen.Regex() {
		t.Fatal("Ctrl+R should enable regex")
	}
	if result.Cmd == nil {
		t.Fatal("Ctrl+R should reschedule search")
	}
	debounced, ok := result.Cmd().(ui.SearchDebouncedMsg)
	if !ok {
		t.Fatalf("Ctrl+R produced %T, want SearchDebouncedMsg", result.Cmd())
	}
	requestCmd := screen.HandleSearchDebounced(debounced)
	if requestCmd == nil {
		t.Fatal("accepted debounce should emit a search request")
	}
	request, ok := requestCmd().(SearchRequestMsg)
	if !ok || !request.Options.Regex || request.Screen != screen {
		t.Fatalf("search request=%#v", request)
	}
}

func TestFindInFilesCaseToggleReschedulesSearch(t *testing.T) {
	screen, host := searchHost(t)
	screen.SetQuery("Needle")
	screen.queryField.field.SetDebounce(0)

	result := host.Handle(tea.MouseClickMsg{X: screen.caseToggle.Bounds().X, Y: screen.caseToggle.Bounds().Y, Button: tea.MouseLeft})
	if !screen.CaseSensitive() {
		t.Fatal("case-sensitive toggle did not change state")
	}
	if result.Cmd == nil {
		t.Fatal("case-sensitive toggle should reschedule search")
	}
	debounced, ok := result.Cmd().(ui.SearchDebouncedMsg)
	if !ok {
		t.Fatalf("toggle produced %T, want SearchDebouncedMsg", result.Cmd())
	}
	requestCmd := screen.HandleSearchDebounced(debounced)
	request, ok := requestCmd().(SearchRequestMsg)
	if !ok || !request.Options.CaseSensitive || request.Screen != screen {
		t.Fatalf("search request=%#v", request)
	}

	close := host.Handle(tea.KeyPressMsg{Code: tea.KeyEsc})
	if close.Cmd == nil {
		t.Fatal("Escape on an option toggle should close Find in Files")
	}
	if msg, ok := close.Cmd().(CloseMsg); !ok || msg.Screen != screen {
		t.Fatalf("close message=%#v", close)
	}
}

func TestFindInFilesDoubleClickActivatesAndSingleClickJustSelects(t *testing.T) {
	screen, host := searchHost(t)
	screen.SetQuery("x")
	screen.ScheduleSearch()
	screen.ApplySearchResults(screen.generation, []fileio.ProjectSearchMatch{{
		Path: "/root/z.go", RelativePath: "z.go", Line: 9, LineText: "zed", NameOnly: true,
	}}, nil, 1*time.Millisecond)

	// Row 0 of the list is the z.go group header, row 1 is the match row.
	host.Layout()
	y := screen.list.Bounds().Y + 1
	first := host.Handle(tea.MouseClickMsg{X: 4, Y: y, Button: tea.MouseLeft})
	if first.Cmd != nil {
		t.Fatalf("first click emitted command=%#v", first)
	}
	if screen.Selected() != 0 || screen.SelectedRowIsHeader() {
		t.Fatalf("first click selected=%d header=%v", screen.Selected(), screen.SelectedRowIsHeader())
	}
	second := host.Handle(tea.MouseClickMsg{X: 4, Y: y, Button: tea.MouseLeft})
	if second.Cmd == nil {
		t.Fatal("second click should emit a command")
	}
	if msg, ok := second.Cmd().(OpenMsg); !ok {
		t.Fatalf("double click message=%#v", msg)
	}
}

func TestFindInFilesOwnerScreeningRejectsStaleScreen(t *testing.T) {
	screen, host := searchHost(t)
	other := New(theme.DefaultDark())
	if screen.AcceptsSearch(other, 1) {
		t.Fatal("AcceptsSearch must reject a different screen")
	}
	screen.SetQuery("needle")
	if !screen.AcceptsSearch(screen, screen.generation) {
		t.Fatal("AcceptsSearch should accept matching screen+generation")
	}
	if screen.AcceptsSearch(screen, screen.generation+99) {
		t.Fatal("AcceptsSearch should reject stale generation")
	}
	screen.SetQuery("")
	if screen.AcceptsSearch(screen, screen.generation) {
		t.Fatal("AcceptsSearch should reject empty query")
	}
	_ = host
}

func TestFindInFilesStatusUpdatesFromResults(t *testing.T) {
	screen, _ := searchHost(t)
	screen.SetQuery("x")
	screen.ScheduleSearch()
	screen.ApplySearchResults(screen.generation, []fileio.ProjectSearchMatch{
		{Path: "/root/a.go", RelativePath: "a.go", Line: 1, LineText: "a", NameOnly: true},
		{Path: "/root/a.go", RelativePath: "a.go", Line: 2, LineText: "b", NameOnly: true},
		{Path: "/root/b.go", RelativePath: "b.go", Line: 3, LineText: "c", NameOnly: true},
	}, nil, 7*time.Millisecond)
	if screen.status.Text() != "3 in 2 files" {
		t.Fatalf("status=%q", screen.status.Text())
	}
}

// The results and the preview share the window. The preview names its file and
// opens it; a drag of the line between them moves the border.
func TestFindInFilesLayoutAllocatesListAndPreviewRectangles(t *testing.T) {
	screen, host := groupedHost(t)
	host.Layout()
	list, divider, preview := screen.list.Bounds(), screen.divider.Bounds(), screen.preview.Bounds()
	if list.Empty() || divider.Y != list.Y+list.H || screen.previewHead.Y != divider.Y+1 || preview.Y != divider.Y+2 || preview.Y+preview.H != 24 {
		t.Fatalf("list %+v, divider %+v, head %+v, preview %+v", list, divider, screen.previewHead, preview)
	}
	if open := screen.actions.Bounds(); open.Y != screen.previewHead.Y || open.X+open.W != preview.X+preview.W-ui.WindowInset {
		t.Fatalf("Open stands at %+v", open)
	}
	res := host.Handle(tea.MouseClickMsg{X: 10, Y: divider.Y, Button: tea.MouseLeft})
	if !res.Handled || !host.HasPointerCapture() {
		t.Fatalf("click divider: handled=%v capture=%v", res.Handled, host.HasPointerCapture())
	}
	host.Handle(tea.MouseMotionMsg{X: 10, Y: divider.Y + 3, Button: tea.MouseLeft})
	host.Layout()
	if got := screen.list.Bounds().H; got != list.H+3 {
		t.Fatalf("after a drag of 3 rows the list has %d rows, want %d", got, list.H+3)
	}
}

// Go to File starts with the recent files, ready to open, and comes back to
// them when the text is empty again.
func TestGoToFileStartsWithRecentFiles(t *testing.T) {
	screen, host := searchHost(t)
	screen.SetMode(ModeFiles)
	screen.SetRecent([]fileio.ProjectSearchMatch{
		{Path: "/root/api/server.go", RelativePath: "api/server.go", NameOnly: true},
		{Path: "/root/main.go", RelativePath: "main.go", NameOnly: true},
	})
	show := func() string {
		host.Layout()
		buf := surface.NewCellBuffer(80, 24)
		host.Paint(buf)
		note, _ := screen.WindowNote()
		return note + "\n" + bufferText(buf)
	}
	if text := show(); !strings.Contains(text, "Recent files") || !strings.Contains(text, "server.go  api") || !strings.Contains(text, "main.go") {
		t.Fatalf("the recent files:\n%s", text)
	}
	if msg, ok := screen.openSelected()().(OpenMsg); !ok || msg.Match.Path != "/root/api/server.go" {
		t.Fatalf("Enter opens %+v", msg)
	}
	host.Handle(tea.PasteMsg{Content: "ma"})
	if text := show(); strings.Contains(text, "Recent files") || len(screen.Results()) != 0 {
		t.Fatalf("a search kept the recent files:\n%s", text)
	}
	screen.ApplySearchResults(screen.Generation(), nil, nil, 0)
	if text := show(); !strings.Contains(text, "No matches") {
		t.Fatalf("no match:\n%s", text)
	}
	for range 2 {
		host.Handle(tea.KeyPressMsg{Code: tea.KeyBackspace})
	}
	if text := show(); !strings.Contains(text, "Recent files") || screen.Selected() != 0 {
		t.Fatalf("an empty search did not bring them back:\n%s", text)
	}
}

func searchHost(t *testing.T) (*Screen, *ui.Host) {
	t.Helper()
	th := theme.DefaultDark()
	screen := New(th)
	screen.Open(t.TempDir())
	component := ui.NewComponentWidget(th, screen, 80, 24)
	host := component.Host()
	host.Resize(80, 24)
	host.Layout()
	screen.SetFocusHandler(component.Focus)
	screen.SetLayoutHandler(host.MarkLayout)
	screen.FocusQuery()
	return screen, host
}

func TestFindInFilesTogglesSitOnTheRight(t *testing.T) {
	screen, _ := searchHost(t)
	if screen.caseToggle.Bounds().X <= screen.queryField.Bounds().X {
		t.Fatalf("case toggle X=%d should be right of query X=%d", screen.caseToggle.Bounds().X, screen.queryField.Bounds().X)
	}
	if screen.regexToggle.Bounds().X <= screen.caseToggle.Bounds().X {
		t.Fatalf("regex toggle should sit to the right of case")
	}
}

func TestProjectDiscoveryPreviewHighlightsOnlyMatchedRunes(t *testing.T) {
	s, _ := searchHost(t)
	s.SetQuery("hwe")
	s.ScheduleSearch()
	s.ApplySearchResults(s.Generation(), []fileio.ProjectSearchMatch{{Path: "a.go", RelativePath: "a.go", Line: 1, EndLine: 1, Column: 0, EndColumn: 16, LineText: "HandleWorkspaceEvent", FuzzyOnly: true, TextMatches: []int{0, 6, 15}}}, nil, 0)
	mountPreview(t, s, "HandleWorkspaceEvent")
	if s.previewSrc == nil {
		t.Fatal("missing discovery preview")
	}
	hits := s.previewSrc.Search().PreviewMatches
	if len(hits) != 3 {
		t.Fatalf("discovery became one misleading contiguous match: %+v", hits)
	}
	for i, pos := range []int{0, 6, 15} {
		if hits[i].Start.Col != pos || hits[i].End.Col != pos+1 {
			t.Fatalf("highlight %d=%+v", i, hits[i])
		}
	}
	if s.canReplaceSelected() || s.replaceAll() != nil {
		t.Fatal("discovery preview enabled replacement")
	}
}

func TestReplaceInFilesLayoutShowsReplaceRowAndButtons(t *testing.T) {
	th := theme.DefaultDark()
	screen := New(th)
	screen.OpenReplace(t.TempDir())
	component := ui.NewComponentWidget(th, screen, 80, 24)
	screen.SetFocusHandler(component.Focus)
	host := component.Host()
	host.Resize(80, 24)
	host.Layout()
	if screen.Mode() != ModeReplace {
		t.Fatal("expected replace mode")
	}
	if screen.replaceField.Bounds().Empty() || screen.replaceActions.Bounds().Empty() {
		t.Fatal("replace row should be laid out")
	}
	// The replacement stands below the text it replaces, with a line between
	// them, and the ink of both rows ends on one column.
	query, replace, filter, buttons := screen.queryField.Bounds(), screen.replaceField.Bounds(), screen.regexToggle.Bounds(), screen.replaceActions.Bounds()
	if replace.X != query.X || replace.X != ui.WindowInset || replace.Y != query.Y+2 || !slices.Contains(screen.WindowRules(), query.Y+1) {
		t.Fatalf("query %+v, replacement %+v, lines %v", query, replace, screen.WindowRules())
	}
	if filter.X+filter.W-1 != buttons.X+buttons.W || buttons.X+buttons.W != 80-ui.WindowInset {
		t.Fatalf("filters %+v and buttons %+v end apart", filter, buttons)
	}
	buf := surface.NewCellBuffer(80, 24)
	host.Paint(buf)
	painted := bufferText(buf)
	for _, label := range []string{"Replace with", "[ Replace ]", "[ Replace all… ]"} {
		if !strings.Contains(painted, label) {
			t.Fatalf("missing %q:\n%s", label, painted)
		}
	}
}

func TestReplaceInFilesEmitsReplaceMessages(t *testing.T) {
	th := theme.DefaultDark()
	screen := New(th)
	screen.OpenReplace(t.TempDir())
	component := ui.NewComponentWidget(th, screen, 80, 24)
	host := component.Host()
	host.Resize(80, 24)
	host.Layout()
	screen.SetFocusHandler(component.Focus)
	screen.SetQuery("alpha")
	screen.SetReplacement("omega")
	screen.ScheduleSearch()
	screen.ApplySearchResults(screen.Generation(), []fileio.ProjectSearchMatch{{
		Path: "/root/a.go", RelativePath: "a.go", Line: 1, Column: 0, EndColumn: 5,
		LineText: "alpha", TextMatches: []int{0, 1, 2, 3, 4},
	}}, nil, time.Millisecond)

	one := screen.replaceSelected()
	if one == nil {
		t.Fatal("replace one should emit")
	}
	msg, ok := one().(ReplaceMsg)
	if !ok || msg.All || msg.Replacement != "omega" || msg.Match.Path != "/root/a.go" {
		t.Fatalf("replace one=%#v", msg)
	}
	all := screen.replaceAll()
	if all == nil {
		t.Fatal("replace all should emit")
	}
	allMsg, ok := all().(ReplaceMsg)
	if !ok || !allMsg.All || allMsg.Query != "alpha" {
		t.Fatalf("replace all=%#v", allMsg)
	}
}

// With checked results no button replaces the other ones.
func TestReplaceInFilesTakesTheCheckedResults(t *testing.T) {
	th := theme.DefaultDark()
	screen := New(th)
	screen.OpenReplace(t.TempDir())
	component := ui.NewComponentWidget(th, screen, 100, 30)
	screen.SetFocusHandler(component.Focus)
	host := component.Host()
	screen.SetLayoutHandler(host.MarkLayout)
	host.Resize(100, 30)
	host.Layout()
	screen.SetQuery("alpha")
	screen.ScheduleSearch()
	var results []fileio.ProjectSearchMatch
	for _, name := range []string{"a.go", "b.go"} {
		results = append(results, fileio.ProjectSearchMatch{Path: "/root/" + name, RelativePath: name, Line: 1, EndColumn: 5, LineText: "alpha", TextMatches: []int{0, 1, 2, 3, 4}})
	}
	screen.ApplySearchResults(screen.Generation(), results, nil, time.Millisecond)
	paint := func() string {
		host.Layout()
		buf := surface.NewCellBuffer(100, 30)
		host.Paint(buf)
		return bufferText(buf)
	}
	paint()
	host.Focus(ListID)
	host.Handle(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
	if text := paint(); !strings.Contains(text, "[ Replace 1 selected… ]") || strings.Contains(text, "Replace all") {
		t.Fatalf("the buttons do not follow the check:\n%s", text)
	}
	cmd := screen.replaceAll()
	if cmd == nil {
		t.Fatal("the button did nothing")
	}
	if request := cmd().(ReplaceMsg); request.All || len(request.Matches) != 1 {
		t.Fatalf("the button takes %+v", request)
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyEsc})
	if text := paint(); !strings.Contains(text, "[ Replace all… ]") {
		t.Fatalf("Esc kept the checked button:\n%s", text)
	}
}

func bufferText(buf *surface.CellBuffer) string {
	var result strings.Builder
	for y := 0; y < buf.Height(); y++ {
		for x := 0; x < buf.Width(); x++ {
			r := buf.Get(x, y).Char
			if r == 0 {
				r = ' '
			}
			result.WriteRune(r)
		}
		result.WriteByte('\n')
	}
	return filepath.ToSlash(result.String())
}

func mountPreview(t testing.TB, s *Screen, text string) {
	t.Helper()
	doc, err := editor.PreparePreview(context.Background(), s.SelectedFilePath(), []byte(text), editor.DefaultTabWidth)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := PrepareFilePreview(context.Background(), doc, s.SelectedFilePath(), s.Results())
	if err != nil {
		t.Fatal(err)
	}
	s.SetFilePreview(preview, 0, 0, "")
}

func TestResultGroupsUseExactVisibleLocations(t *testing.T) {
	s, h := searchHost(t)
	s.SetQuery("word")
	s.ScheduleSearch()
	results := []fileio.ProjectSearchMatch{{Path: "a", RelativePath: "a", Line: 1, EndColumn: 4, LineText: "word"}, {Path: "a", RelativePath: "a", Line: 2, EndColumn: 4, LineText: "word"}, {Path: "b", RelativePath: "b", Line: 1, EndColumn: 4, LineText: "word"}}
	s.ApplySearchResults(s.generation, results, nil, 0)
	h.MarkLayout()
	h.Layout()
	h.Focus(ListID)
	h.Handle(tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
	open := OpenMsg{Screen: s, Generation: s.Generation(), Match: results[2]}
	if got, _ := s.ActionMatches(open); len(got) != 3 {
		t.Fatalf("select all included headers or missed results: %v", got)
	}
	s.toggleGroup(0)
	if got, _ := s.ActionMatches(open); len(got) != 1 || got[0].Path != "b" {
		t.Fatalf("hidden target survived: %v", got)
	}
	s.SetQuery("later")
	s.ScheduleSearch()
	if got, _ := s.ActionMatches(open); len(got) > 0 {
		t.Fatal("stale results still actionable")
	}
}

func TestGoToFileWindowsRecentNameAndFolder(t *testing.T) {
	const path = `C:\project\assets\diagram.svg`
	recent := []fileio.ProjectSearchMatch{{Path: path, RelativePath: `assets\diagram.svg`, NameOnly: true}}
	s, host := searchHost(t)
	s.SetMode(ModeFiles)
	s.SetRecent(recent)
	host.Layout()
	buf := surface.NewCellBuffer(80, 24)
	host.Paint(buf)
	text := bufferText(buf)
	if !strings.Contains(text, "diagram.svg  assets") || strings.Contains(text, "assets/diagram.svg") {
		t.Errorf("desktop did not put diagram.svg before assets")
	}
	for y, line := range strings.Split(text, "\n") {
		if before, _, ok := strings.Cut(line, "diagram.svg  assets"); ok {
			x := len([]rune(before)) + len("diagram.svg  ")
			if buf.Get(x, y).FG != s.tokens.Color(ui.ColorMuted) {
				t.Error("the folder does not use muted ink")
			}
		}
	}
	if got := s.openSelected()().(OpenMsg).Match.Path; got != path {
		t.Errorf("opened %q", got)
	}
	_, phone := phoneSearch(t, ModeFiles, recent, nil)
	rows := phoneScreen(phone)
	i := slices.IndexFunc(rows, func(row string) bool { return strings.Contains(row, "diagram.svg") })
	if i < 0 || i+1 >= len(rows) || !strings.Contains(rows[i+1], "assets") {
		t.Errorf("phone did not put assets below diagram.svg")
	}
}
