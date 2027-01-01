package activitylist

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

const (
	testW        = 26
	testH        = 12
	shortListTop = 1 // Short sidebars leave no gap between search and rows.
)

func gitItems(n int) []ui.ListItem {
	items := make([]ui.ListItem, 0, n)
	for i := range n {
		items = append(items, ui.ListItem{
			ID:     fmt.Sprintf("git:/repo/file%02d.go", i),
			Label:  fmt.Sprintf("file%02d.go", i),
			Detail: "M",
		})
	}
	return items
}

func newTestScreen(t *testing.T, items []ui.ListItem) (*Screen, *ui.Host) {
	t.Helper()
	th := theme.DefaultDark()
	s := New(th)
	s.SetHeading("Git")
	s.SetItems(items)
	host := ui.NewHost(th, s)
	host.Resize(testW, testH)
	host.Layout()
	return s, host
}

// paintFrame relayouts before painting, mirroring the root host's
// unconditional per-frame MarkLayout in renderShellToSurface.
func paintFrame(host *ui.Host, w, h int) *surface.CellBuffer {
	buf := surface.NewCellBuffer(w, h)
	host.MarkLayout()
	host.Paint(buf)
	return buf
}

func rowText(buf *surface.CellBuffer, y int) string {
	var b strings.Builder
	for x := 0; x < buf.Width(); x++ {
		c := buf.Get(x, y)
		if c.Char != 0 {
			b.WriteRune(c.Char)
		}
	}
	return strings.TrimRight(b.String(), " ")
}

func TestFocusedFilterArrowKeysNavigateFilteredRows(t *testing.T) {
	s, host := newTestScreen(t, gitItems(4))
	host.Focus(FilterID)
	for _, key := range []rune{'f', 'i', 'l', 'e'} {
		host.Handle(tea.KeyPressMsg{Code: key, Text: string(key)})
	}
	for _, step := range []struct {
		key   rune
		focus ui.ComponentID
		row   int
	}{
		{tea.KeyDown, ListID, 0}, {tea.KeyDown, ListID, 1},
		{tea.KeyTab, FilterID, 1}, {tea.KeyTab, ListID, 0},
		{tea.KeyUp, FilterID, 0}, {tea.KeyUp, ListID, 0},
	} {
		result := host.Handle(tea.KeyPressMsg{Code: step.key})
		if !result.Handled || host.Focused() != step.focus || s.list.inner.SelectedIndex() != step.row || s.Query() != "file" {
			t.Fatalf("after %v: focus=%s row=%d query=%q", step.key, host.Focused(), s.list.inner.SelectedIndex(), s.Query())
		}
	}
}

func TestWheelScrollsViewportAndReachesEnd(t *testing.T) {
	s, host := newTestScreen(t, gitItems(40))
	paintFrame(host, testW, testH)

	host.Handle(tea.MouseWheelMsg{X: 5, Y: 6, Button: tea.MouseWheelDown})
	if got := s.list.inner.Scroll().Offset(); got != 3 {
		t.Fatalf("offset after one wheel = %d want 3", got)
	}
	buf := paintFrame(host, testW, testH)
	if got := s.list.inner.Scroll().Offset(); got != 3 {
		t.Fatalf("offset after repaint = %d want 3 (per-frame relayout must not reset scroll)", got)
	}
	if !strings.Contains(rowText(buf, shortListTop), "file03.go") {
		t.Fatalf("first visible row = %q want file03.go", rowText(buf, shortListTop))
	}

	for range 40 {
		host.Handle(tea.MouseWheelMsg{X: 5, Y: 6, Button: tea.MouseWheelDown})
	}
	maxOff := s.list.inner.Scroll().MaxOffset()
	if got := s.list.inner.Scroll().Offset(); got != maxOff {
		t.Fatalf("offset=%d want clamp at MaxOffset %d", got, maxOff)
	}
	buf = paintFrame(host, testW, testH)
	if !strings.Contains(rowText(buf, testH-1), "file39.go") {
		t.Fatalf("bottom row = %q want last item visible", rowText(buf, testH-1))
	}

	host.Handle(tea.MouseWheelMsg{X: 5, Y: 6, Button: tea.MouseWheelUp})
	if got := s.list.inner.Scroll().Offset(); got != maxOff-3 {
		t.Fatalf("wheel up offset=%d want %d", got, maxOff-3)
	}
}

func TestWheelOverHeadingAndGapColumnScrolls(t *testing.T) {
	s, host := newTestScreen(t, gitItems(40))
	paintFrame(host, testW, testH)

	host.Handle(tea.MouseWheelMsg{X: 1, Y: 0, Button: tea.MouseWheelDown})
	if got := s.list.inner.Scroll().Offset(); got != 3 {
		t.Fatalf("wheel over icon column offset=%d want 3", got)
	}
	barX := s.listWidth(ui.Rect{W: testW, H: testH})
	host.Handle(tea.MouseWheelMsg{X: barX, Y: 5, Button: tea.MouseWheelDown})
	if got := s.list.inner.Scroll().Offset(); got != 6 {
		t.Fatalf("wheel over scrollbar offset=%d want 6", got)
	}
}

func TestPerFrameSetItemsPreservesScrollAndSelection(t *testing.T) {
	s, host := newTestScreen(t, gitItems(40))
	frame := func() {
		s.SetHeading("Git")
		s.SetItems(gitItems(40))
		paintFrame(host, testW, testH)
	}
	frame()

	first := host.Handle(tea.MouseClickMsg{X: 4, Y: shortListTop + 3, Button: tea.MouseLeft})
	if first.Action != nil {
		t.Fatalf("single click must not activate: %+v", first.Action)
	}
	host.Handle(tea.MouseReleaseMsg{X: 4, Y: shortListTop + 3, Button: tea.MouseLeft})
	if sel, ok := s.list.inner.Selected(); !ok || sel.ID != "git:/repo/file03.go" {
		t.Fatalf("selected after click = %+v", sel)
	}
	for range 4 {
		host.Handle(tea.MouseWheelMsg{X: 5, Y: 6, Button: tea.MouseWheelDown})
	}
	// Quick notches move further than single ones.
	scrolled := s.list.inner.Scroll().Offset()
	if scrolled < 4*ui.WheelNotch {
		t.Fatalf("offset after wheel=%d want at least %d", scrolled, 4*ui.WheelNotch)
	}

	frame()
	frame()
	if got := s.list.inner.Scroll().Offset(); got != scrolled {
		t.Fatalf("offset after identical refresh frames=%d want %d", got, scrolled)
	}
	if sel, ok := s.list.inner.Selected(); !ok || sel.ID != "git:/repo/file03.go" {
		t.Fatalf("selection lost across refresh: %+v", sel)
	}

	changed := append([]ui.ListItem{{ID: "git:/repo/aaa.go", Label: "aaa.go", Detail: "A"}}, gitItems(40)...)
	s.SetItems(changed)
	paintFrame(host, testW, testH)
	if got := s.list.inner.Scroll().Offset(); got != scrolled {
		t.Fatalf("offset after data change=%d want %d", got, scrolled)
	}
	if idx := s.list.inner.SelectedIndex(); idx != 4 {
		selected, _ := s.list.inner.Selected()
		t.Fatalf("selection should follow its ID to index 4, got %d (%s)", idx, selected.ID)
	}
}

func TestTreeSearchShallowFirstWithParentContext(t *testing.T) {
	s, host := newTestScreen(t, []ui.ListItem{
		{ID: "one", Label: "Parent"},
		{ID: "child", Label: "Found child", Depth: 1},
		{ID: "deep", Label: "Found deep", Depth: 2},
		{ID: "two", Label: "Found root"},
		{ID: "other", Label: "Found other", Depth: 1},
	})
	host.Focus(FilterID)
	host.Handle(tea.PasteMsg{Content: "Found"})
	buf := paintFrame(host, testW, testH)
	if item, _ := s.SelectedItem(); item.ID != "two" {
		t.Fatalf("first selection = %s, want matching root", item.ID)
	}
	items := s.list.inner.Items()
	if len(items) != 8 || !items[1].Disabled || !items[3].Disabled || !items[5].Disabled || !items[6].Disabled ||
		items[2].ID != "child" || items[4].ID != "other" || items[7].ID != "deep" || items[7].Payload.(ui.ListItem).Depth != 2 {
		t.Fatalf("expected ranked hits with only their intervening parent rows, got %d rows", len(items))
	}
	var rows string
	for y := shortListTop; y < testH; y++ {
		rows += rowText(buf, y) + "\n"
	}
	for _, name := range []string{"Found root", "Found child", "Found other", "Found deep"} {
		i := strings.Index(rows, name)
		if i < 0 {
			t.Fatalf("missing or out of order: %s in %q", name, rows)
		}
		rows = rows[i+len(name):]
	}
}

func TestTreeSearchPrefersTypedCaseWithinDepth(t *testing.T) {
	s, host := newTestScreen(t, []ui.ListItem{
		{ID: "one", Label: "Agent"}, {ID: "nested", Label: "agent", Depth: 1}, {ID: "two", Label: "agent"},
	})
	host.Focus(FilterID)
	host.Handle(tea.PasteMsg{Content: "agent"})
	if item, _ := s.SelectedItem(); item.ID != "two" {
		t.Fatalf("first selection = %s, want exact case at the root", item.ID)
	}
}

func TestNewQueryStartsAtFirstResult(t *testing.T) {
	s, host := newTestScreen(t, gitItems(80))
	host.Focus(FilterID)
	host.Handle(tea.PasteMsg{Content: "file"})
	paintFrame(host, testW, testH)
	for range 5 {
		host.Handle(tea.MouseWheelMsg{X: 5, Y: 6, Button: tea.MouseWheelDown})
	}
	if s.ViewState().Offset == 0 {
		t.Fatal("wheel did not scroll the first result set")
	}
	host.Handle(tea.KeyPressMsg{Code: '0', Text: "0"})
	paintFrame(host, testW, testH)
	if s.Query() != "file0" || s.ViewState().Offset != 0 {
		t.Fatalf("new query kept the old viewport: %+v", s.ViewState())
	}
}

func TestKeyboardNavigationFollowsSelectionPastViewport(t *testing.T) {
	s, host := newTestScreen(t, gitItems(40))
	paintFrame(host, testW, testH)
	host.Focus(ListID)

	for range 15 {
		host.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
	}
	if idx := s.list.inner.SelectedIndex(); idx != 15 {
		t.Fatalf("selection=%d want 15", idx)
	}
	off := s.list.inner.Scroll().Offset()
	vh := s.list.inner.Scroll().Viewport()
	if 15 < off || 15 >= off+vh {
		t.Fatalf("selection 15 outside viewport [%d,%d)", off, off+vh)
	}
	buf := paintFrame(host, testW, testH)
	if !strings.Contains(rowText(buf, testH-1), "file15.go") {
		t.Fatalf("bottom row=%q want file15.go", rowText(buf, testH-1))
	}

	host.Handle(tea.KeyPressMsg{Code: tea.KeyEnd})
	if idx := s.list.inner.SelectedIndex(); idx != 39 {
		t.Fatalf("End selection=%d want 39", idx)
	}
	if got := s.list.inner.Scroll().Offset(); got != s.list.inner.Scroll().MaxOffset() {
		t.Fatalf("End offset=%d want MaxOffset %d", got, s.list.inner.Scroll().MaxOffset())
	}

	host.Handle(tea.KeyPressMsg{Code: tea.KeyHome})
	if idx := s.list.inner.SelectedIndex(); idx != 0 {
		t.Fatalf("Home selection=%d want 0", idx)
	}
	if got := s.list.inner.Scroll().Offset(); got != 0 {
		t.Fatalf("Home offset=%d want 0", got)
	}

	host.Handle(tea.KeyPressMsg{Code: tea.KeyPgDown})
	if idx := s.list.inner.SelectedIndex(); idx != vh {
		t.Fatalf("PgDn selection=%d want %d", idx, vh)
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyPgUp})
	if idx := s.list.inner.SelectedIndex(); idx != 0 {
		t.Fatalf("PgUp selection=%d want 0", idx)
	}
}

func TestSingleClickSelectsDoubleClickActivates(t *testing.T) {
	s, host := newTestScreen(t, gitItems(10))
	paintFrame(host, testW, testH)

	first := host.Handle(tea.MouseClickMsg{X: 3, Y: shortListTop + 2, Button: tea.MouseLeft})
	if first.Action != nil {
		t.Fatalf("first click must select only, got action %+v", first.Action)
	}
	host.Handle(tea.MouseReleaseMsg{X: 3, Y: shortListTop + 2, Button: tea.MouseLeft})
	if sel, _ := s.list.inner.Selected(); sel.ID != "git:/repo/file02.go" {
		t.Fatalf("selected=%+v want file02", sel)
	}

	second := host.Handle(tea.MouseClickMsg{X: 3, Y: shortListTop + 2, Button: tea.MouseLeft})
	if second.Action == nil || second.Action.ID != ActionActivate {
		t.Fatalf("double click action=%+v want %s", second.Action, ActionActivate)
	}
	if item, ok := second.Action.Payload.(ui.ListItem); !ok || item.ID != "git:/repo/file02.go" {
		t.Fatalf("payload=%+v", second.Action.Payload)
	}
	host.Handle(tea.MouseReleaseMsg{X: 3, Y: shortListTop + 2, Button: tea.MouseLeft})

	third := host.Handle(tea.MouseClickMsg{X: 3, Y: shortListTop + 2, Button: tea.MouseLeft})
	if third.Action != nil {
		t.Fatalf("click after activation must re-arm, got %+v", third.Action)
	}
	host.Handle(tea.MouseReleaseMsg{X: 3, Y: shortListTop + 2, Button: tea.MouseLeft})

	s.list.lastClickAt = time.Now().Add(-time.Second)
	slow := host.Handle(tea.MouseClickMsg{X: 3, Y: shortListTop + 2, Button: tea.MouseLeft})
	if slow.Action != nil {
		t.Fatalf("expired double-click window must not activate, got %+v", slow.Action)
	}
	host.Handle(tea.MouseReleaseMsg{X: 3, Y: shortListTop + 2, Button: tea.MouseLeft})

	host.Handle(tea.MouseClickMsg{X: 3, Y: shortListTop + 4, Button: tea.MouseLeft})
	host.Handle(tea.MouseReleaseMsg{X: 3, Y: shortListTop + 4, Button: tea.MouseLeft})
	other := host.Handle(tea.MouseClickMsg{X: 3, Y: shortListTop + 2, Button: tea.MouseLeft})
	if other.Action != nil {
		t.Fatalf("quick click on a different row must not activate, got %+v", other.Action)
	}
}

func TestEnterActivatesSelection(t *testing.T) {
	_, host := newTestScreen(t, gitItems(5))
	paintFrame(host, testW, testH)
	host.Focus(ListID)
	host.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
	res := host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	if res.Action == nil || res.Action.ID != ActionActivate {
		t.Fatalf("Enter action=%+v want %s", res.Action, ActionActivate)
	}
	if item, ok := res.Action.Payload.(ui.ListItem); !ok || item.ID != "git:/repo/file01.go" {
		t.Fatalf("payload=%+v", res.Action.Payload)
	}
}

func foldItems(folded bool) []ui.ListItem {
	items := []ui.ListItem{{ID: "agent:root", Label: "Main", Foldable: true, Folded: folded}}
	if !folded {
		items = append(items, ui.ListItem{ID: "agent:kid", Label: "Kid", Depth: 1, TreeLast: true})
	}
	return items
}

func chevronCell(buf *surface.CellBuffer, y int) int {
	for x := 0; x < buf.Width(); x++ {
		if c := buf.Get(x, y); c.Char == '▾' || c.Char == '▴' {
			return x
		}
	}
	return -1
}

func TestFoldChevronClickTogglesWithoutActivatingOrSelecting(t *testing.T) {
	for _, folded := range []bool{false, true} {
		s, host := newTestScreen(t, foldItems(folded))
		buf := paintFrame(host, testW, testH)
		x := chevronCell(buf, shortListTop)
		// The chevron ends the row: down while folded, up while open. The
		// label keeps the first column, as on rows that cannot fold.
		want := '▴'
		if folded {
			want = '▾'
		}
		if x < 0 || buf.Get(x, shortListTop).Char != want || buf.Get(2, shortListTop).Char != 'M' || x < testW/2 {
			t.Fatalf("folded=%v: chevron not painted at the end, row=%q", folded, rowText(buf, shortListTop))
		}
		host.Handle(tea.MouseMotionMsg{X: x, Y: shortListTop})
		if c := paintFrame(host, testW, testH).Get(x, shortListTop); c.FG != s.tokens.Color(ui.ColorAccent) {
			t.Fatalf("folded=%v: the disclosure did not use shared hover ink: %+v", folded, c)
		}
		host.Handle(tea.MouseMotionMsg{X: 2, Y: shortListTop})
		if c := paintFrame(host, testW, testH).Get(x, shortListTop); c.FG == s.tokens.Color(ui.ColorAccent) {
			t.Fatalf("folded=%v: the row label still highlights the disclosure: %+v", folded, c)
		}
		res := host.Handle(tea.MouseClickMsg{X: x, Y: shortListTop, Button: tea.MouseLeft})
		if res.Action == nil || res.Action.ID != ActionToggleFold {
			t.Fatalf("folded=%v: chevron click action=%+v want %s", folded, res.Action, ActionToggleFold)
		}
		if item, ok := res.Action.Payload.(ui.ListItem); !ok || item.ID != "agent:root" || item.Folded != folded {
			t.Fatalf("folded=%v: payload=%+v", folded, res.Action.Payload)
		}
		host.Handle(tea.MouseReleaseMsg{X: x, Y: shortListTop, Button: tea.MouseLeft})

		// The label is not the chevron: it keeps the arm-then-open policy.
		label := host.Handle(tea.MouseClickMsg{X: 2, Y: shortListTop, Button: tea.MouseLeft})
		if label.Action != nil {
			t.Fatalf("folded=%v: first click on the label must only select, got %+v", folded, label.Action)
		}
	}
}

// A row that can fold spends no column at its start: its count and
// chevron are one touch target at its end, beside the detail column.
func TestFoldCountAndChevronShareOneTargetAtTheEnd(t *testing.T) {
	items := []ui.ListItem{
		{ID: "agent:root", Label: "Lorenzo", Icon: "✓", Foldable: true, Folded: true, Detail: "10d", Trailing: ui.RowBadges{"+4"}},
		{ID: "agent:plain", Label: "June", Icon: "✓", Detail: "55m"},
	}
	_, host := newTestScreen(t, items)
	buf := paintFrame(host, testW, testH)
	fold, plain := rowText(buf, shortListTop), rowText(buf, shortListTop+1)
	if !strings.HasPrefix(fold, "  ✓ Lorenzo") || !strings.HasPrefix(plain, "  ✓ June") || !strings.Contains(fold, "+4 ▾") {
		t.Fatalf("rows:\n%s\n%s", fold, plain)
	}
	if strings.Index(fold, "10d")-strings.Index(fold, "+4") <= 0 || utf8.RuneCountInString(fold[:strings.LastIndex(fold, "d")]) != utf8.RuneCountInString(plain[:strings.LastIndex(plain, "m")]) {
		t.Fatalf("the detail column moved:\n%s\n%s", fold, plain)
	}
	before, _, _ := strings.Cut(fold, "+4")
	res := host.Handle(tea.MouseClickMsg{X: utf8.RuneCountInString(before), Y: shortListTop, Button: tea.MouseLeft})
	if res.Action == nil || res.Action.ID != ActionToggleFold {
		t.Fatalf("a tap on the count did not fold: %+v", res.Action)
	}
}

func TestFoldKeysFoldAndUnfoldOnlyTheMatchingState(t *testing.T) {
	_, host := newTestScreen(t, foldItems(false))
	paintFrame(host, testW, testH)
	host.Focus(ListID)
	if res := host.Handle(tea.KeyPressMsg{Code: tea.KeyRight}); res.Action != nil {
		t.Fatalf("Right on an open subtree must not act, got %+v", res.Action)
	}
	res := host.Handle(tea.KeyPressMsg{Code: tea.KeyLeft})
	if res.Action == nil || res.Action.ID != ActionToggleFold {
		t.Fatalf("Left on an open subtree action=%+v want %s", res.Action, ActionToggleFold)
	}

	_, host = newTestScreen(t, foldItems(true))
	paintFrame(host, testW, testH)
	host.Focus(ListID)
	if res := host.Handle(tea.KeyPressMsg{Code: tea.KeyLeft}); res.Action != nil {
		t.Fatalf("Left on a folded subtree must not act, got %+v", res.Action)
	}
	res = host.Handle(tea.KeyPressMsg{Code: tea.KeyRight})
	if res.Action == nil || res.Action.ID != ActionToggleFold {
		t.Fatalf("Right on a folded subtree action=%+v want %s", res.Action, ActionToggleFold)
	}
}

func TestEmptyStateAndDisabledPlaceholder(t *testing.T) {
	s, host := newTestScreen(t, nil)
	buf := paintFrame(host, testW, testH)
	page := ""
	for y := shortListTop; y < testH; y++ {
		page += rowText(buf, y) + "\n"
	}
	if !strings.Contains(page, "No items") {
		t.Fatalf("empty list must show %q:\n%s", "No items", page)
	}

	s.SetItems([]ui.ListItem{{ID: "none", Label: "Working tree clean", Disabled: true}})
	buf = paintFrame(host, testW, testH)
	if !strings.Contains(rowText(buf, shortListTop), "Working tree clean") {
		t.Fatalf("placeholder row=%q", rowText(buf, shortListTop))
	}
	if !buf.Get(2, shortListTop).FG.Equal(s.tokens.Color(ui.ColorMuted)) {
		t.Fatal("placeholder must paint muted")
	}
	res := host.Handle(tea.MouseClickMsg{X: 3, Y: shortListTop, Button: tea.MouseLeft})
	if res.Action != nil {
		t.Fatalf("placeholder must not activate: %+v", res.Action)
	}
	if idx := s.list.inner.SelectedIndex(); idx != -1 {
		t.Fatalf("placeholder must not be selectable, selection=%d", idx)
	}
}

func TestHoverHighlightsRowUnderPointerAndClears(t *testing.T) {
	s, host := newTestScreen(t, gitItems(10))
	paintFrame(host, testW, testH)

	host.Handle(tea.MouseMotionMsg{X: 4, Y: 5})
	buf := paintFrame(host, testW, testH)
	hover := s.tokens.TreeHoverBg()
	if !buf.Get(2, 5).BG.Equal(hover) {
		t.Fatal("row under pointer should paint hover bg")
	}
	if buf.Get(2, 3).BG.Equal(hover) {
		t.Fatal("rows away from the pointer must not paint hover")
	}

	host.Handle(tea.MouseMotionMsg{X: testW - 1, Y: 5})
	buf = paintFrame(host, testW, testH)
	if buf.Get(2, 5).BG.Equal(hover) {
		t.Fatal("hover must clear when the pointer leaves the list")
	}
}

func TestGitStatusDetailStaysVisibleOnLongPaths(t *testing.T) {
	long := ui.ListItem{
		ID:     "git:/repo/very/long/path.go",
		Label:  strings.Repeat("a", 60) + ".go",
		Detail: "M",
	}
	s, host := newTestScreen(t, []ui.ListItem{long})
	buf := paintFrame(host, testW, testH)
	listW := s.listWidth(ui.Rect{W: testW, H: testH})
	if got := buf.Get(listW-1, shortListTop).Char; got != 'M' {
		t.Fatalf("detail char=%q want M pinned right", got)
	}
	if !buf.Get(listW-1, shortListTop).FG.Equal(s.tokens.TreeGitModified()) {
		t.Fatal("git detail must use the tree git palette")
	}
	if !strings.Contains(rowText(buf, shortListTop), "…") {
		t.Fatalf("long label should be ellipsized: %q", rowText(buf, shortListTop))
	}
}

func TestLongListPaintsInsideListBounds(t *testing.T) {
	_, host := newTestScreen(t, gitItems(80))
	host.Resize(20, 6)
	host.Layout()
	host.Focus(ListID)
	host.Handle(tea.KeyPressMsg{Code: tea.KeyEnd})

	buf := surface.NewCellBuffer(20, 10)
	host.MarkLayout()
	host.Paint(buf)
	for y := 6; y < 10; y++ {
		if rowText(buf, y) != "" {
			t.Fatalf("row %d painted outside screen bounds: %q", y, rowText(buf, y))
		}
	}
	if !strings.Contains(rowText(buf, 5), "file79.go") {
		t.Fatalf("bottom viewport row=%q want file79.go", rowText(buf, 5))
	}
}

func TestHeaderLeavesRoomForSearchWithoutAnIcon(t *testing.T) {
	_, host := newTestScreen(t, gitItems(3))
	buf := paintFrame(host, testW, testH)
	got := rowText(buf, 0)
	if strings.Contains(got, "GIT") {
		t.Fatalf("panel name must not paint, row=%q", got)
	}
	if strings.Contains(got, "◈") {
		t.Fatalf("header row=%q unexpected panel icon", got)
	}
	if !strings.Contains(strings.ToLower(got), "search") {
		t.Fatalf("header row=%q want search field immediately after the icon", got)
	}
	if strings.Contains(rowText(buf, 1), "Search") {
		t.Fatal("search must share the icon row, not sit on the next line")
	}
	if !strings.Contains(rowText(buf, shortListTop), "file00") {
		t.Fatalf("first body row=%q want file00", rowText(buf, shortListTop))
	}
}

func TestHeaderSearchAlignsWithListRightEdge(t *testing.T) {
	s, host := newTestScreen(t, gitItems(3))
	buf := paintFrame(host, testW, testH)
	listW := s.listWidth(ui.Rect{W: testW, H: testH})
	searchBG := s.tokens.Color(ui.ColorSubPaneBg)
	for x := listW; x < s.contentWidth(ui.Rect{W: testW, H: testH}); x++ {
		if buf.Get(x, 0).BG.Equal(searchBG) {
			t.Fatalf("search bg at col %d extends past list width %d", x, listW)
		}
	}
}

func TestResourceIconTracksOpenItemNotKeyboardCursor(t *testing.T) {
	s, h := newTestScreen(t, []ui.ListItem{
		{ID: "local", Icon: "L", Label: "Local", Subtitle: "This computer", Active: true},
		{ID: "remote", Icon: "R", Label: "Remote", Subtitle: "Server"},
	})
	h.Focus(ListID)
	for _, key := range []rune{tea.KeyHome, tea.KeyEnd} {
		h.Handle(tea.KeyPressMsg{Code: key})
		buf := paintFrame(h, testW, testH)
		for i, ink := range []ui.SemanticColor{ui.ColorAccent, ui.ColorMuted} {
			y := shortListTop + 2*i
			if buf.Get(2, y).FG != s.tokens.Color(ink) || buf.Get(4, y).Attr.Has(cell.AttrUnderline) {
				t.Fatalf("key=%d row=%d: icon or keyboard style changed identity", key, y)
			}
			for _, row := range []int{y, y + 1} {
				if buf.Get(0, row).Content == s.tokens.Glyphs().FocusEdge || strings.TrimSpace(buf.Get(4, row).Content) == "" {
					t.Fatalf("padding and name/subtitle alignment: %q", rowText(buf, row))
				}
			}
		}
	}
}

func TestActiveResourceIsIndependentOfKeyboardCursorAndCommands(t *testing.T) {
	items := []ui.ListItem{
		{ID: "new", Icon: "+", Label: "New resource", Command: true},
		{ID: "current", Label: "Current resource", Subtitle: "/repo/current", Active: true},
		{ID: "other", Label: "Other resource", Subtitle: "/repo/other"},
	}
	s, host := newTestScreen(t, items)
	host.Focus(ListID)
	buf := paintFrame(host, testW, testH)
	if buf.Get(2, shortListTop).BG != s.tokens.TreeCursorBg() {
		t.Fatal("command does not use the normal focused sidebar background")
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyEnd})
	host.Focus(FilterID)
	buf = paintFrame(host, testW, testH)
	for _, row := range []int{shortListTop + 1, shortListTop + 2} {
		if buf.Get(2, row).BG != s.tokens.Color(ui.ColorSelection) {
			t.Fatal("the open resource lost its fill")
		}
	}
	if buf.Get(2, shortListTop).BG != s.tokens.Color(ui.ColorSubPaneBg) {
		t.Fatal("command lost its persistent control fill when focus left the list")
	}
	for _, row := range []int{shortListTop + 3, shortListTop + 4} {
		if buf.Get(2, row).BG != s.tokens.Color(ui.ColorBg) {
			t.Fatal("unfocused cursor/command falsely paints as current")
		}
	}
	// Refresh and ordering changes preserve identity, not a selected row index.
	s.SetItems([]ui.ListItem{items[0], items[2], items[1]})
	buf = paintFrame(host, testW, testH)
	if selected, _ := s.SelectedItem(); selected.ID != "other" || buf.Get(2, shortListTop+3).BG != s.tokens.Color(ui.ColorSelection) || buf.Get(0, shortListTop+3).Content == s.tokens.Glyphs().FocusEdge || buf.Get(2, shortListTop+3).FG != s.tokens.Color(ui.ColorFg) || !buf.Get(2, shortListTop+3).Attr.Has(cell.AttrBold) {
		t.Fatal("refresh changed browsing/current-resource identity")
	}
	// Hover is transient and never overwrites the committed resource flag.
	host.Handle(tea.MouseMotionMsg{X: 2, Y: shortListTop})
	buf = paintFrame(host, testW, testH)
	if buf.Get(2, shortListTop).BG != s.tokens.TreeHoverBg() {
		t.Fatal("command hover does not match other sidebar rows")
	}
	host.Handle(tea.MouseMotionMsg{X: testW - 1, Y: shortListTop})
	buf = paintFrame(host, testW, testH)
	if buf.Get(2, shortListTop).BG != s.tokens.Color(ui.ColorSubPaneBg) {
		t.Fatal("command lost its persistent control fill after pointer exit")
	}
	result := host.Handle(tea.MouseClickMsg{X: 2, Y: shortListTop, Button: tea.MouseLeft})
	if result.Action == nil || result.Action.ID != ActionActivate {
		t.Fatal("native command row did not activate on one click")
	}
}

func TestCommandBackgroundSurvivesBrowsingBlurRefreshAndThemeChange(t *testing.T) {
	items := []ui.ListItem{
		{ID: "new", Icon: "+", Label: "New Workspace…", Command: true},
		{ID: "current", Label: "ox", Subtitle: "/projects/ox", Active: true},
		{ID: "other", Label: "crude", Subtitle: "/projects/crude"},
	}
	s, host := newTestScreen(t, items)
	for _, th := range []*theme.Theme{theme.DefaultDark(), theme.DefaultLight()} {
		host.SetTheme(th)
		host.Focus(ListID)
		host.Handle(tea.KeyPressMsg{Code: tea.KeyEnd})
		assertIdleFill := func() {
			t.Helper()
			buf := paintFrame(host, testW, testH)
			for x := 1; x < s.list.Bounds().W-1; x++ { // its ends are round
				if buf.Get(x, shortListTop).BG != s.tokens.Color(ui.ColorSubPaneBg) || buf.Get(x, shortListTop).BG == s.tokens.Color(ui.ColorBg) {
					t.Fatal("New Workspace control background disappeared while browsing or unfocused")
				}
			}
			for _, row := range []int{shortListTop + 1, shortListTop + 2} {
				if buf.Get(2, row).BG != s.tokens.Color(ui.ColorSelection) {
					t.Fatal("the current workspace has no fill")
				}
			}
		}
		// Browsing another resource, leaving focus and refreshing must all retain
		// a real control surface, not borrow the resource's selected state.
		assertIdleFill()
		host.Focus(FilterID)
		assertIdleFill()
		host.Handle(tea.MouseMotionMsg{X: 2, Y: shortListTop})
		paintFrame(host, testW, testH)
		host.Handle(tea.MouseMotionMsg{X: testW - 1, Y: shortListTop})
		assertIdleFill()
		s.SetItems(append([]ui.ListItem(nil), items...))
		assertIdleFill()
		s.RestoreViewState(ViewState{Selection: "current"})
		assertIdleFill()
		result := host.Handle(tea.MouseClickMsg{X: 2, Y: shortListTop, Button: tea.MouseLeft})
		host.Handle(tea.MouseReleaseMsg{X: 2, Y: shortListTop, Button: tea.MouseLeft})
		if result.Action == nil || result.Action.Payload.(ui.ListItem).ID != "new" {
			t.Fatal("persistent control needs more than one click")
		}
	}
}

func TestSingleClickNavigationTargetsNameAndPathWithoutChangingPickerPolicy(t *testing.T) {
	items := []ui.ListItem{{ID: "new", Label: "New Workspace…", Command: true}, {ID: "other", Label: "crude", Subtitle: "/projects/crude"}}
	s, host := newTestScreen(t, items)
	s.SetActivateOnClick(true)
	for _, row := range []int{shortListTop + 1, shortListTop + 2} {
		result := host.Handle(tea.MouseClickMsg{X: 2, Y: row, Button: tea.MouseLeft})
		host.Handle(tea.MouseReleaseMsg{X: 2, Y: row, Button: tea.MouseLeft})
		if result.Action == nil || result.Action.Payload.(ui.ListItem).ID != "other" {
			t.Fatal("one navigation click did not request the exact workspace from both lines")
		}
	}
	s.SetActivateOnClick(false)
	result := host.Handle(tea.MouseClickMsg{X: 2, Y: shortListTop + 1, Button: tea.MouseLeft})
	if result.Action != nil {
		t.Fatal("workspace navigation activation leaked into picker-style collections")
	}
}

// A list that opens on one click still gets double clicks. The first click
// opens its row, and the list can change before the second click arrives,
// as when an opened agent moves to Current agents. The second click must not
// open the row that is now under the pointer.
func TestSingleClickListIgnoresTheSecondClickOfADoubleClick(t *testing.T) {
	items := []ui.ListItem{{ID: "new", Label: "New Chat", Command: true}, {ID: "newer", Label: "Andrew"}, {ID: "older", Label: "Carmen"}}
	s, host := newTestScreen(t, items)
	s.SetActivateOnClick(true)
	click := func(row int) *ui.Action {
		result := host.Handle(tea.MouseClickMsg{X: 2, Y: row, Button: tea.MouseLeft})
		host.Handle(tea.MouseReleaseMsg{X: 2, Y: row, Button: tea.MouseLeft})
		return result.Action
	}
	if action := click(shortListTop + 1); action == nil || action.Payload.(ui.ListItem).ID != "newer" {
		t.Fatal("one click did not open the agent")
	}
	// The opened agent leaves this list before the second click.
	s.SetItems([]ui.ListItem{items[0], items[2]})
	host.Layout()
	if action := click(shortListTop + 1); action != nil {
		t.Fatalf("the second click of a double click opened %+v", action.Payload)
	}
	if action := click(shortListTop + 1); action == nil || action.Payload.(ui.ListItem).ID != "older" {
		t.Fatal("a later click did not open the row under the pointer")
	}
}

func TestLoadingUsesLauncherProgressRuleWithoutMovingItems(t *testing.T) {
	items := []ui.ListItem{{ID: "new", Label: "New Workspace…", Command: true}, {ID: "current", Label: "ox", Subtitle: "/projects/ox", Active: true}}
	s, host := newTestScreen(t, items)
	const height = 18
	host.Resize(testW, height)
	paint := func(frame int) *surface.CellBuffer {
		host.SetFrame(frame)
		return paintFrame(host, testW, height)
	}
	before := paint(100)
	listBounds, _ := host.ScreenRect(ListID)
	if idle, ok := host.ScreenRect(ProgressID); ok && !idle.Empty() {
		t.Fatal("progress row painted at rest")
	}
	s.SetLoading(true)
	first := paint(100)
	progressBounds, ok := host.ScreenRect(ProgressID)
	if !ok || progressBounds.Y != 1 || progressBounds.H != 1 || progressBounds.W != s.list.Bounds().W {
		t.Fatal("standard launcher progress rule is not directly below search")
	}
	second := paint(1500)
	animated := false
	for x := 0; x < progressBounds.W; x++ {
		a, b := first.Get(x, progressBounds.Y), second.Get(x, progressBounds.Y)
		if a.Char != b.Char || a.BG != b.BG {
			t.Fatal("loading animation changed rule shape or background")
		}
		animated = animated || a.FG != b.FG
	}
	if !animated {
		t.Fatal("standard progress rule did not animate on the Host clock")
	}
	for y := listBounds.Y; y < height; y++ {
		if rowText(first, y) != rowText(before, y) || rowText(second, y) != rowText(before, y) {
			t.Fatal("loading inserted text or moved resource rows")
		}
	}
	s.SetLoading(false)
	settled, later := paint(1600), paint(4000)
	for x := 0; x < progressBounds.W; x++ {
		if settled.Get(x, progressBounds.Y) != later.Get(x, progressBounds.Y) {
			t.Fatal("settled progress rule kept animating")
		}
	}
	if got, _ := host.ScreenRect(ListID); got != listBounds {
		t.Fatal("refresh changed list geometry")
	}
	// First load has animation, not a false empty label or loading prose.
	s.SetItems(nil)
	s.SetLoading(true)
	loading := paint(5000)
	if text := rowText(loading, listTop); strings.Contains(text, "No items") || strings.Contains(text, "No matches") || strings.Contains(text, "Loading") {
		t.Fatal("pending first load added empty/loading text instead of just the progress animation")
	}
}

func TestResourceSubtitlesShareGeometryAndFollowTheme(t *testing.T) {
	items := []ui.ListItem{
		{ID: "new", Icon: "+", Label: "New resource", Command: true},
		{ID: "first", Label: "First", Subtitle: "/src/first", Active: true},
		{ID: "second", Label: "Second", Subtitle: "/src/second"},
	}
	s, host := newTestScreen(t, items)
	for _, th := range []*theme.Theme{theme.DefaultDark(), theme.DefaultLight()} {
		s.SetTheme(th)
		host.Focus(FilterID)
		buf := paintFrame(host, testW, testH)
		for row, text := range []string{"New resource", "First", "/src/first", "Second", "/src/second"} {
			if !strings.Contains(rowText(buf, shortListTop+row), text) {
				t.Fatalf("name/path row %d missing %q: %q", row, text, rowText(buf, shortListTop+row))
			}
		}
		for _, row := range []int{shortListTop + 2, shortListTop + 4} {
			if buf.Get(2, row).FG != s.tokens.Color(ui.ColorMuted) {
				t.Fatal("path text does not follow the current theme's muted token")
			}
		}
	}
	for _, row := range []int{3, 4} { // Both lines are the same resource, no spacer.
		item, ok := s.ItemAtLocalY(shortListTop + row)
		if !ok || item.ID != "second" {
			t.Fatal("path row is not part of its resource hit target")
		}
	}
	host.Handle(tea.MouseMotionMsg{X: 2, Y: shortListTop + 4})
	buf := paintFrame(host, testW, testH)
	for _, row := range []int{3, 4} {
		if buf.Get(2, shortListTop+row).BG != s.tokens.TreeHoverBg() {
			t.Fatal("path hover does not cover the whole resource")
		}
	}
	// A path click selects exactly its resource; the second click activates it.
	first := host.Handle(tea.MouseClickMsg{X: 2, Y: shortListTop + 4, Button: tea.MouseLeft})
	host.Handle(tea.MouseReleaseMsg{X: 2, Y: shortListTop + 4, Button: tea.MouseLeft})
	if selected, _ := s.SelectedItem(); first.Action != nil || selected.ID != "second" {
		t.Fatal("path click did not select the exact resource")
	}
	second := host.Handle(tea.MouseClickMsg{X: 2, Y: shortListTop + 4, Button: tea.MouseLeft})
	host.Handle(tea.MouseReleaseMsg{X: 2, Y: shortListTop + 4, Button: tea.MouseLeft})
	if second.Action == nil || second.Action.Payload.(ui.ListItem).ID != "second" {
		t.Fatal("path double-click did not activate the exact resource")
	}
	// Search indexes the retained full path, not just the row's name or badge.
	s.RestoreViewState(ViewState{Filter: "/src/second"})
	if len(s.list.inner.Items()) != 1 || !strings.Contains(rowText(paintFrame(host, testW, testH), shortListTop+1), "/src/second") {
		t.Fatal("path search discarded the useful secondary line")
	}
}

func TestResourcePathScrollAndClippedViewportUseOneHeightIndex(t *testing.T) {
	items := []ui.ListItem{{ID: "new", Label: "New", Command: true}}
	for i := range 40 {
		items = append(items, ui.ListItem{ID: fmt.Sprint(i), Label: fmt.Sprintf("Project %02d", i), Subtitle: fmt.Sprintf("/src/project%02d", i)})
	}
	s, host := newTestScreen(t, items)
	host.Focus(ListID)
	host.Handle(tea.KeyPressMsg{Code: tea.KeyEnd})
	buf := paintFrame(host, testW, testH)
	if !strings.Contains(rowText(buf, testH-2), "Project 39") || !strings.Contains(rowText(buf, testH-1), "/src/project39") {
		t.Fatal("End did not reveal both lines of the last resource")
	}
	s.list.inner.Scroll().ScrollTo(2) // top row is the path of Project 00
	buf = paintFrame(host, testW, testH)
	if !strings.Contains(rowText(buf, shortListTop), "/src/project00") {
		t.Fatal("clipped path row snapped back to its offscreen selection")
	}
	if item, ok := s.ItemAtLocalY(shortListTop); !ok || item.ID != "0" {
		t.Fatal("clipped path hit test disagrees with paint")
	}
	host.Handle(tea.MouseWheelMsg{X: 2, Y: shortListTop, Button: tea.MouseWheelDown})
	buf = paintFrame(host, testW, testH)
	if s.list.inner.Scroll().Offset() != 5 || !strings.Contains(rowText(buf, shortListTop), "Project 02") {
		t.Fatal("wheel scrolling did not use terminal rows")
	}
}

func TestPanelHeaderSelectionSkipsHeadingsAndKeepsFoldTarget(t *testing.T) {
	for _, width := range []int{38, 100} {
		s, h := newTestScreen(t, []ui.ListItem{
			{ID: "group", Header: true, Label: "Agents"},
			{ID: "new", Label: "New", Command: true},
			{ID: "one", Label: "One", Foldable: true, Folded: true, Detail: "now"},
			{ID: "two", Label: "Two", Subtitle: "Path"},
			{ID: "empty", Label: "Empty", Disabled: true},
			{ID: "three", Label: "Three"},
		})
		s.EnableRowActions(true)
		s.SetActivateOnClick(true)
		h.SetViewportWidth(width)
		h.Resize(width, 6)
		paint := func() *surface.CellBuffer { return paintFrame(h, width, 6) }
		click := func(x, y int) ui.EventResult {
			r := h.Handle(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
			if release := h.Handle(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft}); release.Action != nil {
				return release
			}
			return r
		}
		if strings.Contains(rowText(paint(), 1), "selected") {
			t.Fatal("idle header shows a selection")
		}
		click(2, 1)
		if len(s.MarkedItems()) != 0 {
			t.Fatal("idle header has an invisible select-all target")
		}
		h.Focus(ListID)
		h.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
		h.Handle(tea.KeyPressMsg{Code: tea.KeySpace})
		if !strings.Contains(rowText(paint(), 1), "[-] 1 selected") {
			t.Fatal("selection count missing after Space")
		}
		click(2, 1)
		b := paint()
		if !strings.Contains(rowText(b, 1), "[+] 3 selected") || len(s.MarkedItems()) != 3 || !strings.HasPrefix(rowText(b, listTop+2), "  [x]") {
			t.Fatalf("select all missed offscreen rows or counted chrome:\n%s", strings.Join(paintedRows(b), "\n"))
		}
		fold := slices.Index([]rune(rowText(b, listTop+2)), ui.FirstRune(ui.AccordionChevron(s.tokens, false), '▾'))
		if result := click(fold, listTop+2); result.Action == nil || result.Action.ID != ActionToggleFold || len(s.MarkedItems()) != 3 {
			t.Fatalf("fold did not keep selection: %+v", result)
		}
		click(2, listTop+2)
		if !strings.Contains(rowText(paint(), 1), "[-] 2 selected") {
			t.Fatal("checkbox changed the wrong row")
		}
		click(2, 1)
		paint()
		click(2, 1)
		if len(s.MarkedItems()) != 0 || strings.Contains(rowText(paint(), listTop+2), "[ ]") {
			t.Fatal("cleared list kept row checks")
		}
	}
}

func TestSidebarColumnsStayFixedAcrossRowActions(t *testing.T) {
	for _, width := range []int{28, 54} {
		items := []ui.ListItem{
			{ID: "new", Icon: "+", Label: "New", Command: true},
			{ID: "one", Label: "One", Icon: "+", Foldable: true, Folded: true, Detail: "now", Trailing: ui.RowBadges{"+3"}},
			{ID: "two", Label: "Two", Icon: "+", Detail: "now", Subtitle: "/src"},
		}
		s, h := newTestScreen(t, items)
		s.SetBadge("2")
		h.SetViewportWidth(128)
		s.EnableRowActions(true)
		h.Resize(width, 16)
		h.Layout()
		h.Focus(ListID)
		h.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
		edge := width - 4 // divider and the row’s own padding
		for _, marked := range []bool{false, true} {
			if marked {
				h.Handle(tea.KeyPressMsg{Code: tea.KeySpace})
			}
			h.Handle(tea.MouseMotionMsg{X: 7, Y: listTop + 2})
			b := paintFrame(h, width, 16)
			a, z := rowText(b, listTop+1), rowText(b, listTop+2)
			nameX := 4
			if marked {
				nameX += ui.CheckboxWidth(nil) + 1
				if !strings.HasPrefix(a, "  [x]") || !strings.HasPrefix(z, "  [ ]") || !strings.HasPrefix(rowText(b, 1), "  [-] 1 selected") {
					t.Fatalf("missing row checks or selection count: %s", strings.Join(paintedRows(b), "\n"))
				}
			}
			if strings.Contains(a+z, "…") || b.Get(nameX, listTop+1).Char != 'O' || b.Get(nameX, listTop+2).Char != 'T' || strings.Contains(rowText(b, 0), "2") || b.Get(edge, listTop+1).Char != 'w' || b.Get(edge, listTop+2).Char != 'w' {
				t.Fatalf("width %d marked %v: header, names or ages misaligned:\n%s", width, marked, strings.Join(paintedRows(b), "\n"))
			}
			for _, y := range []int{listTop, listTop + 1, listTop + 2, listTop + 3} {
				if !b.Get(1, y).BG.Equal(b.Get(edge+1, y).BG) || !b.Get(0, y).BG.Equal(s.tokens.Color(ui.ColorBg)) {
					t.Fatalf("uneven row fill %d: %s", y, rowText(b, y))
				}
			}
		}
		h.SetViewportWidth(52)
		h.Layout()
		res := h.Handle(tea.MouseClickMsg{X: edge + 1, Y: listTop + 3, Button: tea.MouseLeft})
		if res.Action == nil || res.Action.ID != ActionRowMenu || res.Action.Payload.(ui.ListItem).ID != "two" {
			t.Fatalf("tap on path inset: %+v", res.Action)
		}
	}
}

// A title that is cut anyway leaves its age in the column of the other ages. A
// name that fits only without the age stays whole.
func TestALongTitleKeepsItsAge(t *testing.T) {
	_, h := newTestScreen(t, []ui.ListItem{
		{ID: "one", Label: "Name", LabelSuffix: "Add a retry to the upload client", Prose: true, Icon: "+", Detail: "12m"},
		{ID: "two", Label: "Write a table test for the parser of dates", Prose: true, Icon: "+", Detail: "45m"},
		{ID: "three", Label: strings.Repeat("n", 32), Prose: true, Icon: "+", Detail: "50m"},
	})
	h.Resize(40, testH)
	h.Layout()
	b := paintFrame(h, 40, testH)
	one, two, three := rowText(b, shortListTop), rowText(b, shortListTop+1), rowText(b, shortListTop+2)
	first, _, shown := strings.Cut(one, "12m")
	second, _, _ := strings.Cut(two, "45m")
	if !shown || rendering.VisibleWidth(first) != rendering.VisibleWidth(second) {
		t.Errorf("the ages have no column:\n%s\n%s", one, two)
	}
	if !strings.Contains(three, strings.Repeat("n", 32)) {
		t.Errorf("the age cuts a name: %s", three)
	}
}

// In compact layout the touch menu mark takes the last cell of the cursor
// row. Trailing details keep one gap before it on every row, so they stay in
// one column as the cursor moves.
func TestCompactRowDetailKeepsAGapBeforeTheMenuMark(t *testing.T) {
	items := []ui.ListItem{
		{ID: "one", Label: "One", Icon: "+", Foldable: true, Folded: true, Detail: "Current"},
		{ID: "two", Label: "Two", Icon: "+", Detail: "Online"},
	}
	s, h := newTestScreen(t, items)
	h.SetViewportWidth(52)
	s.EnableRowActions(true)
	h.Resize(40, testH)
	h.Layout()
	h.Focus(ListID)
	for _, down := range []bool{false, true} {
		if down {
			h.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
		}
		b := paintFrame(h, 40, testH)
		one, two := []rune(rowText(b, shortListTop)), []rune(rowText(b, shortListTop+1))
		cursor, other := one, two
		if down {
			cursor, other = two, one
		}
		end := func(row []rune, word string) int {
			text := string(row)
			return len([]rune(text[:strings.Index(text, word)])) + len(word)
		}
		mark := slices.Index(cursor, '…')
		if mark < 2 || cursor[mark-1] != ' ' || cursor[mark-2] == ' ' || slices.Contains(other, '…') {
			t.Fatalf("cursor row %q, other row %q: the menu mark must follow one gap on the cursor row only", string(cursor), string(other))
		}
		if end(one, "Current") != end(two, "Online") {
			t.Fatalf("details moved apart:\n%s\n%s", string(one), string(two))
		}
	}
}

func TestTouchNavigatorGivesBothLinesToTheSameItem(t *testing.T) {
	items := gitItems(4)
	screen, host := newTestScreen(t, items)
	for _, touch := range []bool{true, false, true} {
		host.SetCoarsePointer(touch)
		host.Layout()
		if screen.divider.Bounds().Empty() != touch {
			t.Fatalf("touch=%v divider %+v", touch, screen.divider.Bounds())
		}
		want := items[1].ID
		if touch {
			want = items[0].ID
		}
		// A phone's search bar is taller; the list starts below it.
		if item, ok := screen.ItemAtLocalY(screen.listTopRow(screen.Bounds()) + 1); !ok || item.ID != want {
			t.Fatalf("touch=%v: second line got %q want %q", touch, item.ID, want)
		}
	}
}

func TestIconFontDisclosuresAcrossTreeAndList(t *testing.T) {
	th := theme.DefaultDark()
	th.Tree.Config.UseNerdFont = new(true)
	tokens := ui.NewTokenSet(th)
	for _, open := range []bool{false, true} {
		tree := ui.NewTree("tree", tokens)
		tree.SetRows([]ui.TreeRow{{ID: "dir", Label: "Folder", IsDir: true, Expanded: open}})
		treeHost := ui.NewHost(th, tree)
		treeHost.Resize(testW, testH)
		mark := paintFrame(treeHost, testW, testH).Get(0, 0).Char
		list := New(th)
		list.SetItems([]ui.ListItem{{ID: "group", Header: true, Label: "Past"}, {ID: "root", Label: "Root", Foldable: true, Folded: !open}})
		host := ui.NewHost(th, list)
		host.Resize(testW, testH)
		buf := paintFrame(host, testW, testH)
		var fold, header string
		for y := range testH {
			line := rowText(buf, y)
			if strings.Contains(line, "Root") {
				fold = line
			}
			if strings.Contains(line, "Past") {
				header = line
			}
		}
		treeWant, accordionWant := "\ueab6", "\ueab4"
		if open {
			treeWant, accordionWant = "\ueab4", "\ueab7"
		}
		if string(mark) != treeWant || ui.DisclosureGlyph(tokens, open) != treeWant || !strings.Contains(fold, accordionWant) || header == "" || strings.Contains(header, accordionWant) {
			t.Errorf("open=%v tree=%q row=%q section=%q", open, mark, fold, header)
		}
	}
}

func paintedRows(b *surface.CellBuffer) []string {
	rows := make([]string, b.Height())
	for y := range rows {
		rows[y] = rowText(b, y)
	}
	return rows
}

func TestShortSidebarRefreshDoesNotMoveRows(t *testing.T) {
	s, h := newTestScreen(t, gitItems(5))
	before := paintedRows(paintFrame(h, testW, testH))
	for _, busy := range []bool{true, false} {
		s.SetLoading(busy)
		after := paintedRows(paintFrame(h, testW, testH))
		if !slices.Equal(before[1:], after[1:]) {
			t.Fatalf("loading=%t moved rows: %v / %v", busy, before, after)
		}
	}
}

// A long title under the pointer walks, and the screen asks for the frames that
// it needs. Without the pointer every title stands still.
func TestTitleUnderThePointerWalks(t *testing.T) {
	items := []ui.ListItem{{ID: "one", Label: "A chat with a title that does not fit"}, {ID: "two", Label: "Another chat with a long title"}}
	s, host := newTestScreen(t, items)
	paint := func(frame int) []string {
		host.SetFrame(frame)
		buf := paintFrame(host, testW, testH)
		rows := make([]string, testH)
		for y := range rows {
			rows[y] = rowText(buf, y)
		}
		return rows
	}
	find := func(rows []string, text string) int {
		return slices.IndexFunc(rows, func(row string) bool { return strings.Contains(row, text) })
	}
	still := paint(1000)
	first, second := find(still, "A chat with"), find(still, "Another chat")
	if first < 0 || second < 0 {
		t.Fatalf("no rows:\n%s", strings.Join(still, "\n"))
	}
	if _, walks := s.NextStep(1000); walks || s.Animated() {
		t.Fatal("a title walks without the pointer")
	}
	host.Handle(tea.MouseMotionMsg{X: 8, Y: first})
	paint(2000)
	wait, walks := s.NextStep(2000)
	if !walks || !s.Animated() || wait <= 0 {
		t.Fatalf("the title under the pointer rests: %v %t", wait, walks)
	}
	later := paint(2000 + int(wait/time.Millisecond) + 1000)
	if later[first] == still[first] || later[second] != still[second] {
		t.Fatalf("after a second:\n%s", strings.Join(later, "\n"))
	}
	host.Handle(tea.MouseMotionMsg{X: 8, Y: second})
	if moved := paint(4000); moved[first] != still[first] || moved[second] != still[second] {
		t.Fatalf("the first title did not go back:\n%s", strings.Join(moved, "\n"))
	}
}
