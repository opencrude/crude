package chatprojection

import (
	"strings"
	"testing"
	"time"

	"crude/tui/theme"
)

func TestThoughtWorkRejectsOldSourceAndKeepsLatestGeometry(t *testing.T) {
	var work func()
	worker := &thoughtWork{submit: func(f func()) bool { work = f; return true }}
	first := thoughtRequest{id: "same", source: "**Old thought**", generation: 1, width: 80, theme: theme.DefaultDark()}
	worker.rows(first, -1)
	next := first
	next.generation++
	next.source = "**New thought**"
	next.width = 40
	if work == nil {
		t.Fatal("first request was not scheduled")
	}
	work()
	rows, pending := worker.rows(next, -1)
	if !pending || strings.Contains(strings.Join(rows.lines, "\n"), "Old thought") {
		t.Fatal("old source published into the replacement")
	}
	work()
	rows, pending = worker.rows(next, -1)
	if pending || !strings.Contains(strings.Join(rows.lines, "\n"), "New thought") {
		t.Fatal("latest work was not accepted")
	}
}

func TestThoughtWorkShowsPartialRowsWithoutStartingAnotherWriter(t *testing.T) {
	first := thoughtRequest{id: "thought", source: "first", generation: 1, width: 80, theme: theme.DefaultDark()}
	submissions := 0
	worker := &thoughtWork{busy: true, submit: func(func()) bool { submissions++; return true }}
	partial := messageLines{lines: []string{"First rendered row"}}
	worker.result.Store(&thoughtResult{request: first, rows: partial, more: true, continuing: true})
	rows, pending := worker.rows(first, 0)
	if !pending || len(rows.lines) != 1 || rows.lines[0] != partial.lines[0] || submissions != 0 {
		t.Fatal("partial rows were not visible while the worker still owned the cache")
	}
	next := first
	next.generation++
	next.source = "replacement"
	rows, _ = worker.rows(next, 0)
	if strings.Contains(strings.Join(rows.lines, "\n"), partial.lines[0]) || submissions != 0 {
		t.Fatal("a replacement adopted stale rows or started a concurrent writer")
	}
	worker.result.Store(&thoughtResult{request: first, rows: partial})
	worker.rows(next, 0)
	if submissions != 1 {
		t.Fatal("the replacement was not scheduled after the earlier worker finished")
	}
}

func TestThoughtWorkFinishesAnOpenBlockLargerThanTheInitialWindow(t *testing.T) {
	worker := &thoughtWork{}
	const end = "This part follows the initial parse window."
	req := thoughtRequest{id: "long", source: "```text\n" + strings.Repeat("a long line in one fence\n", 6000) + end + "\n```", generation: 1, width: 90, theme: theme.DefaultDark()}
	for range 8 {
		worker.render(req, 0)
		out := worker.result.Swap(nil)
		if !out.more {
			if !strings.Contains(strings.Join(out.rows.lines, "\n"), end) {
				t.Fatal("rendered block lost its tail")
			}
			return
		}
	}
	t.Fatal("renderer did not advance past the initial parse window")
}

// Every publication copies all rows of the thought, and each frame that adopts
// it copies them again. With a fixed slice a long thought needs more slices
// and longer copies, so its completion grows with the square of its length;
// on a slow or instrumented machine the copies outweigh the formatting. A
// slice therefore lasts at least thoughtAssemblyShare times the last copy.
func TestThoughtWorkSlicesOutlastTheirCopies(t *testing.T) {
	req := thoughtRequest{id: "long", source: heavyThought(200_000), generation: 1, width: 90, theme: theme.DefaultDark()}
	worker := &thoughtWork{}
	for !worker.prepared.valid || worker.body.parsedEnd < len(worker.prepared.text) {
		worker.render(req, time.Millisecond)
		worker.result.Swap(nil)
	}
	if !worker.body.pending() {
		t.Fatal("the thought finished before a slice could be measured")
	}
	const copied = 30 * time.Millisecond
	worker.body.assembly = copied
	began := time.Now()
	worker.render(req, time.Millisecond)
	if took := time.Since(began); worker.body.pending() && took < thoughtAssemblyShare*copied {
		t.Fatalf("after a %v copy, the slice lasted only %v", copied, took)
	}
	for worker.body.pending() {
		worker.render(req, time.Millisecond)
	}
	if got := strings.Join(worker.result.Swap(nil).rows.lines, "\n"); !strings.Contains(got, "Considering step 0") || worker.body.waiting != 0 {
		t.Fatal("the extended slices did not finish the whole thought")
	}
}
