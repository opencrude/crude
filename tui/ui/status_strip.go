package ui

import "crude/tui/cell"

// StatusStripColors keeps the strip in the active theme's palette instead of
// painting raw semantic foreground colors as full-strength background slabs.
// Real attention and the open panel strengthen the fill; idle controls retain
// distinct colored boundaries without presenting a permanent alarm.
func (ts *TokenSet) StatusStripColors(hue SemanticColor, active, attention bool) (fg, bg cell.Color) {
	weight := float32(0.55)
	if attention {
		weight = 0.75
	}
	if active {
		weight = 0.9
	}
	bg = ts.Color(ColorBg).Blend(ts.Color(hue), weight)
	return cell.ContrastInk(bg), bg
}

// StatusStripFillBeside keeps touching controls distinct even when fitting
// puts two equal attention hues next to one another.
func (ts *TokenSet) StatusStripFillBeside(hue SemanticColor, active, attention bool, previous cell.Color) cell.Color {
	ink, fill := ts.StatusStripColors(hue, active, attention)
	if fill.Equal(previous) {
		fill = fill.Blend(ink, 0.24)
	}
	return fill
}
