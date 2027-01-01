package ui

import (
	"crude/tui/fileicons"
	"slices"
	"strings"
	"testing"

	"crude/tui/surface"
	"crude/tui/theme"
)

func TestIconLabelsKeepAVisibleGap(t *testing.T) {
	for _, c := range []struct {
		mark, want string
		icon       bool
	}{
		{"", "Add", false}, {"+", "+ Add", false}, {BranchIcon.Nerd, BranchIcon.Nerd + " Add", true}, {AgentIcon.Nerd, AgentIcon.Nerd + " Add", true}, {"\uf0c2", "\uf0c2  Add", true},
	} {
		if got := IconText(c.mark, "Add"); got != c.want || IsIcon(c.mark) != c.icon || IsIcon(got) {
			t.Errorf("%q: icon=%v, label=%q; want %v and %q", c.mark, IsIcon(c.mark), got, c.icon, c.want)
		}
	}
}

func TestListDetailsKeepOneColumnAfterResize(t *testing.T) {
	list := NewList("choices", NewTokenSet(theme.DefaultDark()))
	list.SetDetailColumn(true)
	list.SetItems([]ListItem{{Label: "One", Detail: "First detail"}, {Label: strings.Repeat("long ", 15), Detail: "Second"}})
	for _, w := range []int{60, 28, 44} {
		list.Layout(LayoutContext{}, Rect{W: w, H: 2})
		buf := surface.NewCellBuffer(w, 2)
		list.Paint(buf, 0, 0, PaintContext{})
		for i, want := range []rune{'F', 'S'} {
			if got := buf.Get(w/2, i).Char; got != want {
				t.Errorf("detail should start at %d in %q", w/2, stripRow(buf, i, w))
			}
		}
	}
	list.SetItems([]ListItem{{Label: "A", Detail: "First"}, {Label: "B", Detail: "Second"}})
	buf := surface.NewCellBuffer(44, 2)
	list.Paint(buf, 0, 0, PaintContext{})
	if x := strings.Index(stripRow(buf, 0, 44), "First"); x < 1 || x >= 22 || buf.Get(x, 1).Char != 'S' {
		t.Errorf("short labels kept the old width: %q", stripRow(buf, 0, 44))
	}
}

func TestIdleListCursorReturnsOnFocus(t *testing.T) {
	list := NewList("recent", NewTokenSet(theme.DefaultDark()))
	list.SetItems([]ListItem{{ID: "a", Label: "Alpha"}, {ID: "b", Label: "Beta"}})
	list.SelectIndex(1)
	list.SetIdleCursor(StateDefault)
	list.Layout(LayoutContext{}, Rect{W: 26, H: 2})
	for _, focus := range []bool{false, true, false} {
		buf := surface.NewCellBuffer(26, 2)
		list.Paint(buf, 0, 0, PaintContext{Focused: focus})
		if same := buf.Get(4, 0).BG.Equal(buf.Get(4, 1).BG); same == focus {
			t.Errorf("focused=%v: cursor fill visible=%v", focus, !same)
		}
	}
}

func TestTableIconKeepsTextInOneColumn(t *testing.T) {
	table := NewTable("accounts", NewTokenSet(theme.DefaultDark()))
	table.SetColumns([]TableColumn{{ID: "name"}})
	table.SetRows([]TableRow{{ID: "a", Cells: []TableCell{{Icon: AgentIcon.Nerd, Text: "Alpha"}}}, {ID: "b", Cells: []TableCell{{Text: "Beta"}}}})
	table.Layout(LayoutContext{}, Rect{W: 22, H: 2})
	buf := surface.NewCellBuffer(22, 2)
	table.Paint(buf, 0, 0, PaintContext{})
	first, second := stripRow(buf, 0, 22), stripRow(buf, 1, 22)
	if !strings.HasPrefix(first, AgentIcon.Nerd+"  Alpha") || !strings.HasPrefix(second, "   Beta") {
		t.Errorf("icon and text columns: %q / %q", first, second)
	}
}

func TestTableFillUsesOnlyItsSideMargins(t *testing.T) {
	for _, nerd := range []bool{true, false} {
		th := theme.DefaultDark()
		th.Shapes = theme.RasterCurves
		th.Tree.Config.UseNerdFont = &nerd
		th.Tree.Config.UseCrudeFont = &nerd
		table := NewTable("rows", NewTokenSet(th))
		table.SetColumns([]TableColumn{{ID: "name"}})
		table.SetRows(makeTestRows(2))
		table.SelectIndex(0)
		table.Layout(LayoutContext{}, Rect{X: 2, W: 20, H: 2})
		buf := surface.NewCellBuffer(24, 2)
		table.Paint(buf, 0, 0, PaintContext{Focused: true})
		fill := buf.Get(6, 0).BG
		for x, cap := range map[int]rune{1: fileicons.RowCorner(false, true, true), 22: fileicons.RowCorner(true, true, true)} {
			edge := buf.Get(x, 0)
			if nerd && (edge.Char != cap || !edge.BG.Equal(fill)) || !nerd && (edge.Char != ' ' || !edge.BG.Equal(fill)) {
				t.Errorf("nerd=%t: bad margin at %d in %q", nerd, x, stripRow(buf, 0, 24))
			}
		}
		if buf.Get(0, 0).BG.Equal(fill) || buf.Get(23, 0).BG.Equal(fill) || buf.Get(6, 1).BG.Equal(fill) {
			t.Errorf("nerd=%t: selection extends outside row", nerd)
		}
	}
}

func TestShortTabNamesKeepTheirRoom(t *testing.T) {
	// A short name keeps all eight cells. The longer names share what remains.
	for room, want := range map[int][]int{84: {8, 32, 44}, 60: {8, 26, 26}, 46: {8, 20, 20}} {
		if got := shareTabWidths([]int{8, 32, 44}, room); !slices.Equal(got, want) {
			t.Errorf("%d columns: tab widths %v, want %v", room, got, want)
		}
	}
}

func TestFilledRowPreservesWideGlyphAtEitherEdge(t *testing.T) {
	th := theme.DefaultDark()
	th.Tree.Config.UseNerdFont = new(true)
	th.Tree.Config.UseCrudeFont = new(true)
	tokens := NewTokenSet(th)
	fill, behind := tokens.TreeCursorBg(), tokens.Color(ColorBg)
	for _, x := range []int{0, 1, 7, 8} {
		buf := surface.NewCellBuffer(10, 1)
		buf.WriteString(0, 0, "          ", tokens.Color(ColorFg), fill, 0)
		buf.WriteString(x, 0, "界", tokens.Color(ColorFg), fill, 0)
		lead, tail := buf.Get(x, 0), buf.Get(x+1, 0)
		if lead.Width != 2 || tail.Width != 0 {
			t.Fatal("fixture did not paint a wide glyph")
		}
		RoundRows(buf, Rect{X: 1, W: 8, H: 1}, behind, tokens)
		if buf.Get(x, 0) != lead || buf.Get(x+1, 0) != tail {
			t.Errorf("fill split the glyph at column %d", x)
		}
	}
}
