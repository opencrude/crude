package confirmation

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/conversation"
)

// phoneCardOn lays the request out as the phone's deck does, in at most
// rows rows, and returns its painted text.
func phoneCardOn(t *testing.T, details Details, width, rows int) (*Screen, *ui.Host, []string) {
	t.Helper()
	th := theme.DefaultDark()
	screen := New(th)
	screen.Reset(details)
	deck := ui.NewPanelDeck("deck", ui.NewTokenSet(th))
	deck.Open(ui.PanelEntry{ID: "confirmation", Title: "Confirmation", Content: screen, Policy: ui.PanelBlocking})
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
	return screen, host, paintedRows(buffer, width, height)
}

// paintedRows is the text of the cells, blank cells as spaces.
func paintedRows(buffer *surface.CellBuffer, width, height int) []string {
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
	return lines
}

func rowWith(lines []string, text string) int {
	for y, line := range lines {
		if strings.Contains(line, text) {
			return y
		}
	}
	return -1
}

// A finger gets the command first and touch buttons, without the keyboard
// guidance and tool names of the desktop form. A tap anywhere in a button's
// three rows answers.
func TestPhoneRequestIsACard(t *testing.T) {
	details := Details{Question: "Allow this command?", Operation: "Run command", Tool: "execute_command",
		Target: "touch hello.txt", Risk: "write", Reason: "The file is needed for the next step.", OfferAutoReview: true, ReviewFirst: true}
	screen, _, lines := phoneCardOn(t, details, 45, 36)
	text := strings.Join(lines, "\n")
	for _, absent := range []string{ui.DecisionKeyHint, "(y)", "(n)", "execute_command", "Target"} {
		if strings.Contains(text, absent) {
			t.Errorf("the card shows %q:\n%s", absent, text)
		}
	}
	title, kind, command, reason, allow := rowWith(lines, "Allow this command?"), rowWith(lines, "Run command · Changes files"), rowWith(lines, "touch hello.txt"), rowWith(lines, "The file is needed"), rowWith(lines, "Always allow")
	if title < 0 || title >= kind || kind >= command || command >= reason || reason >= allow {
		t.Fatalf("title %d, kind %d, command %d, reason %d, Allow %d:\n%s", title, kind, command, reason, allow, text)
	}
	for _, choice := range screen.Details().Choices() {
		if rowWith(lines, choice.Label) < 0 {
			t.Errorf("no %q button:\n%s", choice.Label, text)
		}
	}
	x := strings.Index(lines[allow], "Allow")
	for _, y := range []int{allow - 1, allow, allow + 1} {
		_, host, _ := phoneCardOn(t, details, 45, 36) // an answer closes the card
		result := host.Handle(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
		if result.Cmd == nil {
			t.Fatalf("a tap at row %d of Allow did nothing", y)
		}
		if msg, ok := result.Cmd().(ResultMsg); !ok || msg.Choice != ChoiceAllow {
			t.Fatalf("a tap at row %d answered %+v", y, result.Cmd())
		}
	}
}

// A long command scrolls in its box; the question and the answers stay.
func TestPhoneRequestKeepsAnswersBesideALongCommand(t *testing.T) {
	var script []string
	for i := range 60 {
		script = append(script, "echo step "+strings.Repeat("x", i%7))
	}
	details := Details{Question: "Allow this command?", Operation: "Run command", Target: strings.Join(script, "\n") + "\nlast line", Reason: "Because.", Risk: "destructive"}
	_, host, lines := phoneCardOn(t, details, 45, 30)
	if len(lines) != 30 || rowWith(lines, "Allow this command?") < 0 || rowWith(lines, "Deny") < 0 || rowWith(lines, "Because.") < 0 {
		t.Fatalf("the card lost a part:\n%s", strings.Join(lines, "\n"))
	}
	box := rowWith(lines, "echo step")
	for range 80 {
		host.Handle(tea.MouseWheelMsg{X: 10, Y: box, Button: tea.MouseWheelDown})
	}
	buffer := surface.NewCellBuffer(45, 30)
	host.Paint(buffer)
	after := paintedRows(buffer, 45, 30)
	if rowWith(after, "last line") < 0 {
		t.Fatalf("the command does not scroll to its end:\n%s", strings.Join(after, "\n"))
	}
}

// The model switch keeps its switch for a remembered choice.
func TestPhoneModelSwitchKeepsRemember(t *testing.T) {
	screen, host, lines := phoneCardOn(t, Details{Operation: conversation.ModelSwitchOperation, Target: "a smaller model", ReviewFirst: true}, 45, 36)
	row := rowWith(lines, "Do not ask again")
	if rowWith(lines, "Switch to a smaller model?") < 0 || row < 0 {
		t.Fatalf("the card is\n%s", strings.Join(lines, "\n"))
	}
	host.Handle(tea.MouseClickMsg{X: 4, Y: row, Button: tea.MouseLeft})
	if !screen.remember.Checked() {
		t.Fatal("a tap did not turn the switch on")
	}
}
