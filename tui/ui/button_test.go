package ui

import (
	"testing"

	"crude/tui/cell"
	"crude/tui/surface"
	"crude/tui/theme"
)

// The words of a button lead: its brackets are quieter at rest and under the
// pointer, and join the fill when the button has the keyboard.
func TestButtonBracketsStepBackFromTheLabel(t *testing.T) {
	for _, th := range theme.AllPresets() {
		tokens := NewTokenSet(th)
		b := NewButton("b", "Stage", "stage")
		b.SetTokens(tokens)
		b.SetVariant(VariantSecondary)
		b.SetBounds(Rect{W: ButtonWidth("Stage"), H: 1})
		buf := surface.NewCellBuffer(12, 1)
		for _, ctx := range []PaintContext{{}, {Hovered: true}, {Focused: true}} {
			b.Paint(buf, 0, 0, ctx)
			left, label, right := buf.Get(0, 0), buf.Get(2, 0), buf.Get(8, 0)
			if left.Char != '[' || label.Char != 'S' || right.Char != ']' {
				t.Fatalf("%s: button reads %c %c %c", th.Name, left.Char, label.Char, right.Char)
			}
			quiet := cell.ContrastRatio(left.FG, left.BG) < cell.ContrastRatio(label.FG, label.BG)
			if left.FG != right.FG || quiet == ctx.Focused {
				t.Fatalf("%s %+v: bracket ink %+v and %+v beside %+v", th.Name, ctx, left.FG, right.FG, label.FG)
			}
		}
	}
}
