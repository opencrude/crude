package tea

import (
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

func TestTerminalWidthProbeDetectsClusterRules(t *testing.T) {
	t.Cleanup(func() { ansi.SetTerminalWidthProfile(ansi.TerminalWidthProfile{}) })
	// CPR values from Kitty 0.50.0, Ghostty 1.3.1 and Alacritty.
	for _, tc := range []struct {
		name                  string
		widths                []int // x, ZWJ emoji, का, lone ा
		sum, loneZero, legacy bool
		hindi                 int
	}{
		{"kitty", []int{1, 2, 1, 0}, false, true, false, 2},
		{"ghostty", []int{1, 2, 2, 1}, true, false, false, 4},
		{"alacritty", []int{1, 4, 2, 1}, false, false, true, 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ansi.SetTerminalWidthProfile(ansi.TerminalWidthProfile{})
			probe := &terminalWidthProbe{row: 20, clusters: []string{"x", "🧑‍🌾", "का", "\u093e"}, measurements: make(map[string]int)}
			for _, width := range tc.widths {
				probe.accept(CursorPositionMsg{X: width, Y: 19})
			}
			profile, _ := probe.profile()
			if profile.ClusterSum != tc.sum || profile.LoneMarksZero != tc.loneZero || profile.LegacyGraphemeClusters != tc.legacy {
				t.Fatalf("profile = %+v", profile)
			}
			ansi.SetTerminalWidthProfile(profile)
			if got := ansi.GraphemeWidth.StringWidth("हिन्दी"); got != tc.hindi {
				t.Fatalf("हिन्दी = %d cells, the terminal draws %d", got, tc.hindi)
			}
			buf := uv.NewScreenBuffer(20, 1)
			buf.Method = ansi.GraphemeWidth
			uv.NewStyledString("हिन्दी|").Draw(buf, uv.Rect(0, 0, 20, 1))
			if cell := buf.CellAt(tc.hindi, 0); cell == nil || cell.Content != "|" {
				t.Fatalf("sentinel after हिन्दी not at measured column %d: %#v", tc.hindi, cell)
			}

		})
	}
	for _, cluster := range []string{"का", "\u093e"} {
		found := false
		for _, c := range defaultTerminalWidthProbeCorpus {
			found = found || c == cluster
		}
		if !found {
			t.Fatalf("calibration does not measure %q", cluster)
		}
	}
}
