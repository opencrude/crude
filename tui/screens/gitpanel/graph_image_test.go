package gitpanel

import (
	"fmt"
	"strings"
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

// A wide merge can exceed both the graph's lane limit and the visible rows.
// Every clipped window must retain its commit, track and readable subject.
func TestCrowdedHistoryGraphRetainsEachCommit(t *testing.T) {
	var branches []string
	for i := range 32 {
		branches = append(branches, fmt.Sprintf("side-%02d", i))
	}
	entries := []gitrepo.LogEntry{{Hash: "tip", Subject: "Merge", Parents: branches}}
	for _, name := range branches {
		entries = append(entries, gitrepo.LogEntry{Hash: name, Subject: name, Parents: []string{"base"}, Tracking: "incoming", Refs: []string{"origin/" + strings.Repeat("long-", 20) + name}})
	}
	entries = append(entries, gitrepo.LogEntry{Hash: "base", Subject: "Base"})
	g := PrepareHistoryGraph(entries)
	panel := New(nil)
	panel.SetSnapshot(snapshot())
	panel.SetMode(ModeHistory)
	panel.SetLog(entries, g, "Current branch", false)
	host, _ := mount(t, panel, 150, 18)
	for _, width := range []int{150, 63, 45, 115} {
		host.Resize(width, 18)
		host.Layout()
		panel.history.Scroll().ScrollTo(23)
		text := repaint(host, width, 18)
		if !strings.Contains(text, "side-23") {
			t.Fatalf("width %d lost visible subject:\n%s", width, text)
		}
	}
	for _, entry := range entries {
		node := g.nodes[entry.Hash]
		first := max(0, node.lane-graphMaxLanes+1)
		paths := g.paths(node, first, graphMaxLanes)
		if paths[node.lane-first]&graphDot == 0 {
			t.Fatal(entry.Hash)
		}
		tile := GraphRow{Graphics: ui.ImageGraphics{CellWidth: 9, CellHeight: 19}, Paths: paths, First: first % len(graphPalette)}
		img, err := tile.Draw(t.Context())
		if err != nil || img.Bounds().Dx() != 18*graphMaxLanes {
			t.Fatalf("%s: %v", entry.Hash, err)
		}
	}
}
