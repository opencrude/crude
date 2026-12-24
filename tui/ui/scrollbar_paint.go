package ui

import (
	"crude/tui/cell"
	"crude/tui/surface"
	"crude/tui/theme"
)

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
	ch := rune('│')
	fg := trackFG
	if trackRow >= top && trackRow < top+th {
		ch = '┃'
		fg = thumbFG
		if emphasized {
			ch = '█'
			fg = tokens.Color(ColorFg)
			bg = tokens.Color(ColorHover)
		}
	}
	return cell.NewCell(ch, fg, bg, 0)
}

// PhoneScrollbarCell returns one row of a phone's scroll position: a quiet
// thumb without a track, as phones show, and blank where the thumb is not.
func PhoneScrollbarCell(scroll *ScrollModel, trackH, trackRow int, tokens *TokenSet, bg cell.Color) cell.Cell {
	if scroll == nil || tokens == nil || scroll.MaxOffset() <= 0 {
		return cell.BlankCell(bg)
	}
	if top, h := scroll.ThumbBounds(trackH); trackRow < top || trackRow >= top+h {
		return cell.BlankCell(bg)
	}
	return cell.NewCell('┃', tokens.Color(ColorBorder), bg, 0)
}

// PaintScrollbarCell writes one track/thumb cell at (x,y).
func PaintScrollbarCell(buf *surface.CellBuffer, x, y int, scroll *ScrollModel, trackH, trackRow int, tokens *TokenSet, bg cell.Color) {
	if buf == nil {
		return
	}
	buf.Set(x, y, ScrollbarCell(scroll, trackH, trackRow, tokens, bg))
}
