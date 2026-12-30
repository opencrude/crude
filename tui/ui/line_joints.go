package ui

import (
	"slices"

	"crude/tui/cell"
	"crude/tui/surface"
)

// The arms of a line glyph.
const (
	armUp = 1 << iota
	armDown
	armLeft
	armRight
)

// lineGlyphs is the glyph for each set of arms.
var lineGlyphs = [16]rune{
	armUp | armDown: '│', armLeft | armRight: '─',
	armUp | armDown | armRight: '├', armUp | armDown | armLeft: '┤',
	armDown | armLeft | armRight: '┬', armUp | armLeft | armRight: '┴',
	armUp | armDown | armLeft | armRight: '┼',
}

func lineArms(glyph rune) int {
	switch glyph {
	case '│', '─', '├', '┤', '┬', '┴', '┼':
		return slices.Index(lineGlyphs[:], glyph)
	}
	return 0
}

// IsLineGlyph reports a glyph of the thin lines that divide panels.
func IsLineGlyph(glyph rune) bool { return lineArms(glyph) != 0 }

// joinLines makes the upright lines of a frame meet the level lines beside,
// above and below them, so a pane has corners and not gaps. It runs after each
// paint and works from the painted cells: each part of the frame still draws
// only its own line. Only a divider starts a joint, never a line in content.
func (h *Host) joinLines(buf *surface.CellBuffer) {
	for _, d := range h.dividers {
		r := h.screen[d.ID()]
		if r.Empty() || d.model.Dir() != Horizontal {
			continue
		}
		x := r.X + r.W/2
		arms := func(x, y int) int {
			if x < 0 || y < 0 || x >= buf.Width() || y >= buf.Height() {
				return 0
			}
			return lineArms(buf.Get(x, y).Char)
		}
		join := func(y, arms int) {
			if c := buf.Get(x, y); lineGlyphs[arms] != 0 && c.Char != lineGlyphs[arms] {
				buf.Set(x, y, cell.NewCell(lineGlyphs[arms], c.FG, c.BG, c.Attr))
			}
		}
		for y := r.Y; y < r.Y+r.H; y++ {
			if arms(x, y)&(armUp|armDown) != armUp|armDown {
				continue // hidden here, or a handle stands on the line
			}
			joint := armUp | armDown
			if arms(x-1, y)&armRight != 0 {
				joint |= armLeft
			}
			if arms(x+1, y)&armLeft != 0 {
				joint |= armRight
			}
			join(y, joint)
		}
		// The level lines above and below belong to other parts of the frame.
		for _, end := range [2]struct{ level, inside, outside, in, out int }{
			{r.Y - 1, r.Y, r.Y - 2, armDown, armUp},
			{r.Y + r.H, r.Y + r.H - 1, r.Y + r.H + 1, armUp, armDown},
		} {
			if arms(x, end.level)&(armLeft|armRight) != armLeft|armRight {
				continue
			}
			joint := armLeft | armRight
			if arms(x, end.inside)&end.out != 0 {
				joint |= end.in
			}
			if arms(x, end.outside)&end.in != 0 {
				joint |= end.out
			}
			join(end.level, joint)
		}
	}
}
