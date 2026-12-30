package question

import (
	"strings"
	"testing"

	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

// cellsOn counts the painted cells whose background is role's color.
func cellsOn(buf *surface.CellBuffer, tokens *ui.TokenSet, role ui.SemanticColor) int {
	want := tokens.Color(role)
	count := 0
	for y := range buf.Height() {
		for x := range buf.Width() {
			if buf.Get(x, y).BG == want {
				count++
			}
		}
	}
	return count
}

// In the floating request window the whole request sits on the dialog's
// popup fill, like the frame around it. In a session deck it sits on the
// chat surface. No part keeps the other place's fill.
func TestRequestFollowsTheFillOfItsPlace(t *testing.T) {
	th := theme.DefaultDark()
	tokens := ui.NewTokenSet(th)
	if tokens.Color(ui.ColorBg) == tokens.Color(ui.ColorPopupBg) {
		t.Fatal("setup: the theme must tell the shell and popup fills apart")
	}
	items := []Item{
		{Header: "Opening", Question: "What should the demo open with?", Options: []string{"A live coding task", "A quick tour"}},
		{Header: "Takeaway", Question: "What should viewers remember?"},
	}
	screen, host := themedQuestionHost(t, th, items, 96, 18)

	screen.SetFloating(true)
	host.MarkLayout()
	buf := paintQuestion(host, 96, 18)
	if got := cellsOn(buf, tokens, ui.ColorBg); got != 0 {
		t.Fatalf("floating request paints %d cells on the shell fill:\n%s", got, bufferText(buf))
	}
	if cellsOn(buf, tokens, ui.ColorPopupBg) < 96*18/2 {
		t.Fatalf("floating request body is not on the popup fill:\n%s", bufferText(buf))
	}

	screen.SetFloating(false)
	host.MarkLayout()
	buf = paintQuestion(host, 96, 18)
	if got := cellsOn(buf, tokens, ui.ColorPopupBg); got != 0 {
		t.Fatalf("docked request paints %d cells on the popup fill", got)
	}
}

// A write-in change made outside the request's own keys, such as an
// attachment that finished storing, arrives between layouts. The question and
// its choices stay readable at once; they never paint as blank rows until the
// pointer moves.
func TestOutsideWriteInChangeKeepsQuestionText(t *testing.T) {
	items := []Item{
		{Header: "Features", Question: "Which features would you like to see?", Options: []string{"Agents", "Editor"}, Multiple: true},
		{Header: "Takeaway", Question: "What should viewers remember?"},
	}
	for _, name := range []string{"current", "other"} {
		t.Run(name, func(t *testing.T) {
			screen, host := questionHost(t, items, 96, 18)
			paintQuestion(host, 96, 18)
			composer := screen.composers[0]
			if name == "other" {
				composer = screen.composers[1]
			}
			composer.InsertText("[Pasted IMG2]")
			if !screen.ComposerChanged(composer) {
				t.Fatal("the request does not own its write-in")
			}
			// No relayout: the change is painted as it arrives.
			buf := paintQuestion(host, 96, 18)
			text := bufferText(buf)
			for _, want := range []string{"1 of 2 · Features", "Which features would you like to see?", "Agents", "Editor"} {
				if !strings.Contains(text, want) {
					t.Fatalf("%q is missing after the write-in changed:\n%s", want, text)
				}
			}
			if strings.Contains(text, "What should viewers remember?") {
				t.Fatalf("another question's text replaced the current one:\n%s", text)
			}
		})
	}
}
