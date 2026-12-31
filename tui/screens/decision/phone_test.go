package decision

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

// phoneDecision lays spec out as the deck of a phone does, in at most rows
// rows.
func phoneDecision(t *testing.T, spec Spec, rows int) (*Screen, *ui.Host, []string) {
	t.Helper()
	const width = 45
	th := theme.DefaultDark()
	screen := New(th)
	screen.Show(spec)
	deck := ui.NewPanelDeck("deck", ui.NewTokenSet(th))
	deck.Open(ui.PanelEntry{ID: "decision", Title: "Stop agent", Content: screen, Policy: ui.PanelBlocking})
	deck.SetPhone(true)
	height := deck.PreferredHeight(width, rows)
	if height > rows {
		t.Fatalf("the card wants %d of %d rows", height, rows)
	}
	host := ui.NewHost(th, deck)
	host.SetCoarsePointer(true)
	host.Resize(width, height)
	host.Layout()
	buffer := surface.NewCellBuffer(width, height)
	host.Paint(buffer)
	lines := make([]string, height)
	for y := range lines {
		var line strings.Builder
		for x := range width {
			if text := buffer.Get(x, y).Content; text != "" {
				line.WriteString(text)
			} else {
				line.WriteByte(' ')
			}
		}
		lines[y] = line.String()
	}
	return screen, host, lines
}

func lineWith(lines []string, text string) int {
	for y, line := range lines {
		if strings.Contains(line, text) {
			return y
		}
	}
	return -1
}

// A finger gets every answer as a touch button, without shortcuts, and a tap
// on any row of a button answers.
func TestPhoneDecisionIsACard(t *testing.T) {
	spec := Spec{Purpose: "stop-agent", Title: "Stop Bo?", Hint: "This ends the run. You can still read the conversation and send a new message.",
		Confirm: Answer{Label: "Stop", Shortcut: "y"}, Cancel: Answer{Label: "Keep running", Shortcut: "n"},
		Remember: true, ConfirmDanger: true, ReadingLayout: true}
	for _, rows := range []int{40, 16, 12} {
		_, host, lines := phoneDecision(t, spec, rows)
		text := strings.Join(lines, "\n")
		title, hint := lineWith(lines, "Stop Bo?"), lineWith(lines, "This ends the run.")
		if title < 0 || hint <= title || strings.Contains(text, "(y)") || strings.Contains(text, "(n)") {
			t.Fatalf("at %d rows the card is\n%s", rows, text)
		}
		for _, answer := range []string{"Do not ask again", "Stop", "Keep running"} {
			if lineWith(lines[hint+1:], answer) < 0 {
				t.Fatalf("at %d rows there is no %q:\n%s", rows, answer, text)
			}
		}
		keep := lineWith(lines, "Keep running")
		if rows == 40 && (lineWith(lines, "Do not ask") > keep-ui.PhoneTargetRows || strings.Contains(lines[keep], "Stop and")) {
			t.Fatalf("the answers are not touch buttons:\n%s", text)
		}
		result := host.Handle(tea.MouseClickMsg{X: strings.Index(lines[keep], "Keep"), Y: keep, Button: tea.MouseLeft})
		if result.Cmd == nil {
			t.Fatalf("at %d rows a tap on Keep running did nothing", rows)
		}
		if msg, ok := result.Cmd().(ResultMsg); !ok || msg.Confirmed {
			t.Fatalf("Keep running answered %+v", msg)
		}
	}
}
