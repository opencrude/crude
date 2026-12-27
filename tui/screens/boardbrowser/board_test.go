package boardbrowser

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/agent/collaboration"
	"crude/tui/cell"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/workspace"
)

func TestDockLayoutAndInteraction(t *testing.T) {
	screen := New(theme.DefaultDark())
	screen.SetDockHeaderInset(9)
	host := ui.NewHost(theme.DefaultDark(), screen)
	host.Resize(100, 18)
	host.Layout()
	if got := screen.filter.Bounds(); got.W != 100 || len(screen.actionSpecs) != 0 {
		t.Fatalf("a Board with nothing to do has buttons beside its search field: %#v", got)
	}
	screen.Apply(screen.sequence, workspace.BoardSnapshot{Page: collaboration.Page{Snapshot: 2, HasMore: true}}, nil)
	for _, width := range []int{1, 8, 24, 100} {
		for _, height := range []int{1, 3, 9, 18} {
			t.Run(fmt.Sprintf("%dx%d", width, height), func(t *testing.T) {
				host.Resize(width, height)
				host.Layout()
				if got := screen.tabs.Bounds(); got.W != max(0, width-9) {
					t.Fatalf("tabs = %#v", got)
				}
				for _, child := range screen.Children() {
					b := child.Bounds()
					if b.X < 0 || b.Y < 0 || b.W < 0 || b.H < 0 || b.X+b.W > width || b.Y+b.H > height {
						t.Fatalf("%s outside slot: %#v", child.ID(), b)
					}
				}
				buffer := surface.NewCellBuffer(width+4, height+4)
				buffer.Fill(cell.NewCell('~', cell.NoColor, cell.NoColor, 0))
				screen.Layout(ui.LayoutContext{}, ui.Rect{X: 2, Y: 2, W: width, H: height})
				screen.Paint(buffer, 0, 0, ui.PaintContext{})
				for _, child := range screen.Children() {
					child.Paint(buffer, 2, 2, ui.PaintContext{})
				}
				for y := 0; y < height+4; y++ {
					for x := 0; x < width+4; x++ {
						if x >= 2 && x < width+2 && y >= 2 && y < height+2 {
							continue
						}
						if buffer.Get(x, y).Char != '~' {
							t.Fatalf("paint escaped at %d,%d", x, y)
						}
					}
				}
			})
		}
	}
	host.Resize(100, 18)
	host.MarkLayout()
	host.Layout()
	if filter, actions := screen.filter.Bounds(), screen.bar.Bounds(); filter.Y != ui.StripHeight || filter.Y != actions.Y || filter.X+filter.W+2 > actions.X || screen.table.Bounds().W < 90 {
		t.Fatalf("filter=%#v actions=%#v body=%#v", filter, actions, screen.table.Bounds())
	}
	buffer := surface.NewCellBuffer(100, 18)
	host.Paint(buffer)
	if !buffer.Get(99, 1).BG.Equal(ui.NewTokenSet(theme.DefaultDark()).Color(ui.ColorBg)) {
		t.Fatal("board baseline uses popup fill instead of the dock surface")
	}
	result := host.Handle(tea.MouseClickMsg{X: screen.bar.Bounds().X + 3, Y: screen.bar.Bounds().Y, Button: tea.MouseLeft})
	if !result.Handled || result.Action == nil || result.Action.ID != "board.next" {
		t.Fatalf("board action click did not request the next page: %#v", result)
	}
	host.Focus(screen.filter.ID())
	host.Handle(tea.KeyPressMsg{Code: 'q', Text: "q"})
	if screen.filter.Value() != "q" {
		t.Fatal("aligned board filter did not retain text editing")
	}
	host.Focus(screen.tabs.ID())
	host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	if host.Focused() != screen.filter.ID() {
		t.Fatal("board tab Enter did not move focus to search")
	}
	host.Resize(24, 18)
	host.Layout()
	if !screen.moreActions || screen.overflowActions.Bounds().Y != screen.filter.Bounds().Y || screen.filter.Bounds().W <= 0 {
		t.Fatalf("narrow More/filter = %#v / %#v", screen.overflowActions.Bounds(), screen.filter.Bounds())
	}
	button := screen.overflowActions.Bounds()
	host.Handle(tea.MouseClickMsg{X: button.X + 3, Y: button.Y, Button: tea.MouseLeft})
	if !screen.actionsMenu || host.Focused() != screen.narrowActions.ID() {
		t.Fatal("narrow More did not focus the accessible action list")
	}
	if len(screen.narrowActions.Items()) != len(screen.actionSpecs)+1 {
		t.Fatal("More menu did not retain all actions and Back")
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyEsc})
	if screen.actionsMenu || host.Focused() != screen.filter.ID() || screen.filter.Value() != "q" {
		t.Fatal("closing More did not restore board search and query")
	}
	screen.HandleAction(ui.EventContext{}, ui.Action{ID: "tabs.activate", Payload: "agents"})
	if screen.page != "agents" {
		t.Fatal("workspace agent tab did not activate")
	}
}

func TestBoardBrowsingUsesDockSurfaceWithoutCheckboxColumn(t *testing.T) {
	th := theme.DefaultDark()
	s := New(th)
	h := ui.NewHost(th, s)
	s.table.SetColumns([]ui.TableColumn{{Label: "From"}})
	s.table.SetRows([]ui.TableRow{{ID: "first", Cells: []ui.TableCell{{Text: "One"}}}, {ID: "second", Cells: []ui.TableCell{{Text: "Two"}}}})
	for _, width := range []int{40, 110} {
		h.Resize(width, 12)
		h.Layout()
		buf := surface.NewCellBuffer(width, 12)
		h.Paint(buf)
		r := s.table.Bounds()
		for _, y := range []int{r.Y, r.Y + 2} {
			if ch := buf.Get(r.X, y).Char; ch != 'F' && ch != 'T' {
				t.Fatalf("unexpected leading control at %d: %q", y, ch)
			}
			for x := r.X; x < r.X+r.W; x++ {
				c := buf.Get(x, y)
				if !c.BG.Equal(s.tokens.Color(ui.ColorBg)) || c.Char == '…' {
					t.Fatalf("idle board row at %d,%d: %+v", x, y, c)
				}
			}
		}
	}
}

func TestBoardTrackStartsBelowHeaderAndOnlyOnOverflow(t *testing.T) {
	s := New(theme.DefaultDark())
	h := ui.NewHost(theme.DefaultDark(), s)
	h.Resize(100, 12)
	h.Layout()
	table := s.table.Bounds()
	rows := make([]ui.TableRow, table.H)
	for i := range rows {
		rows[i].ID = fmt.Sprint(i)
	}
	for _, n := range []int{len(rows) - 1, len(rows), len(rows) - 1} {
		s.table.SetRows(rows[:n])
		h.MarkLayout()
		h.Layout()
		list, bar := s.table.Bounds(), s.scroll.Bounds()
		if n == table.H {
			if bar != (ui.Rect{X: 99, Y: table.Y + 1, W: 1, H: table.H - 1}) || list.W != 99 || h.HitTest(98, bar.Y) != s.table.ID() {
				t.Fatalf("one extra record: table %v track %v", list, bar)
			}
		} else if !bar.Empty() || list.W != 100 {
			t.Fatalf("exact fit: table %v track %v", list, bar)
		}
	}
}

func TestBoardSelectionReplacesActionsOnlyWhileMarked(t *testing.T) {
	s := New(theme.DefaultDark())
	h := ui.NewHost(theme.DefaultDark(), s)
	var copied string
	h.SetClipboardCopy(func(text string) tea.Cmd { copied = text; return nil })
	s.table.SetColumns([]ui.TableColumn{{Label: "From"}})
	s.table.SetRows([]ui.TableRow{{ID: "one", Cells: []ui.TableCell{{Text: "One"}}}, {ID: "two", Cells: []ui.TableCell{{Text: "Two"}}}})
	for _, w := range []int{120, 40} {
		h.Resize(w, 10)
		h.Layout()
		h.Focus(s.table.ID())
		h.Handle(tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
		h.Layout()
		buf := surface.NewCellBuffer(w, 10)
		h.Paint(buf)
		line := func(y int) string {
			var b strings.Builder
			for x := range w {
				b.WriteRune(buf.Get(x, y).Char)
			}
			return b.String()
		}
		header, y := line(s.filter.Bounds().Y), s.table.Bounds().Y
		if !strings.Contains(header, "[ Copy 2 ]") || !strings.Contains(header, "[ Clear ]") || !strings.HasPrefix(line(y+1), "[x] One") {
			t.Fatalf("selected board at %d: %q, %q", w, header, line(y+1))
		}
		copied = ""
		x := strings.Index(header, "[ Copy 2 ]") + 2
		h.Handle(tea.MouseClickMsg{X: x, Y: s.filter.Bounds().Y, Button: tea.MouseLeft})
		h.Handle(tea.MouseReleaseMsg{X: x, Y: s.filter.Bounds().Y, Button: tea.MouseLeft})
		if copied != "One\nTwo" {
			t.Fatalf("copied %q instead of the two checked messages", copied)
		}
		h.Handle(tea.MouseClickMsg{X: 1, Y: y, Button: tea.MouseLeft})
		h.Handle(tea.MouseReleaseMsg{X: 1, Y: y, Button: tea.MouseLeft})
		h.Layout()
		h.Paint(buf)
		if !strings.HasPrefix(line(y+1), "One") || strings.Contains(line(s.filter.Bounds().Y), "Clear") {
			t.Fatal("header did not restore browsing")
		}
	}
}

func TestBoardCompactStatusFitsWithoutZeroCounters(t *testing.T) {
	s := New(theme.DefaultDark())
	h := ui.NewHost(theme.DefaultDark(), s)
	h.Resize(40, 10)
	h.Layout()
	s.snapshot.Page.Events = []collaboration.Event{{ID: "one", ThreadID: "test"}}
	s.snapshot.Unread = 1
	buf := surface.NewCellBuffer(40, 10)
	h.Paint(buf)
	var line strings.Builder
	for x := range 40 {
		line.WriteRune(buf.Get(x, s.statusY).Char)
	}
	if got := line.String(); !strings.HasPrefix(got, "1 unread") || strings.Contains(got, "0 workspace") || strings.Contains(got, "…") {
		t.Fatalf("compact Board footer: %q", got)
	}
}
