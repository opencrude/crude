package perfdash

import "testing"

func TestChartFooterDropsWholeFacts(t *testing.T) {
	const footer = "界 · 2 ms · 7 calls"
	for width, want := range map[int]string{19: footer, 18: "界 · 2 ms", 9: "界 · 2 ms", 8: "界", 2: "界"} {
		if got := fitParts(footer, width); got != want {
			t.Errorf("%d columns show %q, want %q", width, got, want)
		}
	}
}
