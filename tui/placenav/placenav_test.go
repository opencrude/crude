package placenav

import (
	"testing"

	"crude/tui/editor"
	"crude/tui/window"
)

func TestBackAndForwardSkipClosedPlacesAndRestoreTheLastCaret(t *testing.T) {
	var history History
	a := Location{Tab: 1, Path: "a", Caret: editor.SourcePosition{Line: 3}, ScrollY: 2}
	near := a
	near.Caret.Line++
	history.Observe(a)
	history.Observe(near)
	absent := Location{Tab: 2}
	b := Location{Tab: 3, Path: "b"}
	history.Observe(absent)
	history.Observe(b)
	reachable := func(loc Location) bool { return loc.Path != "" }
	if got, ok := history.Move(true, b, true, reachable); !ok || got != near {
		t.Fatalf("Back = %+v, %v; want %+v", got, ok, near)
	}
	if got, ok := history.Move(false, near, true, reachable); !ok || got != b {
		t.Fatalf("Forward = %+v, %v", got, ok)
	}
	history.Move(true, b, true, reachable)
	history.RecordOrigin(near)
	if history.CanMove(false, reachable) {
		t.Fatal("a new jump retained stale Forward places")
	}
}

func TestHistoryBoundsBackAndForward(t *testing.T) {
	var history History
	for id := 1; id <= 200; id++ {
		history.Observe(Location{Tab: window.TabID(id)})
	}
	current := Location{Tab: 200}
	reachable := func(Location) bool { return true }
	for i := 1; i <= 64; i++ {
		got, ok := history.Move(true, current, true, reachable)
		if !ok || got.Tab != window.TabID(200-i) {
			t.Fatalf("Back %d = %+v, %v", i, got, ok)
		}
		current = got
	}
	if history.CanMove(true, reachable) {
		t.Fatal("Back exceeded its bound")
	}
	for i := 1; i <= 64; i++ {
		got, ok := history.Move(false, current, true, reachable)
		if !ok || got.Tab != window.TabID(136+i) {
			t.Fatalf("Forward %d = %+v, %v", i, got, ok)
		}
		current = got
	}
	if history.CanMove(false, reachable) {
		t.Fatal("Forward exceeded its bound")
	}
}
