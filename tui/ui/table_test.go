package ui

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/theme"
)

func tableRowText(buf *surface.CellBuffer, y, x, w int) string {
	var b strings.Builder
	for i := range w {
		c := buf.Get(x+i, y)
		if c.Char == 0 {
			break
		}
		b.WriteRune(c.Char)
	}
	return b.String()
}

func newTestTable(rows int) *Table {
	ts := NewTokenSet(theme.DefaultDark())
	tb := NewTable("t", ts)
	tb.SetColumns([]TableColumn{
		{ID: "name", Label: "Name", Width: 6},
		{ID: "state", Label: "State"},
	})
	tb.SetRows(makeTestRows(rows))
	return tb
}

func makeTestRows(n int) []TableRow {
	rows := make([]TableRow, n)
	for i := range rows {
		rows[i] = TableRow{
			ID:    string(rune('a' + i%26)),
			Cells: []TableCell{{Text: "row"}, {Text: "ok"}},
		}
	}
	return rows
}

func TestTableColumnGapKeepsTruncatedLabelsOffNextColumn(t *testing.T) {
	tb := NewTable("t", NewTokenSet(theme.DefaultDark()))
	tb.SetColumnGap(2)
	tb.SetColumns([]TableColumn{{ID: "name", Label: "Account"}, {ID: "template", Label: "Template"}})
	tb.SetRows([]TableRow{{ID: "one", Cells: []TableCell{{Text: "a very long account label"}, {Text: "Codex"}}}})
	tb.SetShowHeader(true)
	tb.Layout(LayoutContext{}, Rect{W: 22, H: 3})
	if gap := tb.colX[1] - tb.colX[0] - tb.widths[0]; gap != 2 {
		t.Fatalf("column gap=%d want 2", gap)
	}
	buf := surface.NewCellBuffer(22, 3)
	tb.Paint(buf, 0, 0, PaintContext{})
	for x := tb.colX[0] + tb.widths[0]; x < tb.colX[1]; x++ {
		if char := buf.Get(x, 1).Char; char != ' ' && char != 0 {
			t.Fatalf("account label crossed gutter at x=%d: %q", x, char)
		}
	}
	if got := tableRowText(buf, 1, tb.colX[1], tb.widths[1]); !strings.Contains(got, "Codex") {
		t.Fatalf("template text lost after gap: %q", got)
	}
}

func TestTable_PageHomeEnd(t *testing.T) {
	tb := newTestTable(10)
	tb.Layout(LayoutContext{}, Rect{W: 20, H: 4})
	tb.Handle(EventContext{Focused: true}, KeyEvent(tea.KeyPressMsg{Code: tea.KeyPgDown}))
	if tb.SelectedIndex() != 4 {
		t.Fatalf("pgdown selected=%d want 4", tb.SelectedIndex())
	}
	if off := tb.Scroll().Offset(); off != 1 {
		t.Fatalf("pgdown ensure-visible offset=%d want 1", off)
	}
	tb.Handle(EventContext{Focused: true}, KeyEvent(tea.KeyPressMsg{Code: tea.KeyPgUp}))
	if tb.SelectedIndex() != 0 || tb.Scroll().Offset() != 0 {
		t.Fatalf("pgup selected=%d off=%d want 0/0", tb.SelectedIndex(), tb.Scroll().Offset())
	}
	tb.Handle(EventContext{Focused: true}, KeyEvent(tea.KeyPressMsg{Code: tea.KeyEnd}))
	if tb.SelectedIndex() != 9 {
		t.Fatalf("end selected=%d want 9", tb.SelectedIndex())
	}
	if off := tb.Scroll().Offset(); off != 6 {
		t.Fatalf("end ensure-visible offset=%d want 6 (9-4+1)", off)
	}
	tb.Handle(EventContext{Focused: true}, KeyEvent(tea.KeyPressMsg{Code: tea.KeyHome}))
	if tb.SelectedIndex() != 0 || tb.Scroll().Offset() != 0 {
		t.Fatalf("home selected=%d off=%d want 0/0", tb.SelectedIndex(), tb.Scroll().Offset())
	}
}

func TestTable_EnsureVisible(t *testing.T) {
	tb := newTestTable(20)
	tb.Layout(LayoutContext{}, Rect{W: 20, H: 3})
	if !tb.SelectIndex(17) {
		t.Fatal("select 17")
	}
	if off := tb.Scroll().Offset(); off != 15 {
		t.Fatalf("ensure-visible offset=%d want 15 (17-3+1)", off)
	}
	tb.SelectIndex(15)
	if off := tb.Scroll().Offset(); off != 15 {
		t.Fatalf("visible selection moved offset to %d", off)
	}
	tb.SelectIndex(2)
	if off := tb.Scroll().Offset(); off != 2 {
		t.Fatalf("scroll up to 2 got %d", off)
	}
}

func TestTable_KeyboardActivate(t *testing.T) {
	tb := newTestTable(3)
	tb.Layout(LayoutContext{}, Rect{W: 30, H: 5})
	tb.Handle(EventContext{Focused: true}, KeyEvent(tea.KeyPressMsg{Code: tea.KeyDown}))
	res := tb.Handle(EventContext{Focused: true}, KeyEvent(tea.KeyPressMsg{Code: tea.KeyEnter}))
	row, ok := res.Action.Payload.(TableRow)
	if !ok || row.ID != "b" {
		t.Fatalf("activate payload=%+v", res.Action)
	}
	if res.Action.ID != "table.activate" {
		t.Fatalf("action id=%s", res.Action.ID)
	}
}

func TestTable_MouseAndWheel(t *testing.T) {
	tb := newTestTable(20)
	host := NewHost(theme.DefaultDark(), tb)
	host.Resize(20, 5)
	click := func(y int) EventResult {
		res := host.Handle(tea.MouseClickMsg{X: 2, Y: y, Button: tea.MouseLeft})
		host.Handle(tea.MouseReleaseMsg{X: 2, Y: y, Button: tea.MouseLeft})
		return res
	}
	if res := click(2); res.Action != nil || tb.SelectedIndex() != 2 || host.Focused() != tb.ID() {
		t.Fatalf("first click did not only focus and select row c: %+v", res)
	}
	off := tb.Scroll().Offset()
	host.Handle(tea.MouseWheelMsg{X: 2, Y: 2, Button: tea.MouseWheelDown})
	if tb.Scroll().Offset() <= off {
		t.Fatal("wheel must increase offset")
	}
	if res := click(2); res.Action != nil || tb.SelectedIndex() != tb.Scroll().Offset()+2 {
		t.Fatalf("first click after scrolling did not select the new row: %+v", res)
	}
	selected, _ := tb.Selected()
	host.Focus(RootID)
	if res := click(2); res.Action != nil {
		t.Fatalf("an unfocused selected row opened on the first click: %+v", res)
	}
	if res := click(2); res.Action == nil || res.Action.ID != "table.activate" || res.Action.Payload.(TableRow).ID != selected.ID {
		t.Fatalf("second click did not open the selected row: %+v", res)
	}
}

func TestTable_StateDistinction(t *testing.T) {
	ts := NewTokenSet(theme.DefaultDark())
	tb := newTestTable(3)
	tb.Layout(LayoutContext{}, Rect{W: 20, H: 5})
	tb.SelectIndex(0)

	fbuf := surface.NewCellBuffer(20, 5)
	tb.Paint(fbuf, 0, 0, PaintContext{Focused: true})
	focusBG := fbuf.Get(1, 0).BG

	// Hover must not move selection nor activate.
	hb := surface.NewCellBuffer(20, 5)
	tb.Paint(hb, 0, 0, PaintContext{Focused: false})
	selBG := hb.Get(1, 0).BG

	res := tb.Handle(EventContext{LocalY: 1}, MouseMotionEvent(tea.MouseMotionMsg{}))
	if res.Action != nil {
		t.Fatal("hover must not activate")
	}
	if tb.SelectedIndex() != 0 {
		t.Fatal("hover must not move selection")
	}
	tb.Paint(hb, 0, 0, PaintContext{Focused: false})
	hoverBG := hb.Get(1, 1).BG

	if focusBG.Equal(selBG) || selBG.Equal(hoverBG) || focusBG.Equal(hoverBG) {
		t.Fatalf("states not distinct: focus=%v sel=%v hover=%v", focusBG, selBG, hoverBG)
	}
	if !focusBG.Equal(ts.TreeCursorBg()) {
		t.Fatal("focused row should use the cursor row bg")
	}
	if !selBG.Equal(ts.Color(ColorSelection)) {
		t.Fatal("selected (unfocused) row should use Selection bg")
	}
	if !hoverBG.Equal(ts.Color(ColorHover)) {
		t.Fatal("hovered row should use Hover bg")
	}
}

func TestTable_PaintHeaderAndCells(t *testing.T) {
	ts := NewTokenSet(theme.DefaultDark())
	tb := NewTable("t", ts)
	tb.SetColumns([]TableColumn{
		{ID: "name", Label: "Name", Width: 6},
		{ID: "state", Label: "State", Width: 5},
	})
	tb.SetShowHeader(true)
	tb.SetRows([]TableRow{
		{ID: "r1", Cells: []TableCell{{Text: "alpha"}, {Text: "ok"}}},
		{ID: "r2", Cells: []TableCell{{Text: "beta"}, {Text: "warn"}}},
	})
	tb.Layout(LayoutContext{}, Rect{W: 30, H: 4})
	buf := surface.NewCellBuffer(30, 4)
	tb.Paint(buf, 0, 0, PaintContext{Focused: true})
	if got := tableRowText(buf, 0, 0, 4); got != "Name" {
		t.Fatalf("header col0=%q", got)
	}
	if got := tableRowText(buf, 0, 8, 5); got != "State" {
		t.Fatalf("header col1=%q", got)
	}
	if got := tableRowText(buf, 1, 0, 5); got != "alpha" {
		t.Fatalf("row0 col0=%q", got)
	}
	if got := tableRowText(buf, 1, 8, 2); got != "ok" {
		t.Fatalf("row0 col1=%q", got)
	}
}

// The caption row must never look like a row. With a fill of its own it sat
// directly above the selected first row, and every bundled dark theme used
// the same colour for both, so the header and the selection read as two
// selected rows.
func TestTableHeaderIsNotPaintedLikeASelectedRow(t *testing.T) {
	for _, th := range theme.AllPresets() {
		ts := NewTokenSet(th)
		tb := NewTable("t", ts)
		tb.SetColumns([]TableColumn{{ID: "name", Label: "Name"}})
		tb.SetShowHeader(true)
		tb.SetRows([]TableRow{{ID: "r1", Cells: []TableCell{{Text: "alpha"}}}})
		tb.Layout(LayoutContext{}, Rect{W: 20, H: 3})
		buf := surface.NewCellBuffer(20, 3)
		tb.Paint(buf, 0, 0, PaintContext{})
		_, selected := ts.ListRowColors(StateSelected)
		for x := range 20 {
			header := buf.Get(x, 0).BG
			if header != ts.Color(ColorPopupBg) {
				t.Fatalf("%s: header cell %d has fill %v, want the table fill", th.Name, x, header)
			}
			if header == selected {
				t.Fatalf("%s: header cell %d uses the selection fill", th.Name, x)
			}
		}
		if got := buf.Get(0, 1).BG; got != selected {
			t.Fatalf("%s: selected row fill %v, want %v", th.Name, got, selected)
		}
	}
}

func TestTable_ColumnWidths(t *testing.T) {
	ts := NewTokenSet(theme.DefaultDark())
	tb := NewTable("t", ts)
	tb.SetColumns([]TableColumn{
		{ID: "id", Width: 5},
		{ID: "grow"},
		{ID: "auto"},
	})
	tb.SetShowHeader(true)
	tb.SetRows([]TableRow{
		{Cells: []TableCell{{Text: "x"}, {Text: "y"}, {Text: "wide column"}}},
	})
	tb.Layout(LayoutContext{}, Rect{W: 40, H: 5})
	autoW := 11 // visible width of "wide column"
	want := []int{5, 1, autoW}
	if got := tb.widths; got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("widths=%v want %v", got, want)
	}
	if tb.colX[0] != 0 || tb.colX[1] != 7 || tb.colX[2] != 10 {
		t.Fatalf("colX=%v", tb.colX)
	}
}

func TestTableFitsContentWithoutDisplacingFlexibleText(t *testing.T) {
	tb := NewTable("t", nil)
	tb.SetShowHeader(true)
	tb.SetColumnGap(TableMinGap)
	tb.SetColumns([]TableColumn{
		{ID: "preview", Label: "Prompt"},
		{ID: "project", Label: "Project"},
	})
	for _, sample := range []struct {
		project string
		want    int
	}{
		{"crude", 7},                  // The header fits even when the value is short.
		{strings.Repeat("界", 5), 10},  // Fit terminal cells, not Unicode code points.
		{strings.Repeat("x", 80), 21}, // A long project cannot crowd out the preview.
	} {
		tb.SetRows([]TableRow{{ID: "one", Cells: []TableCell{{Text: "A readable prompt"}, {Text: sample.project}}}})
		tb.Layout(LayoutContext{}, Rect{W: 40, H: 3})
		if got := tb.widths; got[0] != len("A readable prompt") || got[1] != sample.want {
			t.Fatalf("widths %v for project %q", got, sample.project)
		}
	}
}

func TestFitTableWidthsKeepsShortValuesAndUsefulFloors(t *testing.T) {
	for _, sample := range []struct {
		widths, floors []int
		budget         int
		want           []int
	}{
		{[]int{90, 8, 24}, []int{9, 6, 8}, 48, []int{20, 8, 20}},
		{[]int{90, 20}, []int{25, 4}, 30, []int{25, 5}},
		{[]int{90, 20}, []int{25, 4}, 1, []int{1, 0}},
		{[]int{5, 6}, []int{1, 1}, 100, []int{5, 6}},
	} {
		FitTableWidths(sample.widths, sample.floors, sample.budget)
		if !slices.Equal(sample.widths, sample.want) {
			t.Fatalf("budget %d: got %v, want %v", sample.budget, sample.widths, sample.want)
		}
	}
}

// A table that is too narrow drops the second part of its values in every row
// instead of cutting words, and has them back when it is wide.
func TestNarrowTableUsesTheShortTexts(t *testing.T) {
	tokens := NewTokenSet(theme.DefaultDark())
	table := NewTable("t", tokens)
	table.SetColumns([]TableColumn{{ID: "a", Label: "Agent"}, {ID: "m", Label: "Model"}})
	table.SetRows([]TableRow{
		{ID: "1", Cells: []TableCell{{Text: "Researcher"}, {Text: "demo-model · Main Agent", Short: "demo-model"}}},
		{ID: "2", Cells: []TableCell{{Text: "Main Agent"}, {Text: "demo-model"}}},
	})
	paint := func(w int) string {
		buf := surface.NewCellBuffer(w, 4)
		table.Layout(LayoutContext{}, Rect{W: w, H: 4})
		table.Paint(buf, 0, 0, PaintContext{})
		return tableRowText(buf, 0, 0, w) + "\n" + tableRowText(buf, 1, 0, w)
	}
	if got := paint(60); !strings.Contains(got, "demo-model · Main Agent") {
		t.Fatalf("a wide table lost its text:\n%s", got)
	}
	if got := paint(30); strings.Contains(got, "…") || strings.Contains(got, "·") || !strings.Contains(got, "demo-model") {
		t.Fatalf("a narrow table cuts its text:\n%s", got)
	}
}
