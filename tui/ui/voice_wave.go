package ui

import (
	"math"

	"crude/tui/cell"
	"crude/tui/surface"
)

// BrailleDots are the braille bits of a cell's left and right columns, top to
// bottom. The bits follow U+2800.
var BrailleDots = [2][4]rune{{0x01, 0x02, 0x04, 0x40}, {0x08, 0x10, 0x20, 0x80}}

// VoiceWave draws a sound as two smooth waves that cross in the middle row.
// It is flat without sound and grows with Level. Ink glows in the middle and
// fades to the background at both ends.
type VoiceWave struct {
	Level float64 // 0 to 1
	Phase float64 // moves the waves; the caller owns the clock
	Ink   cell.Color
	Bg    cell.Color
}

// Paint draws the wave into r, with two by four dots in each cell.
func (v VoiceWave) Paint(buf *surface.CellBuffer, r Rect) {
	if buf == nil || r.Empty() {
		return
	}
	dotsW, dotsH := r.W*2, r.H*4
	grid := make([]rune, r.W*r.H)
	middle, reach := float64(dotsH/2), float64(dotsH/2-1) // a whole row, so silence is one straight line
	level := min(1, max(0, v.Level))
	line := func(strength, waves, phase float64) {
		last := -1
		for x := range dotsW {
			at := (float64(x) + 0.5) / float64(dotsW)
			envelope := math.Pow(math.Sin(math.Pi*at), 2)
			y := middle + reach*strength*level*envelope*math.Sin(2*math.Pi*waves*at-phase)
			dot := min(dotsH-1, max(0, int(math.Round(y))))
			from, to := dot, dot
			if last >= 0 { // no gaps on a steep part
				from, to = min(dot, last), max(dot, last)
				if last < dot {
					from++
				} else if last > dot {
					to--
				}
			}
			for d := from; d <= to; d++ {
				grid[d/4*r.W+x/2] |= BrailleDots[x%2][d%4]
			}
			last = dot
		}
	}
	waves := max(1.5, float64(r.W)/18)
	line(1, waves, v.Phase)
	if level > 0.04 {
		line(0.6, waves*1.4, -v.Phase*1.3)
	}
	for i, bits := range grid {
		if bits == 0 {
			continue
		}
		at := (float64(i%r.W) + 0.5) / float64(r.W)
		glow := float32(0.25 + 0.75*math.Sin(math.Pi*at))
		buf.Set(r.X+i%r.W, r.Y+i/r.W, cell.Cell{Char: 0x2800 + bits, Width: 1, FG: v.Bg.Blend(v.Ink, glow), BG: v.Bg})
	}
}
