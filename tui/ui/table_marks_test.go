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
	table.SetColumns([]TableColumn{{Label: "Name"}})
	table.SetRows([]TableRow{{ID: "one", Cells: []TableCell{{Text: "First"}}}})
	table.Layout(LayoutContext{Compact: true}, Rect{W: 32, H: 3})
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
	table.SetColumns([]TableColumn{{Label: "Name"}})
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
	if got := key(tea.KeyEnter, 0); got.Action == nil || got.Action.ID == "actions" || table.Marks().Count() != 4 {
		t.Fatal("Enter did not open the row under the cursor")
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

func TestListResourceGroupsExcludeCommandsAndHiddenRows(t *testing.T) {
	l := NewList("resources", NewTokenSet(theme.DefaultDark()))
	l.SetRowActions("menu")
	rows := []ListItem{{Header: true, ID: "header"}, {ID: "one", Label: "First"}, {ID: "open", Command: true}, {ID: "detail", Disabled: true}, {ID: "two", Label: "Second"}, {ID: "three"}}
	l.SetItems(rows)
	l.Layout(LayoutContext{Compact: true}, Rect{W: 26, H: 6})
	click := func(x, y int, mod tea.KeyMod) EventResult {
		return l.Handle(EventContext{LocalX: x, LocalY: y}, Event{Kind: EventMouseClick, MouseClick: tea.MouseClickMsg{Button: tea.MouseLeft, Mod: mod}})
	}
	click(1, 1, 0)
	click(8, 4, tea.ModShift)
	if got := l.ActionRows("two"); len(got) != 2 || got[0].ID != "one" || got[1].ID != "two" {
		t.Fatalf("group: %+v", got)
	}
	if len(l.ActionRows("three")) != 1 {
		t.Fatal("unmarked item inherited group")
	}
	result := click(25, 1, 0)
	if result.Action == nil || result.Action.ID != "menu" || result.Action.Payload.(ListItem).ID != "one" {
		t.Fatal("wrong menu target")
	}
	l.SetItemsStable(rows[4:])
	l.SetItemsStable(rows)
	if l.Marks().Count() != 1 || !l.Marks().Has("two") {
		t.Fatal("filtered targets returned")
	}
}

func TestVirtualGroupResolvesSecondaryLinesAndPrunesHiddenRows(t *testing.T) {
	v := NewVirtualList("resources", NewTokenSet(theme.DefaultDark()))
	v.SetRowActions("menu")
	v.SetItems([]VirtItem{{ID: "new", Command: true}, {ID: "one", Height: 2}, {ID: "two", Height: 2}, {ID: "disabled", Disabled: true}})
	v.Layout(LayoutContext{Compact: true}, Rect{W: 32, H: 8})
	click := func(x, y int, mod tea.KeyMod) EventResult {
		return v.Handle(EventContext{LocalX: x, LocalY: y}, Event{Kind: EventMouseClick, MouseClick: tea.MouseClickMsg{Button: tea.MouseLeft, Mod: mod}})
	}
	if r := click(7, 2, tea.ModCtrl); r.Action != nil || !v.Marks().Has("one") {
		t.Fatal("checking a second line activated a resource")
	}
	v.Handle(EventContext{}, KeyEvent(tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl}))
	if v.Marks().Count() != 2 || len(v.ActionRows("one")) != 2 {
		t.Fatal("select all included a command or disabled resource")
	}
	if r := click(31, 3, 0); r.Action == nil || r.Action.Payload.(VirtItem).ID != "two" {
		t.Fatal("row menu addressed the cursor")
	}
	v.SetItems([]VirtItem{{ID: "one"}})
	if v.Marks().Count() != 1 {
		t.Fatal("filter kept hidden targets")
	}
}

func TestRowActionsFollowViewportNotPaneWidth(t *testing.T) {
	th := theme.DefaultDark()
	tokens := NewTokenSet(th)
	list := NewList("list", tokens)
	list.SetMarkStyle(RowChecksOnSelection)
	list.SetRowActions("menu")
	list.SetItems([]ListItem{{ID: "1", Label: "One"}})
	table := NewTable("table", tokens)
	table.SetMarkStyle(RowChecksOnSelection)
	table.SetRowActions("menu")
	table.SetShowHeader(false)
	table.SetColumns([]TableColumn{{Label: "Name"}})
	table.SetRows([]TableRow{{ID: "1", Cells: []TableCell{{Text: "One"}}}})
	virtual := NewVirtualList("virtual", tokens)
	virtual.SetRowActions("menu")
	virtual.SetItems([]VirtItem{{ID: "1", Label: "One"}})
	for _, c := range []Component{list, table, virtual} {
		h := NewHost(th, c)
		h.Resize(32, 3)
		h.Focus(c.ID())
		for _, outer := range []int{120, 52, 120} {
			h.SetViewportWidth(outer)
			h.Layout()
			h.Focus(c.ID())
			h.Handle(tea.MouseMotionMsg{X: 31, Y: 0})
			b := surface.NewCellBuffer(32, 3)
			h.Paint(b)
			if got := b.Get(31, 0).Char == '…'; got != (outer == 52) {
				t.Fatalf("%s: menu visible=%v with outer width %d", c.ID(), got, outer)
			}
			r := c.Handle(EventContext{LocalX: 31}, MouseClickEvent(tea.MouseClickMsg{Button: tea.MouseLeft}))
			if menu := r.Action != nil && r.Action.ID == "menu"; menu != (outer == 52) {
				t.Fatalf("%s: menu hit=%v with outer width %d", c.ID(), menu, outer)
			}
			if outer == 120 {
				r = c.Handle(EventContext{}, KeyEvent(tea.KeyPressMsg{Code: tea.KeyF10, Mod: tea.ModShift}))
				if r.Action == nil || r.Action.ID != "menu" {
					t.Fatalf("%s lost keyboard actions", c.ID())
				}
			}
		}
	}
}
