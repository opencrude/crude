package ui

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/theme"
)

func TestFocusedTableMarksStayVisible(t *testing.T) {
	tokens := NewTokenSet(theme.DefaultDark())
	table := NewTable("rows", tokens)
	table.SetRowActions("actions")
	table.SetShowHeader(true)
	table.SetColumns([]TableColumn{{Label: "Name", Track: FractionGridTrack(1)}})
	table.SetRows([]TableRow{{ID: "one", Cells: []TableCell{{Text: "First"}}}})
	table.Layout(LayoutContext{}, Rect{W: 32, H: 3})
	buf := surface.NewCellBuffer(32, 3)
	for _, center := range []rune{' ', 'x'} {
		table.Paint(buf, 0, 0, PaintContext{Focused: true})
		for x, ch := range map[int]rune{0: '[', 1: center, 2: ']', 30: '…'} {
			c := buf.Get(x, 1)
			if c.Char != ch || c.FG != buf.Get(4, 1).FG || c.FG == c.BG {
				t.Fatalf("focused row lost %q at %d: %+v", ch, x, c)
			}
		}
		table.Marks().Toggle("one")
	}
}

func TestTableGroupsByIdentity(t *testing.T) {
	table := NewTable("rows", nil)
	table.SetRowActions("actions")
	table.SetShowHeader(true)
	table.SetColumns([]TableColumn{{Label: "Name", Track: AutoGridTrack()}})
	rows := []TableRow{{ID: "one"}, {ID: "two"}, {ID: "three"}, {ID: "four"}}
	table.SetRows(rows)
	table.Layout(LayoutContext{}, Rect{W: 32, H: 5})
	key := func(code rune, mod tea.KeyMod) EventResult {
		return table.Handle(EventContext{}, KeyEvent(tea.KeyPressMsg{Code: code, Mod: mod}))
	}
	key(tea.KeyDown, tea.ModShift)
	key(tea.KeyDown, tea.ModShift)
	key(tea.KeyUp, tea.ModShift)
	if got := table.ActionRows("two"); len(got) != 2 || got[0].ID != "one" {
		t.Fatalf("range: %+v", got)
	}
	if got := table.ActionRows("four"); len(got) != 1 || got[0].ID != "four" {
		t.Fatal("unmarked item inherited group")
	}
	table.SetRows([]TableRow{rows[2], rows[1], rows[0]})
	if got := table.ActionRows("two"); len(got) != 2 || got[0].ID != "two" {
		t.Fatalf("reorder: %+v", got)
	}
	table.SetRows([]TableRow{rows[2], rows[1]})
	table.SetRows(rows)
	if table.Marks().Count() != 1 || !table.Marks().Has("two") {
		t.Fatal("filter retained a hidden target")
	}
	key('a', tea.ModCtrl)
	if table.Marks().Count() != 4 {
		t.Fatal("select all failed")
	}
	if got := key(tea.KeyEnter, 0); got.Action == nil || got.Action.ID != "actions" {
		t.Fatal("Enter activated one item instead of the group")
	}
	key(tea.KeyEsc, 0)
	if table.Marks().Count() != 0 {
		t.Fatal("Escape kept selection")
	}
	key(tea.KeySpace, 0)
	if table.Marks().Count() != 1 {
		t.Fatal("Space did not select")
	}
}
