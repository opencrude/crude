package ui

import "crude/tui/cell"

// The strip is quiet until it has something to say. An idle control has no hue:
// muted ink on a small step above the frame. A control with news shows its hue
// in ink and fill, and only the open panel is filled with it. The step to the
// open panel is far larger than the one between the others, so one look finds
// it in every theme.
const (
	stripIdle      = 0.045
	stripAttention = 0.14
	stripActive    = 1
	// stripHover is the weight of the hue that the pointer adds to an idle
	// control. It stays below the weight of news, so it never reads as another
	// state.
	stripHover = 0.12
)

// StatusStripColors are the ink and fill of a control in the status strip.
func (ts *TokenSet) StatusStripColors(hue SemanticColor, active, attention bool) (fg, bg cell.Color) {
	return ts.stripColors(hue, active, attention, stripWeight(active, attention))
}

// StatusStripHoverColors are the colors of a control under the pointer. Its
// label takes the full hue: only the open panel has a full fill.
func (ts *TokenSet) StatusStripHoverColors(hue SemanticColor, active, attention bool) (fg, bg cell.Color) {
	weight := stripWeight(active, attention)
	if !active && !attention {
		weight = stripHover
	}
	return ts.stripColors(hue, active, true, weight)
}

func stripWeight(active, attention bool) float32 {
	switch {
	case active:
		return stripActive
	case attention:
		return stripAttention
	}
	return stripIdle
}

func (ts *TokenSet) stripColors(hue SemanticColor, active, attention bool, weight float32) (fg, bg cell.Color) {
	tone := ts.Color(hue)
	bg = ts.Color(ColorFrameBg).Blend(tone, weight)
	if active {
		// The open panel has the strongest quiet fill: the frame is nearer to the
		// fill of a selected row than the page is.
		bg = ts.TreeCursorBg()
		return legible(ts.Color(ColorFg), bg), bg
	}
	if !attention {
		bg = ts.Color(ColorFrameBg).Blend(ts.Color(ColorFg), weight)
		tone = ts.Color(ColorMuted)
	}
	return legible(tone, bg), bg
}

// legible keeps the hue of tone as a label on bg, as light or dark as reading
// it needs.
func legible(tone, bg cell.Color) cell.Color {
	ink := cell.ContrastInk(bg)
	for step := float32(0); step < 1; step += 0.2 {
		if fg := tone.Blend(ink, step); cell.ContrastRatio(fg, bg) >= 4.5 {
			return fg
		}
	}
	return ink
}

// StatusStripFillBeside keeps touching controls distinct even when fitting
// puts two equal hues next to one another.
func (ts *TokenSet) StatusStripFillBeside(hue SemanticColor, active, attention bool, previous cell.Color) cell.Color {
	_, fill := ts.StatusStripColors(hue, active, attention)
	if fill.Equal(previous) {
		if active {
			return fill.Blend(cell.ContrastInk(fill), 0.18)
		}
		if !attention {
			hue = ColorFg // two idle controls: one step of gray
		}
		return fill.Blend(ts.Color(hue), 0.05)
	}
	return fill
}
