package ui

import "crude/tui/cell"

// The strip has three weights of one hue. An idle control is a trace of it with
// greyed ink, a control with news shows the hue in its ink, and only the open
// panel is filled with it. The step to the open panel is far larger than the
// one between the others, so one look finds it in every theme.
const (
	stripIdle      = 0.07
	stripAttention = 0.14
	stripActive    = 1
	// stripHover is what the pointer adds: a little of the control's own hue.
	// It stays below the weight of news, so it never reads as another state.
	stripHover = 0.05
)

// StatusStripColors are the ink and fill of a control in the status strip.
func (ts *TokenSet) StatusStripColors(hue SemanticColor, active, attention bool) (fg, bg cell.Color) {
	return ts.stripColors(hue, active, attention, stripWeight(active, attention))
}

// StatusStripHoverColors are the colors of a control under the pointer. Its
// label takes the full hue: only the open panel has a full fill.
func (ts *TokenSet) StatusStripHoverColors(hue SemanticColor, active, attention bool) (fg, bg cell.Color) {
	return ts.stripColors(hue, active, true, stripWeight(active, attention)+stripHover)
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
	bg = ts.Color(ColorBg).Blend(tone, weight)
	if active {
		return cell.ContrastInk(bg), bg
	}
	if !attention {
		tone = ts.Color(ColorMuted).Blend(tone, 0.3)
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
		return fill.Blend(ts.Color(hue), 0.14)
	}
	return fill
}
