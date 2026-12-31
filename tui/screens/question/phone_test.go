package question

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

// phoneCard is a request in the deck of a phone, driven by a finger.
type phoneCard struct {
	t      *testing.T
	screen *Screen
	deck   *ui.PanelDeck
	host   *ui.Host
	rows   int // the most rows the deck may take
	buffer *surface.CellBuffer
	result tea.Msg
}

const phoneCardWidth = 45

func newPhoneCard(t *testing.T, rows int, questions string) *phoneCard {
	t.Helper()
	screen := New(theme.DefaultDark())
	if screen.Reset(questions) == 0 {
		t.Fatal("the request has no questions")
	}
	deck := ui.NewPanelDeck("deck", screen.tokens)
	deck.Open(ui.PanelEntry{ID: "question", Title: "Questions", Content: screen, Policy: ui.PanelBlocking})
	host := ui.NewHost(theme.DefaultDark(), deck)
	host.SetCoarsePointer(true)
	card := &phoneCard{t: t, screen: screen, deck: deck, host: host, rows: rows}
	card.paint()
	return card
}

// paint lays the card out as the shell does: the deck measures its content
// before each frame.
func (c *phoneCard) paint() {
	c.t.Helper()
	c.deck.SetPhone(true)
	height := c.deck.PreferredHeight(phoneCardWidth, c.rows)
	if height > c.rows {
		c.t.Fatalf("the card wants %d of %d rows", height, c.rows)
	}
	c.host.Resize(phoneCardWidth, height)
	c.host.MarkLayout()
	c.host.Layout()
	c.buffer = surface.NewCellBuffer(phoneCardWidth, height)
	c.host.Paint(c.buffer)
}

// row is the row of the first text, or -1.
func (c *phoneCard) row(text string) int {
	if _, y, ok := bufferFind(c.buffer, text); ok {
		return y
	}
	return -1
}

// leads reports whether the button with text has the accent fill.
func (c *phoneCard) leads(text string) bool {
	c.t.Helper()
	x, y, ok := bufferFind(c.buffer, text)
	if !ok {
		c.t.Fatalf("no %q on the card", text)
	}
	return c.buffer.Get(x, y).BG.Equal(c.screen.tokens.Color(ui.ColorAccent))
}

func (c *phoneCard) tap(text string) {
	c.t.Helper()
	x, y, ok := bufferFind(c.buffer, text)
	if !ok {
		c.t.Fatalf("no %q on the card", text)
	}
	c.tapAt(x, y)
}

func (c *phoneCard) tapAt(x, y int) {
	c.t.Helper()
	for _, msg := range []tea.Msg{tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft}, tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft}} {
		if result := c.host.Handle(msg); result.Cmd != nil {
			c.result = result.Cmd()
		}
	}
	c.paint()
}

func (c *phoneCard) answers() map[string]string {
	c.t.Helper()
	msg, ok := c.result.(ResultMsg)
	if !ok {
		c.t.Fatalf("the card sent %T, want its answers", c.result)
	}
	return msg.Result.Answers
}

// One question needs one tap to choose and one to send. The choice stays
// open to change until then. Without an answer the person can skip it.
func TestPhoneQuestionSendsFromTheCard(t *testing.T) {
	const drinks = `[{"question":"What do you drink?","header":"Drink","options":["Tea","Coffee"]}]`
	card := newPhoneCard(t, 40, drinks)
	for _, absent := range []string{"Question 1 of 1", "Enter:", "Review"} {
		if card.row(absent) >= 0 {
			t.Errorf("the card shows %q", absent)
		}
	}
	if heading, question, tea := card.row("Drink"), card.row("What do you drink?"), card.row("Tea"); heading < 0 || heading >= question || question >= tea {
		t.Fatalf("heading on row %d, question on %d, first choice on %d", heading, question, tea)
	}
	if got := card.row("Coffee") - card.row("Tea"); got != ui.PhoneTargetRows {
		t.Fatalf("a choice has %d rows, want a touch target", got)
	}

	if card.row("Send") >= 0 || card.leads("Skip") {
		t.Fatal("the card offers to send an answer that does not exist")
	}
	card.tap("Skip")
	if got, ok := card.answers()["1"]; !ok || got != "" {
		t.Fatalf("Skip sent %q, %v; want an empty answer", got, ok)
	}
	card.result = nil
	// The whole box is the target: a tap on its padding, far from the text.
	card.tapAt(phoneCardWidth-ui.PhoneMargin-2, card.row("Tea")+1)
	if got := card.screen.Answer(0); got != "Tea" || card.result != nil {
		t.Fatalf("the tap chose %q and sent %T", got, card.result)
	}
	card.tap("Coffee")
	if !card.leads("Send") || card.leads("Cancel") {
		t.Fatal("Send does not lead the card")
	}
	card.tap("Send")
	if got := card.answers()["1"]; got != "Coffee" {
		t.Fatalf("sent %q, want Coffee", got)
	}
}

// The write-in is the last choice: text claims the answer, and a tap on
// another choice takes it back without the loss of the draft.
func TestPhoneQuestionWriteInIsAChoice(t *testing.T) {
	card := newPhoneCard(t, 40, `[{"question":"What do you drink?","options":["Tea","Coffee"]}]`)
	card.tap("Type your own answer")
	if card.host.Focused() != InputID || !card.host.FocusAcceptsText() {
		t.Fatalf("a tap on the write-in focused %q", card.host.Focused())
	}
	x, y, _ := bufferFind(card.buffer, "Type your own answer")
	if !card.host.TextAt(x, y) {
		t.Fatal("the write-in does not ask for the keyboard")
	}
	for _, r := range "Mate" {
		card.host.Handle(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	card.paint()
	if got := card.screen.Answer(0); got != "Mate" || !card.leads("Send") {
		t.Fatalf("the answer is %q; Send leads: %v", got, card.leads("Send"))
	}
	card.tap("Tea")
	if got := card.screen.Answer(0); got != "Tea" || card.row("Mate") < 0 {
		t.Fatalf("the answer is %q, the draft on row %d", got, card.row("Mate"))
	}
	// The desktop form of the same request keeps both.
	card.screen.SetPhone(false)
	if got := card.screen.Answer(0); got != "Tea" || card.screen.CurrentComposer().Value() != "Mate" {
		t.Fatalf("the desktop form has the answer %q and the draft %q", got, card.screen.CurrentComposer().Value())
	}
}

// More questions end with the review: a tap on an answer opens its question.
func TestPhoneQuestionsEndWithTheReview(t *testing.T) {
	card := newPhoneCard(t, 40, `[
		{"question":"What do you drink?","options":["Tea","Coffee"]},
		{"question":"What do you eat?","options":["Bread","Cake"],"multiple":true}
	]`)
	card.tap("Tea")
	if card.screen.Current() != 1 || card.row("2 of 2") < 0 {
		t.Fatalf("the choice did not open question 2: at %d", card.screen.Current())
	}
	card.tap("Bread")
	card.tap("Cake")
	if !card.leads("Review") || card.leads("Back") {
		t.Fatal("Review does not lead the card")
	}
	card.tap("Review")
	if !card.screen.Reviewing() || card.row("Bread, Cake") < 0 || card.row("Tea") < 0 {
		t.Fatal("the review does not show the answers")
	}
	card.tap("What do you drink?")
	if card.screen.Reviewing() || card.screen.Current() != 0 {
		t.Fatal("a tap on an answer did not open its question")
	}
	card.tap("Coffee")
	card.tap("Send")
	if got := card.answers(); got["1"] != "Coffee" || got["2"] != "Bread, Cake" {
		t.Fatalf("sent %v", got)
	}
}

// Beside the keyboard there is little room: the choices scroll, and the
// write-in and Send stay.
func TestPhoneQuestionKeepsSendInAShortCard(t *testing.T) {
	options := `"` + strings.Join([]string{"One", "Two", "Three", "Four", "Five", "Six", "Last"}, `","`) + `"`
	for rows := 10; rows <= 20; rows++ {
		card := newPhoneCard(t, rows, `[{"question":"Which number?","options":[`+options+`]}]`)
		if card.row("Skip") < 0 || card.row("Type your own answer") < 0 {
			t.Fatalf("at %d rows the card has Skip on %d and the write-in on %d", rows, card.row("Skip"), card.row("Type your own answer"))
		}
		if more := card.row("↓") >= 0; more != (card.row("Last") < 0) {
			t.Fatalf("at %d rows the mark of more choices shows: %v", rows, more)
		}
		for range 60 {
			card.host.Handle(tea.MouseWheelMsg{X: 10, Y: 2, Button: tea.MouseWheelDown})
		}
		card.paint()
		if card.row("Last") < 0 {
			t.Fatalf("at %d rows the choices do not scroll to the last one", rows)
		}
		if card.row("↓") >= 0 {
			t.Fatalf("at %d rows the last choice says that more come", rows)
		}
	}
}
