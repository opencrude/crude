package ui

import "sort"

// A virtual list can replace estimated heights while its reader is stationary.
// Keep one point on the track fixed and interpolate on either side of it. No
// scroll offset, row height, or input is delayed. Only the mapping changes.
type reflowThumb struct {
	pivot  int
	top    float64
	height int
}

// ReflowThumb finishes a virtual remeasurement. Before is the state after
// input but before layout. A growing tail counts measured rows, not temporary
// placeholders. The final layout always uses the actual thumb length.
func (s *ScrollModel) ReflowThumb(before ScrollModel, waiting int, growing bool) {
	h := s.viewport
	if h <= 1 || s.MaxOffset() == 0 {
		s.thumb = reflowThumb{}
		return
	}
	same := before.viewport == h && before.MaxOffset() > 0
	if s.autoScroll {
		s.thumb = reflowThumb{}
		if waiting > 0 || growing {
			size := max(1, h*h/max(h+1, s.content-waiting))
			if same && before.autoScroll && growing {
				_, old := before.ThumbBounds(h)
				size = min(size, old)
			}
			s.thumb.height = size
		}
		return
	}
	if !same || s.offset == 0 || s.offset == s.MaxOffset() {
		s.thumb = reflowThumb{}
		return
	}
	if before.content == s.content && before.offset == s.offset && before.thumb.height == 0 {
		return
	}
	// Preserve sub-cell progress too: rounding each correction to a whole row
	// would eventually stall a sequence of short wheel steps.
	_, oldSize := before.ThumbBounds(h)
	top := before.thumb.position(before.offset, before.MaxOffset(), h-oldSize)
	travel := h - max(1, h*h/s.content)
	// Only the two endpoints may own the very ends of the continuous
	// range. Leave at least a half-cell for reaching either one.
	s.thumb = reflowThumb{pivot: s.offset, top: min(max(top, 0.5), float64(travel)-0.5)}
}

func (t reflowThumb) position(offset, limit, travel int) float64 {
	if offset == limit {
		return float64(travel)
	}
	if t.pivot == 0 {
		return float64(offset) * float64(travel) / float64(limit)
	}
	if offset == t.pivot {
		return t.top
	}
	if offset < t.pivot {
		return t.top * float64(offset) / float64(t.pivot)
	}
	return t.top + (float64(travel)-t.top)*float64(offset-t.pivot)/float64(limit-t.pivot)
}

func (s *ScrollModel) dragThumb(top, track, travel int) {
	current, _ := s.ThumbBounds(track)
	if top == current {
		return
	}
	limit := s.MaxOffset()
	t := s.thumb
	switch {
	case top == 0:
		s.ScrollTo(0)
	case top == travel:
		s.ScrollTo(limit)
	case track != s.viewport || t.pivot == 0:
		s.ScrollTo((top*limit + travel - 1) / travel)
	default:
		// Invert the paint mapping itself. This keeps drag and release on
		// the same cell even at a rounding boundary next to the anchor.
		s.ScrollTo(sort.Search(limit, func(i int) bool { return int(t.position(i, limit, travel)) >= top }))
	}
}
