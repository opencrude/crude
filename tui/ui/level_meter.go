package ui

import (
	"crude/tui/cell"
	"crude/tui/surface"
)

// Level is how full something is, as a line in the place of the numbers that
// say it. Cells is the width of the numbers at the start of the label. The
// pointer or the keys on the control bring the numbers back into the same
// cells, so the line needs no room of its own and nothing moves.
type Level struct {
	Cells int
	// Full is the used part and Fresh the part of it that is new, from 0 to 1.
	// The new part is the bright end of the line.
	Full, Fresh float32
	Ink         SemanticColor // of the used part
	Working     bool          // a soft light runs along the used part
}

// levelMillis is how long the line takes to reach a new level.
const levelMillis = 700

// levelMotion moves the end of the line to a new level instead of jumping.
type levelMotion struct {
	from, to float32
	start    int
	known    bool
}

// at is the level to draw at frame, a time in milliseconds.
func (m *levelMotion) at(target float32, frame int) float32 {
	if !m.known {
		*m = levelMotion{from: target, to: target, start: frame - levelMillis, known: true}
	}
	if target != m.to {
		m.from, m.to, m.start = m.now(frame), target, frame
	}
	return m.now(frame)
}

func (m *levelMotion) now(frame int) float32 {
	part := min(1, max(0, float32(frame-m.start)/levelMillis))
	rest := 1 - part
	return m.from + (m.to-m.from)*(1-rest*rest*rest) // fast at first, then it settles
}

func (m *levelMotion) moving(frame int) bool {
	return m.known && m.from != m.to && frame-m.start < levelMillis
}

// paintLevel draws the line over cells columns from x. A cell that is used in
// part has an ink between the two, as PaintMeter does.
func paintLevel(buf *surface.CellBuffer, x, y int, level Level, full float32, bg cell.Color, tide func(column int, ink cell.Color) cell.Color, t *TokenSet) {
	line := t.Glyphs().ProgressBar
	track, used, fresh := t.Color(ColorBorder), t.Color(level.Ink), t.Color(ColorAccent)
	width := float32(level.Cells)
	end, edge := full*width, max(0, full-level.Fresh)*width
	for i := range level.Cells {
		column := float32(i)
		ink := used.Blend(fresh, min(1, max(0, column+1-edge)))
		if tide != nil {
			ink = tide(i, ink)
		}
		ink = track.Blend(ink, min(1, max(0, end-column)))
		buf.WriteString(x+i, y, line, ink, bg, 0)
	}
}
