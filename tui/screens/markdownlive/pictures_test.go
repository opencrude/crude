package markdownlive

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
)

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
