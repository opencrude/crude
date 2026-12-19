package markdownlive

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/editor"
	"crude/tui/surface"
	"crude/tui/ui"
)

// countingPictures draws math like fakePictures and records each drawing.
// With hold set, every drawing waits until hold is closed.
type countingPictures struct {
	fakePictures
	hold  chan struct{}
	mu    sync.Mutex
	drawn []string
}

func (c *countingPictures) Math(ctx context.Context, tex string, display bool, cols, rows int) (*ui.Picture, int, error) {
	if c.hold != nil {
		select {
		case <-c.hold:
		case <-ctx.Done():
			return nil, 0, ctx.Err()
		}
	}
	c.mu.Lock()
	c.drawn = append(c.drawn, strings.TrimSpace(tex))
	c.mu.Unlock()
	return c.fakePictures.Math(ctx, tex, display, cols, rows)
}

func (c *countingPictures) sources() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.drawn)
}

// typeRune types r at *at, as a keystroke in the editor does.
func typeRune(t *testing.T, ed *editor.Editor, at *int, r rune) {
	t.Helper()
	if err := ed.ReplaceSource(*at, *at, string(r), *at+1); err != nil {
		t.Fatal(err)
	}
	*at++
}

// shownDrawing returns the picture the layout shows for the math block,
// and whether any row still waits with a loading animation.
func shownDrawing(v *View) (*ui.Picture, bool) {
	screen(v)
	var pic *ui.Picture
	loading := false
	for _, l := range v.layouts {
		if l == nil {
			continue
		}
		for _, r := range l.rows {
			for _, c := range r.cells {
				if c.pic != nil && c.pic.Cols == 8 {
					pic = c.pic
				}
				loading = loading || c.loading
			}
		}
	}
	return pic, loading
}

// Typing in a formula keeps its last drawing in place, without a loading
// block, until the new drawing is ready. Each keystroke once replaced the
// drawing with an animated placeholder of another size.
func TestTypingInADrawingKeepsItsLastPicture(t *testing.T) {
	const src = "Intro\n\n$$\nx^2\n$$\n\nend\n"
	v, ed := testView(t, src, 40, 20)
	defer v.Close()
	msgs := make(chan tea.Msg, 64)
	v.pics.deliver = func(m tea.Msg) { msgs <- m }
	v.SetPictures(&countingPictures{graphics: true})
	ed.PlaceCaret(len(src), false)
	settle(t, v, msgs)
	first, _ := shownDrawing(v)
	if first == nil {
		t.Fatal("the formula did not draw")
	}
	at := strings.Index(src, "x^2") + 3
	ed.PlaceCaret(at, false)
	for _, r := range "+1" {
		typeRune(t, ed, &at, r)
		pic, loading := shownDrawing(v)
		buf := surface.NewCellBuffer(40, 20)
		v.Paint(buf, 0, 0, ui.PaintContext{Focused: true})
		if pic != first || loading || v.NeedsFrame() {
			t.Fatalf("typing %q replaced the drawing (same=%v loading=%v animating=%v)", r, pic == first, loading, v.NeedsFrame())
		}
	}
	settle(t, v, msgs)
	if pic, loading := shownDrawing(v); pic == nil || pic == first || loading {
		t.Fatal("the new drawing did not replace the last one")
	}
}

// Fast typing draws the newest source, not every keystroke on the way.
func TestFastTypingDrawsOnlyTheNewestSource(t *testing.T) {
	const src = "$$\nx\n$$\n\nend\n"
	v, ed := testView(t, src, 40, 20)
	defer v.Close()
	msgs := make(chan tea.Msg, 256)
	v.pics.deliver = func(m tea.Msg) { msgs <- m }
	pics := &countingPictures{graphics: true}
	v.SetPictures(pics)
	ed.PlaceCaret(len(src), false)
	settle(t, v, msgs)
	pics.hold = make(chan struct{})
	at := strings.Index(src, "x") + 1
	ed.PlaceCaret(at, false)
	const typed = "+abcdefghij"
	for _, r := range typed {
		typeRune(t, ed, &at, r)
		screen(v)
	}
	close(pics.hold)
	settle(t, v, msgs)
	// The first workers took the first keystrokes; everything queued
	// behind them gave way to the newest source.
	drawn := pics.sources()
	if len(drawn) > 1+maxPictureWorkers+1 || !slices.Contains(drawn, "x"+typed) {
		t.Fatalf("drew %d sources for %d keystrokes: %q", len(drawn)-1, len(typed), drawn)
	}
	if pic, loading := shownDrawing(v); pic == nil || loading || v.layout(v.top.block).pending {
		t.Fatal("the newest drawing is not shown")
	}
}

// A formula that fails while it is typed keeps its last drawing. The error
// shows once typing pauses.
func TestUnfinishedFormulaWaitsForAPauseBeforeItsError(t *testing.T) {
	const src = "$$\nx\n$$\n\nend\n"
	v, ed := testView(t, src, 40, 20)
	defer v.Close()
	msgs := make(chan tea.Msg, 64)
	v.pics.deliver = func(m tea.Msg) { msgs <- m }
	v.SetPictures(&countingPictures{graphics: true})
	ed.PlaceCaret(len(src), false)
	settle(t, v, msgs)
	at := strings.Index(src, "x") + 1
	ed.PlaceCaret(at, false)
	for _, r := range `\bad` {
		typeRune(t, ed, &at, r)
		screen(v)
	}
	deadline := time.After(errorSettle / 2)
wait:
	for {
		select {
		case m := <-msgs:
			v.Apply(m.(PictureMsg))
		case <-deadline:
			break wait
		}
	}
	if pic, loading := shownDrawing(v); pic == nil || loading || strings.Contains(strings.Join(screen(v), "\n"), "ndefined control") {
		t.Fatalf("the error replaced the drawing while typing:\n%s", strings.Join(screen(v), "\n"))
	}
	settle(t, v, msgs)
	if text := strings.Join(screen(v), "\n"); !strings.Contains(text, "Undefined control sequence") {
		t.Fatalf("the error did not show after the pause:\n%s", text)
	}
}
