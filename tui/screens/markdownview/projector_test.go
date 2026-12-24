package markdownview

import (
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
)

func TestProjectorKeepsNewestDuringDelivery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ready := make(chan uint64, 32)
		release := make(chan struct{})
		p := NewProjector(func(msg tea.Msg) {
			ready <- msg.(RenderedMsg).doc.Revision
			<-release
		})
		defer p.Close()
		for i := range uint64(24) {
			p.Request(Request{Text: "changed", Revision: i + 1, Width: 80, Pictures: &heldDrawing{}})
			synctest.Wait()
		}
		n := len(ready)
		close(release)
		synctest.Wait()
		if n != 1 || len(ready) != 2 || <-ready != 1 || <-ready != 24 {
			t.Fatalf("%d SVG deliveries stalled; want only the first, followed by the last revision", n)
		}
	})
}

type heldDrawing struct {
	Pictures
	started, release chan struct{}
}

func (d *heldDrawing) Draw(src []byte, _, _ int) (Drawing, error) {
	if string(src) == "first" {
		close(d.started)
		<-d.release
	}
	return Drawing{Width: len(src), Height: 1}, nil
}

// A burst of SVG edits queues only the newest one behind the running draw.
func TestProjectorKeepsNewestDrawing(t *testing.T) {
	got := make(chan RenderedMsg, 16)
	p := NewProjector(func(msg tea.Msg) { got <- msg.(RenderedMsg) })
	defer p.Close()
	d := &heldDrawing{started: make(chan struct{}), release: make(chan struct{})}
	p.Request(Request{Text: "first", Revision: 1, Width: 80, Pictures: d})
	<-d.started
	for revision := uint64(2); revision <= 7; revision++ {
		p.Request(Request{Text: "changed", Revision: revision, Width: 80, Pictures: d})
	}
	close(d.release)
	for _, rev := range []uint64{1, 7} {
		select {
		case msg := <-got:
			if msg.doc.Revision != rev {
				t.Fatalf("got drawing %d, want %d", msg.doc.Revision, rev)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("no drawing arrived")
		}
	}
	p.Close()
	if p.Request(Request{Text: "closed"}) != 0 {
		t.Fatal("closed projector accepted work")
	}
}
