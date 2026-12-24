package markdownlive

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/ui"
)

func TestLiveMissesAndSettlingErrorsStayBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		msgs := make(chan tea.Msg, 1)
		p := newPictureCache(func(m tea.Msg) { msgs <- m })
		defer p.close()
		p.setSource(fakePictures{graphics: true})
		for i := range maxPictureEntries * 2 {
			r := pictureRequest{kind: kindImage, source: "missing.png", maxCols: i + 1}
			if !p.lookup(r).pending || !p.apply((<-msgs).(PictureMsg)) || p.lookup(r).pending {
				t.Fatal("a missing photo did not settle on its description")
			}
		}
		if len(p.entries) > maxPictureEntries {
			t.Fatal("missing photos bypassed eviction")
		}
		var blocked atomic.Int32
		p.deliver = func(msg tea.Msg) {
			blocked.Add(1)
			<-msg.(PictureMsg).Context().Done()
			blocked.Add(-1)
		}
		for i := range maxPictureEntries * 2 {
			p.lookup(pictureRequest{kind: kindMath, source: `\bad`, editing: true, maxCols: i + 1})
		}
		synctest.Wait()
		time.Sleep(errorSettle)
		synctest.Wait()
		if n := int(blocked.Load()); n == 0 || n > maxPictureEntries/3 || n != p.inline.pending {
			t.Fatalf("%d delayed errors blocked with %d jobs outstanding", n, p.inline.pending)
		}
		p.close()
		synctest.Wait()
		if blocked.Load() != 0 || p.inline.pending != 0 {
			t.Fatal("a stopped document retained delayed errors")
		}
	})
}

// fakePictures draws every picture as a blank picture of a fixed size.
type fakePictures struct{ graphics bool }

func (f fakePictures) Graphics() ui.ImageGraphics {
	if !f.graphics {
		return ui.ImageGraphics{Protocol: tea.ImageNone}
	}
	return ui.ImageGraphics{Protocol: tea.ImageKitty, CellWidth: 10, CellHeight: 20}
}

func (fakePictures) Image(_ context.Context, dest string, maxCols, _ int) (*ui.Picture, error) {
	if dest == "missing.png" {
		return nil, errors.New("no such file")
	}
	return ui.NewPicture(min(6, maxCols), 3, nil, nil), nil
}

func (fakePictures) Math(_ context.Context, tex string, display bool, _, _ int) (*ui.Picture, int, error) {
	if strings.Contains(tex, `\bad`) {
		return nil, 0, errors.New("undefined control sequence \\bad")
	}
	if display {
		return ui.NewPicture(8, 3, nil, nil), 1, nil
	}
	return ui.NewPicture(3, 2, nil, nil), 1, nil
}

func (fakePictures) Mermaid(_ context.Context, _ string, maxCols, _ int) (*ui.Picture, error) {
	return ui.NewPicture(min(12, maxCols), 5, nil, nil), nil
}

// Typst fails on #bad, and on a part that uses x without the rule that
// defines it.
func (fakePictures) Typst(_ context.Context, source, preamble string, display bool, maxCols, _ int) (*ui.Picture, int, error) {
	switch {
	case strings.Contains(source, "#bad"):
		return nil, 0, errors.New("unknown variable: bad")
	case strings.Contains(source, "x") && !strings.Contains(preamble, "#let x"):
		return nil, 0, errors.New("unknown variable: x")
	case display:
		return ui.NewPicture(min(10, maxCols), 4, nil, nil), 0, nil
	}
	return ui.NewPicture(4, 1, nil, nil), 0, nil
}

type heldPictures struct {
	fakePictures
	started chan struct{}
	release chan struct{}
}

func (h *heldPictures) Image(ctx context.Context, dest string, cols, rows int) (*ui.Picture, error) {
	h.started <- struct{}{}
	<-h.release
	return h.fakePictures.Image(ctx, dest, cols, rows)
}

// Neither the live tab nor a read-only reply may queue inline math behind
// two large pictures and a third waiting to enter the workspace cache.
func TestInlineMathWhilePicturesBlocked(t *testing.T) {
	for _, reader := range []bool{false, true} {
		t.Run(map[bool]string{true: "reply", false: "file"}[reader], func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				src := &heldPictures{graphics: true, started: make(chan struct{}, 4), release: make(chan struct{})}
				defer close(src.release)
				var lookup func(pictureRequest) pictureResult
				msgs := make(chan tea.Msg, 8)
				var live *pictureCache
				if reader {
					r := NewReadPictures(src, "", false, nil)
					defer r.Close()
					lookup = func(req pictureRequest) pictureResult { return r.measure(req, nil) }
				} else {
					live = newPictureCache(func(m tea.Msg) { msgs <- m })
					live.setSource(src)
					defer live.close()
					lookup = live.lookup
				}
				for i := range maxPictureWorkers {
					lookup(pictureRequest{source: fmt.Sprintf("%d.png", i), maxCols: 20})
				}
				synctest.Wait()
				req := pictureRequest{kind: kindMath, source: "x^2", maxCols: 20}
				lookup(req)
				synctest.Wait()
				if live != nil && len(msgs) != 0 {
					live.apply((<-msgs).(PictureMsg))
				}
				if got := lookup(req); got.picture == nil || got.baseline != 1 {
					t.Fatal("an unrelated picture stalled inline math")
				}
			})
		})
	}
}

func TestPictureArrivalOnlyReflowsItsParagraph(t *testing.T) {
	v, _ := testView(t, "Start\n\nOne $a$.\n\nTwo $b$.\n\nThree $c$.", 64, 18)
	defer v.Close()
	msgs := make(chan tea.Msg, 8)
	v.pics.deliver = func(m tea.Msg) { msgs <- m }
	v.SetPictures(fakePictures{graphics: true})
	first := strings.Join(screen(v), "\n")
	if !v.PicturesPending() || v.NeedsFrame() || strings.Contains(first, "▒") {
		t.Fatalf("expected static inline text while waiting: %q", first)
	}
	before := append([]*blockLayout(nil), v.layouts...)
	v.Apply((<-msgs).(PictureMsg))
	partial := strings.Join(screen(v), "\n")
	changed, pending := 0, 0
	for i, l := range before {
		if l != nil && l.pending {
			if l != v.layouts[i] {
				changed++
			}
			if v.layouts[i].pending {
				pending++
			}
		}
	}
	if changed != 1 || pending != 2 || !v.PicturesPending() || v.NeedsFrame() || strings.Contains(partial, "▒") {
		t.Fatalf("one arrival changed %d paragraphs, %d still pending, animated=%v: %q", changed, pending, v.NeedsFrame(), partial)
	}
	settle(t, v, msgs)
	last := strings.Join(screen(v), "\n")
	if v.PicturesPending() || v.NeedsFrame() || strings.Count(last, "▀▀▀") != 6 {
		t.Fatalf("expected three completed two-row formulas: %q", last)
	}
}

func TestInlineFormulaSurvivesResize(t *testing.T) {
	for _, syntax := range []Syntax{Markdown, Typst} {
		v, _ := testView(t, "Start\n\nA value $a^2$ here.", 90, 12)
		defer v.Close()
		msgs := make(chan tea.Msg, 8)
		v.pics.deliver = func(m tea.Msg) { msgs <- m }
		v.SetSyntax(syntax, "")
		v.SetPictures(fakePictures{graphics: true})
		settle(t, v, msgs)
		picture := func() *ui.Picture {
			screen(v)
			for _, row := range v.rows(1) {
				for _, c := range row.cells {
					if c.pic != nil {
						return c.pic
					}
				}
			}
			return nil
		}
		first := picture()
		for _, cols := range []int{44, 104} {
			v.Layout(ui.LayoutContext{}, ui.Rect{W: cols, H: 10})
			if first == nil || picture() != first || v.PicturesPending() || v.NeedsFrame() {
				t.Fatalf("width %d restarted an inline formula that still fits", cols)
			}
		}
	}
}

func TestInlineFormulaRefitsWhenTooWide(t *testing.T) {
	for _, kind := range []pictureKind{kindMath, kindTypst} {
		c := layoutCtx{graphics: true, pics: func(r pictureRequest) pictureResult {
			return pictureResult{picture: ui.NewPicture(min(r.maxCols, 48), 2, nil, nil), baseline: 1}
		}}
		got := c.picture(pictureRequest{kind: kind, maxCols: 18})
		if got.picture.Cols != 18 || got.baseline != 1 {
			t.Fatal("a wide formula overflowed the narrow paragraph or lost its baseline")
		}
	}
}

// Include real completion, caret anchoring, reflow and paint, but not the
// compiler. Deliver results one at a time to expose quadratic invalidation.
func BenchmarkInlineArrivals(b *testing.B) {
	var text strings.Builder
	for i := range 12 {
		fmt.Fprintf(&text, "Case %d: $x_%d$ and $y_%d$ give $z_%d$ and $p_%d$.\n\n", i, i, i, i, i)
	}
	v, _ := testView(b, text.String(), 110, 40)
	defer v.Close()
	buf := surface.NewCellBuffer(110, 40)
	msgs := make(chan tea.Msg, 64)
	v.pics.deliver = func(m tea.Msg) { msgs <- m }
	b.ReportAllocs()
	for b.Loop() {
		v.SetPictures(&fakePictures{graphics: true})
		v.Paint(buf, 0, 0, ui.PaintContext{})
		for range 48 {
			v.Apply((<-msgs).(PictureMsg))
			v.Paint(buf, 0, 0, ui.PaintContext{})
		}
		if v.PicturesPending() {
			b.Fatal("not all formulas were drawn")
		}
	}
}

func TestLivePictureChangeWithAllWorkersBusy(t *testing.T) {
	msgs := make(chan tea.Msg, maxPictureWorkers+1)
	p := newPictureCache(func(m tea.Msg) { msgs <- m })
	defer p.close()
	old := &heldPictures{started: make(chan struct{}, maxPictureWorkers), release: make(chan struct{})}
	p.setSource(old)
	for i := range maxPictureWorkers {
		p.lookup(pictureRequest{source: "old", maxCols: i + 1})
		<-old.started
	}
	p.setSource(fakePictures{})
	req := pictureRequest{source: "new", maxCols: 10}
	p.lookup(req)
	close(old.release)
	select {
	case msg := <-msgs:
		if !p.apply(msg.(PictureMsg)) || p.lookup(req).picture == nil {
			t.Fatal("the new picture did not replace the cancelled work")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the new picture was stranded behind cancelled work")
	}
}

// settle applies pictures as workers finish them.
func settle(t *testing.T, v *View, msgs chan tea.Msg) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		screen(v)
		if !v.layout(v.top.block).pending && !anyPending(v) {
			return
		}
		select {
		case m := <-msgs:
			v.Apply(m.(PictureMsg))
		case <-deadline:
			t.Fatal("pictures never arrived")
		}
	}
}

func anyPending(v *View) bool {
	for _, l := range v.layouts {
		if l != nil && l.pending && l.picVersion == v.pics.version {
			return true
		}
	}
	return false
}

func TestLivePictures(t *testing.T) {
	src := "Energy $E=mc^2$ here.\n\n```mermaid\ngraph TD; A-->B\n```\n\n![logo](logo.png)\n\n![gone](missing.png)\n\n$$\n\\bad\n$$\n\nend\n"
	v, ed := testView(t, src, 40, 40)
	msgs := make(chan tea.Msg, 64)
	v.pics.deliver = func(m tea.Msg) { msgs <- m }
	v.SetPictures(fakePictures{graphics: true})
	ed.PlaceCaret(len(src), false)
	settle(t, v, msgs)
	pics := 0
	for i := range v.blocks() {
		for _, r := range v.rows(i) {
			for _, c := range r.cells {
				if c.pic != nil && c.picRow == 0 {
					pics++
				}
			}
		}
	}
	if pics != 3 {
		t.Fatalf("inline math, the diagram and one image are pictures: %d", pics)
	}
	text := strings.Join(screen(v), "\n")
	if !strings.Contains(text, "gone") {
		t.Errorf("an image that cannot be read keeps its description:\n%s", text)
	}
	if !strings.Contains(text, "Undefined control sequence") {
		t.Errorf("a math error shows:\n%s", text)
	}
	// With the caret in the diagram its source shows above the picture.
	ed.PlaceCaret(strings.Index(src, "graph"), false)
	text = strings.Join(screen(v), "\n")
	if !strings.Contains(text, "graph TD; A-->B") {
		t.Errorf("the diagram's source shows while the caret is in it:\n%s", text)
	}
}

func TestLiveMathTextWithoutGraphics(t *testing.T) {
	src := "Area $\\pi r^2$ here.\n"
	v, ed := testView(t, src, 40, 10)
	v.SetPictures(fakePictures{})
	ed.PlaceCaret(len(src), false)
	if text := strings.Join(screen(v), "\n"); !strings.Contains(text, "Area πr² here.") {
		t.Fatalf("math as text where the terminal has no pictures:\n%s", text)
	}
}

func TestLiveTypst(t *testing.T) {
	src := "#let x = 2\n\n= Title\n\nSum $x + 1$ and #box[x] here.\n\n$ x^2 $\n\n#figure(rect[x])\n\n#bad\n\nend\n"
	v, ed := testView(t, src, 40, 40)
	v.SetSyntax(Typst, "")
	msgs := make(chan tea.Msg, 64)
	v.pics.deliver = func(m tea.Msg) { msgs <- m }
	v.SetPictures(fakePictures{graphics: true})
	ed.PlaceCaret(len(src), false)
	settle(t, v, msgs)
	pics := 0
	for i := range v.blocks() {
		for _, r := range v.rows(i) {
			for _, c := range r.cells {
				if c.pic != nil && c.picRow == 0 {
					pics++
				}
			}
		}
	}
	if pics != 4 {
		t.Fatalf("the inline equation, the box, the block equation and the figure are pictures: %d", pics)
	}
	text := strings.Join(screen(v), "\n")
	for _, want := range []string{"#let x = 2", "Title", "Unknown variable: bad", "end"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "Unknown variable: x") {
		t.Errorf("every part draws after the let rule:\n%s", text)
	}
	if strings.Contains(text, "= Title") {
		t.Errorf("the heading markup hides away from the caret:\n%s", text)
	}
}

func TestTypstRawExamplesAreNotPictures(t *testing.T) {
	src := "```typst\n#rect[copy me]\n```\n\n```mermaid\ngraph TD; A-->B\n```\n\n```math\nx^2\n```\n"
	v, _ := testView(t, src, 60, 35)
	v.SetSyntax(Typst, "")
	v.SetPictures(fakePictures{graphics: true})
	text := strings.Join(screen(v), "\n")
	if !strings.Contains(text, "#rect[copy me]") || !strings.Contains(text, "A-->B") || !strings.Contains(text, "x^2") || len(v.pics.entries) != 0 {
		t.Fatalf("a literal code sample started a drawing:\n%s", text)
	}
}
