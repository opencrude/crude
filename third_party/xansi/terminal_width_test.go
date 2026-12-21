package ansi

import "testing"

func TestPictographPresentationWidths(t *testing.T) {
	SetTerminalWidthProfile(TerminalWidthProfile{})
	t.Cleanup(func() { SetTerminalWidthProfile(TerminalWidthProfile{}) })
	for _, tc := range []struct {
		cluster string
		width   int
	}{
		{"🛡", 1}, {"🛡︎", 1}, {"🛡️", 2}, {"🛠", 1}, {"🛠️", 2},
		{"🖥", 1}, {"🗺", 1}, {"🂡", 1}, {"🀄", 2}, {"⏱", 1},
		{"🕵", 1}, {"🕵🏽", 2}, {"🧑‍💻", 2}, {"🛫", 2}, {"🠶", 1},
	} {
		s := tc.cluster + "X"
		got, w := FirstGraphemeCluster(s, GraphemeWidth)
		b, bw := FirstGraphemeCluster([]byte(s), GraphemeWidth)
		if got != tc.cluster || string(b) != tc.cluster || w != tc.width || bw != tc.width || StringWidth(s) != tc.width+1 {
			t.Errorf("%q: string %q/%d, bytes %q/%d, line %d; want %d cells before X", tc.cluster, got, w, b, bw, StringWidth(s), tc.width)
		}
	}
	SetTerminalWidthProfile(TerminalWidthProfile{Exact: map[string]int{"🛡": 2, "🛡️": 1}})
	if StringWidth("🛡") != 2 || StringWidth("🛡️") != 1 {
		t.Fatal("exact terminal measurements must take precedence over presentation defaults")
	}
}

// Cursor reports from Kitty 0.50.0, Ghostty 1.3.1 and Alacritty, measured by
// printing each grapheme at column 1. Alacritty takes the legacy rule because
// it reports four cells for a ZWJ emoji.
var measuredClusterWidths = []struct {
	cluster                   string
	kitty, ghostty, alacritty int
}{
	{"हि", 1, 2, 2},
	{"न्दी", 1, 2, 3},
	{"क्ष", 1, 2, 2},
	{"বাং", 1, 2, 3},
	{"ខ្មែ", 1, 2, 3},
	{"மி", 1, 2, 2},
	{"ളം", 1, 2, 2},
	{"සිං", 1, 2, 2},
	{"မြ", 1, 2, 2},
	{"ာ", 0, 1, 1},
	{"स्कृ", 1, 2, 2},
	{"ने", 1, 1, 1},
	{"e\u0301", 1, 1, 1},
	{"Z\u0335\u0321\u0322", 1, 1, 1},
	{"⚠️", 2, 2, 1},
	{"中", 2, 2, 2},
}

func TestClusterRulesMatchMeasuredTerminals(t *testing.T) {
	t.Cleanup(func() { SetTerminalWidthProfile(TerminalWidthProfile{}) })
	for _, terminal := range []struct {
		name    string
		profile TerminalWidthProfile
		width   func(int, int, int) int
	}{
		{"kitty", TerminalWidthProfile{LoneMarksZero: true}, func(k, _, _ int) int { return k }},
		{"ghostty", TerminalWidthProfile{ClusterSum: true}, func(_, g, _ int) int { return g }},
		{"alacritty", TerminalWidthProfile{LegacyGraphemeClusters: true}, func(_, _, a int) int { return a }},
	} {
		SetTerminalWidthProfile(terminal.profile)
		for _, sample := range measuredClusterWidths {
			want := terminal.width(sample.kitty, sample.ghostty, sample.alacritty)
			if got := GraphemeWidth.StringWidth(sample.cluster); got != want {
				t.Errorf("%s: width of %q = %d, the terminal measured %d", terminal.name, sample.cluster, got, want)
			}
		}
	}
	// Whole words: the Hindi word that shifted a line in Ghostty.
	SetTerminalWidthProfile(TerminalWidthProfile{ClusterSum: true})
	if got := GraphemeWidth.StringWidth("हिन्दी, 中文"); got != 4+2+4 {
		t.Fatalf("Ghostty line width = %d, want 10", got)
	}
}
