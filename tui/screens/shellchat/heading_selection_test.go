package shellchat

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/chatprojection"
	"crude/tui/rendering"
	"crude/tui/screens/markdownlive"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/conversation"
	"crude/types/setting"
)

// largeHeadings is a terminal that draws text at twice the size.
type largeHeadings struct{ pictures *markdownlive.ReadPictures }

func (largeHeadings) Picture(rendering.MarkdownImage, int) (*ui.Picture, bool) { return nil, false }

func (l largeHeadings) MarkdownPictures() *markdownlive.ReadPictures { return l.pictures }

// A large heading takes two rows of the screen and is one line of text. A drag
// over either row selects the characters under the pointer, marks both rows
// and copies the text once. The second row was a line of its own: it stayed
// unmarked, and a drag that started there selected something else.
func TestLargeHeadingIsOneLineToSelect(t *testing.T) {
	th := theme.DefaultDark()
	r := chatprojection.NewRenderer(th)
	r.SetPictures(largeHeadings{markdownlive.NewReadPictures(nil, setting.MarkdownHeadingsTerminal, true, func() {})})
	r.SyncMessages([]conversation.ChatMessage{{InternalID: "big", Role: conversation.RoleAssistant, Content: "## Large title\n\nSome text."}}, 1, 1)
	s := New(th)
	host := ui.NewHost(th, s)
	buffer := paintMarkdownHost(r, s, host, th, 66)
	at := func(char rune) (int, int) {
		for y := range buffer.Height() {
			for x := range buffer.Width() {
				if c := buffer.Get(x, y); c.Char == char && c.TextSize != 0 {
					return x, y
				}
			}
		}
		t.Fatalf("no large %q on the screen", char)
		return 0, 0
	}
	left, top := at('L')
	end, _ := at('t') // "Large " takes twelve columns
	if end != left+12 || buffer.Get(left, top+1).TextSize == 0 {
		t.Fatalf("the heading is not large: L at %d, t at %d", left, end)
	}
	selected := ui.NewTokenSet(th).Color(ui.ColorTextSelection)
	for _, rows := range [][2]int{{0, 0}, {1, 1}, {0, 1}, {1, 0}} {
		for _, columns := range [][2]int{{left, left + 10}, {left + 1, left + 11}} {
			host.Handle(tea.MouseClickMsg{X: columns[0], Y: top + rows[0], Button: tea.MouseLeft})
			host.Handle(tea.MouseMotionMsg{X: columns[1], Y: top + rows[1], Button: tea.MouseLeft})
			host.Handle(tea.MouseReleaseMsg{X: columns[1], Y: top + rows[1], Button: tea.MouseLeft})
			if got := s.SelectedText(); got != "Large" {
				t.Errorf("rows %v, columns %v: selected %q, want %q", rows, columns, got, "Large")
			}
			buffer = surface.NewCellBuffer(66, 24)
			host.Paint(buffer)
			for row := range 2 {
				for x := left; x < left+20; x++ {
					if marked := buffer.Get(x, top+row).BG.Equal(selected); marked != (x < left+10) {
						t.Fatalf("rows %v, columns %v: column %d of row %d marked is %v", rows, columns, x-left, row, marked)
					}
				}
			}
		}
	}
	// A drag into the next paragraph takes the heading once.
	host.Handle(tea.MouseClickMsg{X: left, Y: top + 1, Button: tea.MouseLeft})
	host.Handle(tea.MouseMotionMsg{X: left + 4, Y: top + 4, Button: tea.MouseLeft})
	host.Handle(tea.MouseReleaseMsg{X: left + 4, Y: top + 4, Button: tea.MouseLeft})
	if got, want := s.SelectedText(), "Large title\n\nSome"; got != want {
		t.Errorf("selected %q, want %q", got, want)
	}
}
