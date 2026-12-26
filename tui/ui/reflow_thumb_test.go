package ui

import "testing"

// A reader scrolls up three rows at a time while more offscreen items get
// their actual height. Dragging uses the very same track as those steps.
func TestReflowThumbTracksBothDirectionsAndDrag(t *testing.T) {
	for _, height := range []int{9, 27, 64} {
		s := SyncScrollModel(nil, 500, height, 270)
		for _, change := range []int{35, -48, 105, -20, 19, 17, -4, 150} {
			s.ScrollBy(-3)
			start, _ := s.ThumbBounds(height)
			before := *s
			s.SetContent(s.Content() + change)
			s.ScrollTo(before.Offset() + change)
			s.ReflowThumb(before, 0, false)
			if top, _ := s.ThumbBounds(height); top != start {
				t.Fatalf("height %d correction %+d moved thumb %d -> %d", height, change, start, top)
			}
		}
		bar := NewScrollbarControl("bar", s, nil)
		bar.Layout(LayoutContext{}, Rect{W: 1, H: height})
		top, size := s.ThumbBounds(height)
		if !bar.beginDrag(top) {
			t.Fatal("painted thumb could not be grabbed")
		}
		prior := s.Offset()
		bar.dragTo(top)
		if s.Offset() != prior {
			t.Fatalf("stationary drag moved %d -> %d", prior, s.Offset())
		}
		for _, direction := range []int{1, -1} {
			start := 0
			if direction < 0 {
				start = height - size
			}
			for pos := start; pos >= 0 && pos <= height-size; pos += direction {
				bar.dragTo(pos)
				if got, _ := s.ThumbBounds(height); got != pos {
					t.Fatalf("track %d drag to %d painted at %d", height, pos, got)
				}
			}
		}
		if s.Offset() != 0 {
			t.Fatal("drag did not reach the beginning")
		}
		last := 0
		for i := 0; i <= s.MaxOffset(); i++ {
			s.ScrollTo(i)
			at, _ := s.ThumbBounds(height)
			if at < last || at > last+1 {
				t.Fatalf("thumb jumped on one line: %d -> %d", last, at)
			}
			last = at
		}
		if last+size != height {
			t.Fatal("drag did not reach the bottom")
		}
		s.SetViewport(height + 1)
		s.ScrollTo(100)
		plain := SyncScrollModel(nil, s.Content(), height+1, 100)
		a, b := s.ThumbBounds(height + 1)
		x, y := plain.ThumbBounds(height + 1)
		if a != x || b != y {
			t.Fatal("a resize reused the old mapping")
		}
	}
}
