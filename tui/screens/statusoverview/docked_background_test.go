package statusoverview

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

func TestDockedRowsNeverReintroduceTextBackgrounds(t *testing.T) {
	for _, th := range theme.AllPresets() {
		t.Run(th.Name, func(t *testing.T) {
			screen := NewDocked(th, testProjection())
			host := ui.NewHost(th, screen)
			host.Resize(80, 24)
			host.Layout()
			screen.Select("agent:one")
			for _, focused := range []bool{false, true} {
				if focused {
					host.Focus(ListID)
				} else {
					host.Focus(SearchID)
				}
				host.MarkLayout()
				host.Layout()
				host.Handle(tea.MouseMotionMsg{X: 8, Y: screen.list.Bounds().Y + 1})
				buf := surface.NewCellBuffer(80, 24)
				host.Paint(buf)
				ground := ui.NewTokenSet(th).Color(ui.ColorBg)
				for y := screen.list.Bounds().Y; y < 24; y++ {
					for x := range 80 {
						if !buf.Get(x, y).BG.Equal(ground) {
							t.Fatalf("focused=%v cell %d,%d has a text/selection slab: %+v", focused, x, y, buf.Get(x, y))
						}
					}
				}
			}
		})
	}
}

func TestDockedSearchAndRowsMeetPanelEdges(t *testing.T) {
	s := NewDocked(theme.DefaultDark(), testProjection())
	h := ui.NewHost(theme.DefaultDark(), s)
	for _, size := range []ui.Size{{W: 100, H: 10}, {W: 42, H: 4}, {W: 80, H: 8}} {
		h.Resize(size.W, size.H)
		h.Layout()
		buf := surface.NewCellBuffer(size.W, size.H)
		h.Paint(buf)
		search, list, bar := s.search.Bounds(), s.list.Bounds(), s.listScroll.Bounds()
		// Rows start at the search column; the accordion mark ends them.
		if got := buf.Get(0, list.Y+1).Char; got != 'O' {
			t.Fatalf("the row did not start at the search column: %q", got)
		}
		last := ' '
		for x := list.X; x < list.X+list.W; x++ {
			if r := buf.Get(x, list.Y+1).Char; r != ' ' && r != 0 {
				last = r
			}
		}
		if last != ui.FirstRune(ui.AccordionChevron(s.tokens, false), '▾') {
			t.Fatalf("the row does not end with the closed accordion mark: %q", last)
		}
		if search.X != 0 || search.W != size.W || list.X != 0 || list.W+bar.W != size.W || buf.Get(0, 1).Char != '─' || buf.Get(size.W-1, 1).Char != '─' {
			t.Fatalf("grid %v search %v list %v track %v", size, search, list, bar)
		}
		if size.H == 4 && (bar.W != 1 || bar.X != size.W-1 || h.HitTest(size.W-2, 2) != ListID) {
			t.Fatalf("track owns more than the final column: %v", bar)
		}
	}
}

func TestNoticeHeadlineInkTracksReadStateNotSelection(t *testing.T) {
	th := theme.DefaultDark()
	items := []Item{
		{ID: "first", NotificationID: "one", Label: "Read", Summary: "2m"},
		{ID: "second", NotificationID: "two", Label: "Unread", Summary: "1m", NotificationUnread: true},
	}
	screen := NewDocked(th, items)
	host := ui.NewHost(th, screen)
	for _, touch := range []bool{false, true} {
		host.SetCoarsePointer(touch)
		host.Resize(45, 20)
		host.Layout()
		host.Focus(ListID)
		for i := range items {
			screen.Select(items[i].ID)
			host.Layout()
			if !touch {
				host.Handle(tea.MouseMotionMsg{X: 1, Y: screen.list.Bounds().Y + 1 - i})
			}
			buf := surface.NewCellBuffer(45, 20)
			host.Paint(buf)
			for _, item := range items {
				found := false
				for y := range 20 {
					x := strings.Index(PlainRow(buf, y, 45), item.Label)
					if x < 0 {
						continue
					}
					found = true
					c := buf.Get(x, y)
					if !c.FG.Equal(screen.tokens.Color(ui.ColorFg)) || (c.Attr&cell.AttrBold != 0) != item.NotificationUnread {
						t.Errorf("touch=%t selected %s, headline %s: normal ink=%t bold=%t", touch, items[i].ID, item.Label, c.FG.Equal(screen.tokens.Color(ui.ColorFg)), c.Attr&cell.AttrBold != 0)
					}
				}
				if !found {
					t.Errorf("touch=%t missing %s", touch, item.Label)
				}
			}
		}
	}
}
