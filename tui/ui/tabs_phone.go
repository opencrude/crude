package ui

import (
	"crude/tui/cell"
	"crude/tui/surface"
)

// On a phone the strip is one long row of whole labels behind the screen. The
// first label starts on the page's margin; from there the finger drags the row
// sideways (SideScroller), and it runs from edge to edge as its rule does
// (SetRuleBleed). It fades out where more tabs follow. The active tab comes
// into view with its neighbours, so that one tap goes on to the next one.

var _ SideScroller = (*Tabs)(nil)

// phoneStrip is where the long row stands behind the screen.
type phoneStrip struct {
	places  []tabRange // every tab in the long row
	lead    int        // the columns on screen before the strip's own bounds
	width   int        // the columns on screen
	length  int        // its columns
	offset  int        // the first column on screen
	limit   int        // the last offset
	grabbed int        // the offset when the finger took it
}

const (
	// phoneTabPeek is how much of the next tab shows beside the active one
	// when it does not fit, so that the person sees the strip go on.
	phoneTabPeek = 6
	// phoneTabFade is how many columns at an end of the strip fade out where
	// more tabs follow.
	phoneTabFade = 5
)

// layoutPhone places the labels in the long row and returns the part of each
// tab that is inside the strip's own bounds, contentW columns wide.
func (t *Tabs) layoutPhone(ranges []tabRange, contentW, inset int) []tabRange {
	s := &t.strip
	s.places = s.places[:0]
	x, width := t.ruleSpan(contentW)
	s.lead, s.width = -x, width
	x = s.lead + inset
	for i := range t.items {
		end := x + t.idealTabWidth(i, t.displayLabel(i))
		place := tabRange{start: x, end: end, closeStart: end, labelStart: x}
		if t.items[i].Closable {
			place.closeStart = end - t.closeWidth()
		}
		s.places = append(s.places, place)
		x = end + tabGap
	}
	s.length = x - tabGap + s.lead // the last label ends on the margin
	s.limit = max(0, s.length-width)
	if !t.manualScroll {
		s.offset = t.revealActive(width)
	}
	s.offset = min(s.limit, max(0, s.offset))
	for i, place := range s.places {
		start := s.offset + s.lead // of the bounds in the long row
		if place.end <= start || place.start >= start+contentW {
			ranges[i] = tabRange{start: -1, end: -1, closeStart: -1, labelStart: -1}
			continue
		}
		ranges[i] = tabRange{
			start: max(0, place.start-start), end: min(contentW, place.end-start),
			closeStart: min(contentW, max(0, place.closeStart-start)), labelStart: place.start - start,
		}
	}
	return ranges
}

// revealActive is the offset nearest to the current one that shows the active
// tab with both neighbours, or with a part of them when they do not fit.
func (t *Tabs) revealActive(width int) int {
	places := t.strip.places
	if t.active < 0 || t.active >= len(places) {
		return 0
	}
	active := places[t.active]
	from, to := 0, t.strip.length
	if t.active > 0 {
		from = places[t.active-1].start
	}
	if t.active < len(places)-1 {
		to = places[t.active+1].end
	}
	if to-from > width {
		from, to = max(from, active.start-tabGap-phoneTabPeek), min(to, active.end+tabGap+phoneTabPeek)
	}
	return min(from, max(t.strip.offset, to-width))
}

// GrabSideways implements SideScroller. A strip that already shows its first
// tab leaves a finger to the right to the navigation drawer.
func (t *Tabs) GrabSideways(columns int) bool {
	s := &t.strip
	if !t.phone || s.limit == 0 || columns > 0 && s.offset == 0 {
		return false
	}
	s.grabbed = s.offset
	return true
}

// DragSideways implements SideScroller.
func (t *Tabs) DragSideways(columns int) bool {
	s := &t.strip
	offset := min(s.limit, max(0, s.grabbed-columns))
	if offset == s.offset {
		return false
	}
	s.offset, t.manualScroll, t.hover = offset, true, -1
	if r := t.Bounds(); !r.Empty() {
		t.ranges = t.computeRanges(r.W)
	}
	return true
}

// showPhoneRow copies the part of the long row that is on screen to the strip
// at (x, y) and fades it toward an end that has more tabs, so that the strip
// reads as going on and not as cut off. The underline of the active tab goes
// along on the row below, in the glyph of the rule.
func (t *Tabs) showPhoneRow(buf, row *surface.CellBuffer, x, y int, bg cell.Color, underline cell.Cell) {
	s := &t.strip
	x, width := x-s.lead, s.width
	for col := range width {
		c := row.Get(s.offset+col, 0)
		if s.offset+col >= s.length || col == 0 && c.Width == 0 || col == width-1 && c.Width > 1 {
			c = cell.BlankCell(bg) // nothing, or half of a wide character
		}
		from := 0
		if s.offset < s.limit {
			from = max(from, phoneTabFade-(width-1-col))
		}
		if s.offset > 0 {
			from = max(from, phoneTabFade-col)
		}
		if from > 0 {
			c.FG = c.FG.Blend(bg, float32(from)/float32(phoneTabFade+1))
		}
		if c.Width > 0 {
			buf.Set(x+col, y, c)
		}
		if at := s.offset + col; t.active >= 0 && t.active < len(s.places) && at >= s.places[t.active].start && at < s.places[t.active].end && t.Bounds().H > 1 {
			buf.Set(x+col, y+1, underline)
		}
	}
}
