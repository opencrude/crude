package ui

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/surface"
	"crude/tui/theme"
)

// A finger that opened a menu with a long press rests on one of its rows. The
// row must not look chosen; only a key shows a cursor.
func TestTouchListShowsNoCursorBeforeAKey(t *testing.T) {
	tokens := NewTokenSet(theme.DefaultDark())
	list := NewList("menu", tokens)
	list.SetRowStride(PhoneTargetRows)
	list.centredRows = true
	list.SetRowPainter(func(buf *surface.CellBuffer, x, y, _ int, item ListItem, st ControlState, _ PaintContext, tokens *TokenSet) {
		_, bg := tokens.ListRowColors(st)
		if st == StateDefault {
			bg = tokens.Color(ColorPopupBg)
		}
		buf.WriteString(x, y, item.Label, tokens.Color(ColorFg), bg, 0)
	})
	list.SetItems([]ListItem{{ID: "a", Label: "One"}, {ID: "b", Label: "Two"}})
	list.SelectIndex(1)
	list.Layout(LayoutContext{Touch: true, Compact: true}, Rect{W: 20, H: 2 * PhoneTargetRows})
	fill := func() cell.Color {
		buf := surface.NewCellBuffer(20, 2*PhoneTargetRows)
		list.Paint(buf, 0, 0, PaintContext{Focused: true})
		return buf.Get(10, PhoneTargetRows).BG
	}
	page := tokens.Color(ColorPopupBg)
	if got := fill(); !got.Equal(page) {
		t.Fatalf("the row below the finger has the fill %v", got)
	}
	list.Handle(EventContext{}, Event{Kind: EventKey, Key: tea.KeyPressMsg{Code: tea.KeyUp}})
	list.Handle(EventContext{}, Event{Kind: EventKey, Key: tea.KeyPressMsg{Code: tea.KeyDown}})
	if fill().Equal(page) {
		t.Fatal("the arrows show no cursor")
	}
}

// A row that is three lines high is one block: only its text line has cells
// that are not blank, and no line of it gets round ends of its own.
func TestTallRowsHaveNoRoundLines(t *testing.T) {
	th := theme.DefaultDark()
	th.Tree.Config.UseNerdFont = new(true)
	tokens := NewTokenSet(th)
	page, fill := tokens.Color(ColorPopupBg), tokens.Color(ColorSelection)
	buf := surface.NewCellBuffer(20, 5)
	FillRect(buf, 0, 0, Rect{W: 20, H: 5}, cell.BlankCell(page))
	FillRect(buf, 0, 0, Rect{Y: 1, W: 20, H: 3}, cell.BlankCell(fill))
	buf.WriteString(0, 2, "Label", tokens.Color(ColorFg), fill, 0)
	roundRows(buf, Rect{W: 20, H: 5}, nil, page, tokens)
	for y := 1; y <= 3; y += 2 {
		if got := buf.Get(0, y).Char; got != ' ' {
			t.Fatalf("line %d of a tall row starts with %q", y, got)
		}
	}
}
