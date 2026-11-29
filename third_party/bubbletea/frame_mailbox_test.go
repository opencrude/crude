package tea

import (
	"io"
	"testing"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
)

// Hold the writer's actual input, not an output pipe. Previously grid
// consumption shared the mutable producer buffer and its lock. A consumer
// that has not finished must neither block new handoffs nor see them mutate
// its detached cells. The newest complete publication must then reach output.
func TestFrameMailboxKeepsBusyConsumerIndependent(t *testing.T) {
	r := newCursedRenderer(io.Discard, nil, 80, 24)
	src := uv.NewScreenBuffer(80, 24)
	src.SetCell(0, 0, &uv.Cell{Content: "A", Width: 1})
	view := NewViewFromSurface(src)
	view.AltScreen = true
	r.render(view)
	held, _ := r.takeFrame()
	produced := make(chan struct{})
	go func() {
		defer close(produced)
		for i := range 100 {
			src.SetCell(0, 0, &uv.Cell{Content: string(rune('a' + i%26)), Width: 1})
			r.render(view)
		}
	}()
	select {
	case <-produced:
	case <-time.After(5 * time.Second):
		t.Fatal("producer waited for the consumer to release its frame")
	}
	if got := held.buffer.CellAt(0, 0).Content; got != "A" {
		t.Fatalf("busy consumer's frame was overwritten: %q", got)
	}
	if err := r.flush(false); err != nil {
		t.Fatal(err)
	}
	if got := r.cellbuf.CellAt(0, 0).Content; got != "v" {
		t.Fatalf("latest publication was lost: %q", got)
	}
}

func TestFrameMailboxRetainsEveryChangedRowAcrossConflation(t *testing.T) {
	r := newCursedRenderer(io.Discard, nil, 80, 24)
	src := &movingRow{generationSurface: generationSurface{Buffer: uv.NewBuffer(80, 24), generation: 1}}
	view := NewViewFromSurface(src)
	view.AltScreen = true
	for round := range 12 {
		for y := range 24 {
			src.generation++
			src.y = y
			src.SetCell(0, y, &uv.Cell{Content: string(rune('a' + round)), Width: 1})
			r.render(view)
			if (round+y)%7 == 0 {
				if err := r.flush(false); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := r.flush(false); err != nil {
			t.Fatal(err)
		}
		for y := range 24 {
			if got := r.cellbuf.CellAt(0, y).Content; got != string(rune('a'+round)) {
				t.Fatalf("round %d row %d lost its delta: %q", round, y, got)
			}
		}
	}
}

func TestFrameMailboxWarmCyclesAllocateNothing(t *testing.T) {
	r := newCursedRenderer(io.Discard, nil, 80, 24)
	src := &deltaSurface{generationSurface: generationSurface{Buffer: uv.NewBuffer(80, 24), generation: 1}}
	view := NewViewFromSurface(src)
	view.AltScreen = true
	step := func() {
		src.generation++
		src.held = src.held[:0]
		src.SetCell(0, 0, &uv.Cell{Content: []string{"x", "y"}[src.generation%2], Width: 1})
		r.render(view)
		r.drawFrame(false)
	}
	for range 6 {
		step()
	}
	if count := testing.AllocsPerRun(100, step); count != 0 {
		t.Fatalf("warm mailbox allocated %g objects per frame", count)
	}
}

func TestFrameMailboxConcurrentConflationAndResize(t *testing.T) {
	r := newCursedRenderer(io.Discard, nil, 80, 24)
	src := uv.NewScreenBuffer(80, 24)
	view := NewViewFromSurface(src)
	view.AltScreen = true
	r.render(view)
	started, finished := make(chan struct{}), make(chan struct{})
	result := make(chan error, 1)
	go func() {
		close(started)
		for {
			if err := r.flush(false); err != nil {
				result <- err
				return
			}
			select {
			case <-finished:
				result <- r.flush(false)
				return
			default:
			}
		}
	}()
	<-started
	for i := range 400 {
		width, height := 80+i%3, 24+i%2
		src.Resize(width, height)
		src.Clear()
		src.SetCell(width-1, height-1, &uv.Cell{Content: "Z", Width: 1})
		r.resize(width, height)
		r.render(view)
	}
	close(finished)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	assertDirectGrid(t, r.cellbuf, src)
}
