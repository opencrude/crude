package notebookview

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"strings"
	"sync"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/rendering"
	"crude/tui/scene3d"
	"crude/tui/screens/markdownview"
	"crude/tui/ui"
)

// fakePictures draws every image as a red picture of 6 × 3 cells.
type fakePictures struct {
	mu   sync.Mutex
	seen []string
}

func (p *fakePictures) Picture(image rendering.MarkdownImage, _ int) (*ui.Picture, bool) {
	p.mu.Lock()
	p.seen = append(p.seen, image.Destination)
	p.mu.Unlock()
	if !strings.HasPrefix(image.Destination, "data:image/png;base64,") {
		return nil, false
	}
	return redPicture(), false
}

func (p *fakePictures) Draw([]byte, int, int) (markdownview.Drawing, error) {
	return markdownview.Drawing{Picture: redPicture(), Width: 60, Height: 30}, nil
}

func redPicture() *ui.Picture {
	img := image.NewRGBA(image.Rect(0, 0, 12, 12))
	for i := range img.Pix {
		if i%4 == 0 || i%4 == 3 {
			img.Pix[i] = 255
		}
	}
	return ui.NewPicture(6, 3, img, nil)
}

func TestImageOutputDrawsOnAWorker(t *testing.T) {
	hs := newHarness(t, 80, 30)
	pictures := &fakePictures{}
	hs.s.SetPictures(pictures)
	png := base64.StdEncoding.EncodeToString([]byte("not really a png"))
	hs.open(notebook(testCell{typ: "code", source: "plot()", count: 1, outputs: []map[string]any{
		{"output_type": "display_data", "metadata": map[string]any{},
			"data": map[string]any{"image/png": png[:8] + "\n" + png[8:], "text/plain": "<Figure size 640x480>"}},
	}}))
	if !containsRow(hs.paint(), "Drawing the image…") {
		t.Fatalf("no placeholder:\n%s", joinRows(hs.paint()))
	}
	hs.pump(func() bool { return hs.s.mediaGen > 0 })
	rows := hs.paint()
	if containsRow(rows, "Drawing the image…") || containsRow(rows, "Figure size") {
		t.Fatalf("the picture is not shown:\n%s", joinRows(rows))
	}
	if !containsRow(rows, "▀▀▀▀▀▀") {
		t.Fatalf("the cell preview is not painted:\n%s", joinRows(rows))
	}
	pictures.mu.Lock()
	defer pictures.mu.Unlock()
	if len(pictures.seen) != 1 || pictures.seen[0] != "data:image/png;base64,"+png {
		t.Fatalf("pictures asked = %q", pictures.seen)
	}
}

func TestImageWithoutPicturesShowsText(t *testing.T) {
	hs := newHarness(t, 80, 30)
	hs.open(notebook(testCell{typ: "code", source: "plot()", count: 1, outputs: []map[string]any{
		{"output_type": "display_data", "metadata": map[string]any{},
			"data": map[string]any{"image/png": "AAAA", "text/plain": "<Figure size 640x480>"}},
	}}))
	if !containsRow(hs.paint(), "<Figure size 640x480>") {
		t.Fatal("the text fallback is not shown")
	}
}

func plotlyFigure() map[string]any {
	var fig map[string]any
	_ = json.Unmarshal([]byte(`{"data":[{"type":"mesh3d","x":[0,1,0,0],"y":[0,0,1,0],"z":[0,0,0,1],
		"i":[0,0,0,1],"j":[1,1,2,2],"k":[2,3,3,3]}],"layout":{"title":{"text":"Tetra"}}}`), &fig)
	return fig
}

func TestPlotly3DFigureIsEmbedded(t *testing.T) {
	hs := newHarness(t, 80, 40)
	hs.open(notebook(testCell{typ: "code", source: "fig.show()", count: 2, outputs: []map[string]any{
		{"output_type": "display_data", "metadata": map[string]any{},
			"data": map[string]any{scene3d.PlotlyMIME: plotlyFigure(), "text/html": "<div>plot</div>"}},
	}}))
	hs.pump(func() bool { return len(hs.s.scenes) == 1 })
	hs.layout()
	var slot *sceneSlotView
	for _, sl := range hs.s.scenes {
		slot = sl
	}
	if !slot.mounted || !hs.s.childMounted(slot) {
		t.Fatal("the 3D figure is not mounted")
	}
	b := slot.Bounds()
	if b.H != hs.s.sceneRows() || b.W != hs.s.contentW {
		t.Fatalf("figure bounds = %+v", b)
	}
	// Frames go to the figure.
	hs.pump(func() bool {
		return strings.Contains(slot.Status(), "Tetra") && !containsRow(hs.paint(), "Drawing the scene")
	})
	// The selected cell's figure takes focus with F; Esc gives it back.
	hs.key("f")
	if hs.host.Focused() != slot.ID() {
		t.Fatalf("focus = %s", hs.host.Focused())
	}
	hs.key("esc")
	if hs.host.Focused() != hs.s.ID() {
		t.Fatalf("Esc left focus on %s", hs.host.Focused())
	}
}

func TestUnreadablePlotlyFallsBack(t *testing.T) {
	hs := newHarness(t, 80, 30)
	hs.open(notebook(testCell{typ: "code", source: "fig.show()", count: 2, outputs: []map[string]any{
		{"output_type": "display_data", "metadata": map[string]any{},
			"data": map[string]any{scene3d.PlotlyMIME: map[string]any{"data": []any{}}, "text/plain": "Figure()"}},
	}}))
	hs.pump(func() bool { return hs.s.mediaGen > 0 })
	if !containsRow(hs.paint(), "Figure()") || len(hs.s.scenes) != 0 {
		t.Fatalf("no fallback:\n%s", joinRows(hs.paint()))
	}
}

func TestMIMEFallbacks(t *testing.T) {
	hs := newHarness(t, 80, 40)
	hs.open(notebook(testCell{typ: "code", source: "show()", count: 1, outputs: []map[string]any{
		{"output_type": "display_data", "metadata": map[string]any{}, "data": map[string]any{
			"text/html": "<table><tr><td>a</td><td>b</td></tr></table><script>x()</script>"}},
		{"output_type": "display_data", "metadata": map[string]any{}, "data": map[string]any{
			"text/markdown": "**bold** words"}},
		{"output_type": "display_data", "metadata": map[string]any{}, "data": map[string]any{
			"application/json": map[string]any{"key": []int{1, 2}}}},
		{"output_type": "display_data", "metadata": map[string]any{}, "data": map[string]any{
			"text/latex": "$x^2$"}},
		{"output_type": "display_data", "metadata": map[string]any{}, "data": map[string]any{
			"application/vnd.jupyter.widget-view+json": map[string]any{"model_id": "m"}, "text/plain": "IntSlider(value=0)"}},
	}}))
	rows := hs.paint()
	for _, want := range []string{"HTML output. The terminal shows its text only.", "a  b", "bold words",
		`"key": [`, "LaTeX output. The terminal shows its source text.", "$x^2$",
		"Widget output is not supported in the terminal.", "IntSlider(value=0)"} {
		if !containsRow(rows, want) {
			t.Errorf("%q is missing:\n%s", want, joinRows(rows))
		}
	}
	if containsRow(rows, "x()") {
		t.Error("script text is shown")
	}
}

func TestStderrIsTinted(t *testing.T) {
	hs := newHarness(t, 80, 20)
	hs.open(notebook(testCell{typ: "code", source: "warn()", count: 1, outputs: []map[string]any{
		{"output_type": "stream", "name": "stderr", "text": "careful\n"}}}))
	for _, vc := range hs.s.visible {
		for _, row := range vc.render.rows {
			if row.line.PlainText() == "careful" && (!row.bgSet || row.bg != ui.ColorDiffDeletionBg) {
				t.Fatal("stderr is not tinted")
			}
		}
	}
	_ = color.White
}

// kittyPictures draws every image as a picture the terminal can place.
type kittyPictures struct{ fakePictures }

func (p *kittyPictures) Picture(rendering.MarkdownImage, int) (*ui.Picture, bool) {
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		panic(err)
	}
	return ui.NewPicture(4, 2, img, tea.NewTerminalImage(buf.Bytes(), img)), false
}

func TestNativePictureIsPlacedOnlyWhenWhollyInView(t *testing.T) {
	hs := newHarness(t, 80, 20)
	hs.s.SetPictures(&kittyPictures{})
	if !hs.s.SetImageGraphics(tea.ImageKitty, 10, 20) {
		t.Fatal("new graphics did not report a change")
	}
	cells := []testCell{{typ: "code", source: "show()", count: 1, outputs: []map[string]any{
		{"output_type": "display_data", "metadata": map[string]any{}, "data": map[string]any{"image/png": "AAAA"}}}}}
	for i := range 20 {
		cells = append(cells, testCell{typ: "code", source: "pad" + itoa(i)})
	}
	hs.open(notebook(cells...))
	hs.pump(func() bool { return hs.s.mediaGen > 0 })
	hs.layout()
	if got := hs.s.AppendImagePlacements(nil); len(got) != 1 || got[0].Columns != 4 || got[0].Rows != 2 {
		t.Fatalf("placements = %+v", got)
	}
	// Scroll until the picture is cut at the top.
	hs.host.Handle(tea.MouseWheelMsg{X: 20, Y: 5, Button: tea.MouseWheelDown})
	hs.layout()
	if got := hs.s.AppendImagePlacements(nil); len(got) != 0 {
		t.Fatalf("a cut picture is placed: %+v", got)
	}
}
