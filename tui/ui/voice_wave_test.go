package ui

import (
	"testing"

	"crude/tui/cell"
	"crude/tui/surface"
)

// Silence is one flat line; sound uses the whole height and stays inside.
func TestVoiceWaveFollowsTheLevel(t *testing.T) {
	rows := func(level float64) map[int]int {
		buf := surface.NewCellBuffer(44, 7)
		VoiceWave{Level: level, Phase: 1, Ink: cell.NewTrueColor(255, 140, 60), Bg: cell.NewTrueColor(10, 14, 20)}.Paint(buf, Rect{X: 2, Y: 2, W: 40, H: 3})
		used := map[int]int{}
		for y := range 7 {
			for x := range 44 {
				if c := buf.Get(x, y).Char; c > 0x2800 && c <= 0x28ff {
					used[y]++
					if x < 2 || x >= 42 {
						t.Errorf("level %v paints outside at %d,%d", level, x, y)
					}
				}
			}
		}
		return used
	}
	if quiet := rows(0); len(quiet) != 1 || quiet[3] != 40 {
		t.Errorf("silence paints rows %v, want one whole line in the middle", quiet)
	}
	if loud := rows(1); loud[2] == 0 || loud[3] == 0 || loud[4] == 0 || len(loud) != 3 {
		t.Errorf("full sound paints rows %v, want 2 to 4", loud)
	}
}
