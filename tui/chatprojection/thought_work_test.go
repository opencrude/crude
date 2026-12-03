package chatprojection

import (
	"strings"
	"testing"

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
