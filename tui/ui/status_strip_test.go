package ui

import (
	"testing"

	"crude/tui/cell"
	"crude/tui/theme"
)

func TestStatusStripColorsReactToStateAndStayReadable(t *testing.T) {
	for _, th := range theme.AllPresets() {
		t.Run(th.Name, func(t *testing.T) {
			tokens := NewTokenSet(th)
			for _, hue := range []SemanticColor{ColorAccent, ColorAccent2, ColorDiffHunk, ColorSuccess, ColorWarning, ColorError} {
				_, idle := tokens.StatusStripColors(hue, false, false)
				_, attention := tokens.StatusStripColors(hue, false, true)
				_, active := tokens.StatusStripColors(hue, true, true)
				if idle.Equal(attention) || idle.Equal(active) || attention.Equal(active) || idle.Equal(tokens.Color(hue)) {
					t.Fatalf("hue %v has static full-strength colors", hue)
				}
				for _, state := range [][2]bool{{false, false}, {false, true}, {true, false}, {true, true}} {
					fg, bg := tokens.StatusStripColors(hue, state[0], state[1])
					if ratio := cell.ContrastRatio(fg, bg); ratio < 4.5 {
						t.Fatalf("hue %v state %v contrast %.2f < 4.5", hue, state, ratio)
					}
				}
			}
		})
	}
}

// The open panel has the fill of a selected row, whatever its hue. The pointer keeps a control's hue: it
// adds a little of the same color, never the fill of another state.
func TestStatusStripLightsOnlyTheOpenControl(t *testing.T) {
	for _, th := range theme.AllPresets() {
		tokens := NewTokenSet(th)
		bg := tokens.Color(ColorFrameBg)
		for _, hue := range []SemanticColor{ColorAccent, ColorAccent2, ColorSuccess, ColorWarning, ColorError, ColorStatusGit} {
			away := func(c cell.Color) int {
				d := func(a, b uint8) int { return max(int(a), int(b)) - min(int(a), int(b)) }
				return d(c.R, bg.R) + d(c.G, bg.G) + d(c.B, bg.B)
			}
			_, idle := tokens.StatusStripColors(hue, false, false)
			_, news := tokens.StatusStripColors(hue, false, true)
			_, open := tokens.StatusStripColors(hue, true, false)
			ink, hover := tokens.StatusStripHoverColors(hue, false, false)
			if open != tokens.Color(ColorSelection) || away(open) <= away(idle) || away(news) <= away(idle) {
				t.Errorf("%s hue %v: idle %d, news %d, open %d from the background", th.Name, hue, away(idle), away(news), away(open))
			}
			if away(hover) <= away(idle) || away(hover) > away(news) || hover.Equal(tokens.Color(ColorHover)) || cell.ContrastRatio(ink, hover) < 4.5 {
				t.Errorf("%s hue %v: hover %d beside idle %d and news %d", th.Name, hue, away(hover), away(idle), away(news))
			}
		}
	}
}
