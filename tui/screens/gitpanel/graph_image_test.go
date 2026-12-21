package gitpanel

import (
	"testing"

	"crude/tui/ui"
	"crude/workspace/gitrepo"
)

func TestGraphRasterConnectsOnlyLoadedParents(t *testing.T) {
	row := func(hash string, parents ...string) gitrepo.LogEntry {
		return gitrepo.LogEntry{Hash: hash, Parents: parents}
	}
	entries := []gitrepo.LogEntry{row("merge", "main", "side"), row("main", "base"), row("side", "base"), row("base")}
	graph := PrepareHistoryGraph(entries)
	for i, e := range entries {
		n := graph.nodes[e.Hash]
		r := GraphRow{Graphics: ui.ImageGraphics{CellWidth: 10, CellHeight: 20}, Paths: graph.paths(n, 0, 2)}
		pixels, err := r.Draw(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range []int{9, 29} {
			if (pixels.NRGBAAt(x, 0).A > 100) != (i != 0) || (pixels.NRGBAAt(x, 19).A > 100) != (i != 3) {
				t.Fatalf("broken vertical lane at %s, x=%d", e.Hash, x)
			}
		}
		if (pixels.NRGBAAt(19, 9).A > 100) != (i == 0 || i == 3) {
			t.Fatalf("wrong branch join at %s", e.Hash)
		}
	}
}
