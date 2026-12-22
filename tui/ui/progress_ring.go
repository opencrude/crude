package ui

import (
	"sync"

	"crude/tui/cell"
	"crude/tui/fileicons"
	"crude/tui/rendering"
	"crude/tui/surface"
)

// ProgressRing draws a circular meter around a padded icon. Native pictures
// and Crude RTL show each whole percent; two Braille cells show eight steps
// on other terminals. Unknown usage leaves the icon and its activity alone.
type ProgressRing struct {
	Known    bool
	Percent  int
	Pictures RingPictures
}

// RingPictures supplies immutable, worker-prepared pictures. A nil result
// keeps the current theme's text fallback until the picture is ready.
type RingPictures interface {
	RingPicture(RingImage) *Picture
}

// ringGlyphs holds the three cells of every ring state, for the solid star
// and the outline star of the activity clock.
var ringGlyphs = sync.OnceValue(func() *[2][101][3]string {
	var glyphs [2][101][3]string
	for star := range glyphs {
		for percent := range glyphs[star] {
			for position := range 3 {
				offset := (star*3+position)*fileicons.CrudeRingStride + percent
				glyphs[star][percent][position] = string(fileicons.CrudeRing + rune(offset))
			}
		}
	}
	return &glyphs
})

// paint draws the ring over a label of width cells at (x, y) with the
// label's colors. outline selects the activity clock's alternate star.
func (r ProgressRing) paint(buf *surface.CellBuffer, x, y, width int, room Size, t *TokenSet, fg, bg cell.Color, attr cell.Attrs, outline bool, ctx PaintContext) *Picture {
	if width < 3 {
		return nil
	}
	percent := min(100, max(0, r.Percent))
	low := percent <= 20
	if low && !ctx.Focused {
		fg = t.Color(ColorWarning)
	}
	g := ctx.Images
	if room.W >= RingColumns && room.H >= RingRows && r.Pictures != nil && g.CellWidth > 0 && g.CellHeight > 0 && !fg.IsDefault() {
		star := fg
		if !ctx.Focused {
			star = fg.Blend(t.Color(ColorFg), .35)
		}
		center := float64(width-2) / 2
		if t.NerdFont() && width == 3 {
			if measured := fileicons.RailIconCenter(); measured > 0 {
				center = measured
			}
		}
		p := r.Pictures.RingPicture(RingImage{Graphics: g, Ink: fg, Star: star, Percent: percent, Outline: outline, IconCenter: center})
		if g.Native(p) && p.Cols == RingColumns && p.Rows == RingRows {
			for row := range p.Rows {
				p.PaintRow(buf, x, y-p.Rows/2+row, row, p.Cols, true, bg)
			}
			return p
		}
	}
	if width == 3 && t.CrudeFont() && r.paintCircle(buf, x, y, fg, bg, attr, outline) {
		return nil
	}
	// The two Braille cells trace a circle clockwise, starting at the top
	// right. Use a muted arc for an empty half, not an absent measurement.
	steps := (percent*8 + 50) / 100
	if percent > 0 {
		steps = max(1, steps)
	}
	if percent < 100 {
		steps = min(7, steps)
	}
	arc := func(col, n int, dots [4]rune) {
		ink := ColorAccent2
		if low {
			ink = ColorWarning
		}
		if n == 0 {
			ink = ColorBorder
			n = 4
		}
		glyph := rune(0x2800)
		for _, dot := range dots[:n] {
			glyph |= dot
		}
		if text := string(glyph); rendering.VisibleWidth(text) == 1 {
			buf.WriteString(col, y, text, t.Color(ink), bg, 0)
		}
	}
	arc(x+width-1, min(4, steps), [4]rune{1, 16, 32, 64})
	arc(x, max(0, steps-4), [4]rune{128, 4, 2, 8})
	return nil
}

// paintCircle replaces the label with the three cells of the font's ring.
// Ring cells are private-use characters, so they take the ambiguous width
// that the startup probe measured, like Nerd Font file icons. A terminal that
// draws that class two cells wide keeps the Braille ring.
func (r ProgressRing) paintCircle(buf *surface.CellBuffer, x, y int, fg, bg cell.Color, attr cell.Attrs, outline bool) bool {
	star := 0
	if outline {
		star = 1
	}
	cells := &ringGlyphs()[star][min(100, max(0, r.Percent))]
	for _, glyph := range cells {
		if rendering.VisibleWidth(glyph) != 1 {
			return false
		}
	}
	for i, glyph := range cells {
		buf.WriteString(x+i, y, glyph, fg, bg, attr)
	}
	return true
}
