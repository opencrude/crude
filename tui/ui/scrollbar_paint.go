package ui

import (
	"crude/tui/cell"
	"crude/tui/fileicons"
	"crude/tui/surface"
	"crude/tui/theme"
)

// scrollbarGlyph returns the character at pos of a track whose thumb has length
// cells from top, and whether it is the thumb. Crude's own font has thumbs with
// round ends. Else a thumb is a heavy line; both lines of Unicode stand in the
// middle of their cell, so the thumb lies on its track.
func scrollbarGlyph(tokens *TokenSet, horizontal, emphasized bool, pos, top, length int) (rune, bool) {
	crude := tokens.Curves() && tokens.CrudeFont()
	if pos >= top && pos < top+length {
		switch {
		case crude:
			return fileicons.ScrollThumb(horizontal, emphasized, pos-top, length), true
		case horizontal:
			return '━', true
		case emphasized:
			return '█', true
		}
		return '┃', true
	}
	switch {
	case !horizontal:
		return '│', false
	case crude:
		return fileicons.ScrollTrack, false
	}
	return '─', false
}

// ScrollbarCell returns the track or thumb cell for one row of a vertical track.
func ScrollbarCell(scroll *ScrollModel, trackH, trackRow int, tokens *TokenSet, bg cell.Color) cell.Cell {
	return ScrollbarCellState(scroll, trackH, trackRow, tokens, bg, false)
}

// ScrollbarCellState paints a vertical scrollbar cell with explicit hover or
// drag emphasis for manually composed scrollbar adapters.
func ScrollbarCellState(scroll *ScrollModel, trackH, trackRow int, tokens *TokenSet, bg cell.Color, emphasized bool) cell.Cell {
	if scroll == nil || trackH <= 0 || trackRow < 0 || trackRow >= trackH {
		return cell.BlankCell(bg)
	}
	if tokens == nil {
		tokens = NewTokenSet(theme.DefaultDark())
	}
	if bg.IsDefault() {
		bg = tokens.Color(ColorBg)
	}
	trackFG := tokens.Color(ColorBorder)
	thumbFG := tokens.Color(ColorMuted)
	if scroll.MaxOffset() <= 0 {
		return cell.NewCell('│', trackFG, bg, 0)
	}
	top, th := scroll.ThumbBounds(trackH)
	ch, thumb := scrollbarGlyph(tokens, false, emphasized, trackRow, top, th)
	fg := trackFG
	switch {
	case thumb && emphasized:
		fg = tokens.Color(ColorFg)
	case thumb:
		fg = thumbFG
	}
	return cell.NewCell(ch, fg, bg, 0)
}

// PhoneScrollbarCell returns one row of a phone's scroll position: a quiet
// thumb without a track, as phones show, and blank where the thumb is not.
func PhoneScrollbarCell(scroll *ScrollModel, trackH, trackRow int, tokens *TokenSet, bg cell.Color) cell.Cell {
	if scroll == nil || tokens == nil || scroll.MaxOffset() <= 0 {
		return cell.BlankCell(bg)
	}
	top, length := scroll.ThumbBounds(trackH)
	glyph, thumb := scrollbarGlyph(tokens, false, false, trackRow, top, length)
	if !thumb {
		return cell.BlankCell(bg)
	}
	return cell.NewCell(glyph, tokens.Color(ColorBorder), bg, 0)
}

// PaintScrollbarCell writes one track/thumb cell at (x,y).
func PaintScrollbarCell(buf *surface.CellBuffer, x, y int, scroll *ScrollModel, trackH, trackRow int, tokens *TokenSet, bg cell.Color) {
	if buf == nil {
		return
	}
	buf.Set(x, y, ScrollbarCell(scroll, trackH, trackRow, tokens, bg))
}
