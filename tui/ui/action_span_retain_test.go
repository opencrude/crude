package ui

import "testing"

// A page clears its parts before it places them again in the same layout. The
// control of an action keeps its identity through that: a new one would make
// the Host repaint the whole shell on every frame.
func TestActionSpansKeepTheirControlThroughAnEmptyPlace(t *testing.T) {
	var spans ActionSpans
	place := func(r Rect) {
		spans.Begin("page", nil)
		spans.Place(LayoutContext{}, r, "MCP", "open", "", SpanStyle{})
		spans.End()
	}
	place(Rect{W: 3, H: 1})
	first := spans.Children()[0]
	place(Rect{})
	if len(spans.Children()) != 0 {
		t.Fatal("an action without room is shown")
	}
	place(Rect{W: 3, H: 1})
	if spans.Children()[0] != first {
		t.Fatalf("the action got a new control: %q, then %q", first.ID(), spans.Children()[0].ID())
	}
}
