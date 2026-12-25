package recolor

import (
	"bytes"
	"image"
	"image/color"
	"math/rand/v2"
	"testing"
)

var (
	night = Theme{Paper: color.NRGBA{0x1e, 0x1e, 0x2e, 255}, Ink: color.NRGBA{0xcd, 0xd6, 0xf4, 255}}
	day   = Theme{Paper: color.NRGBA{0xff, 0xff, 0xff, 255}, Ink: color.NRGBA{0x20, 0x20, 0x20, 255}}
)

// White paper becomes the pane's background and black ink its text color,
// exactly, so an adapted page has no seam. Colors keep their hue and
// adapt their lightness without changing the order of the channels.
func TestFilterMapsPaperAndInkToTheTheme(t *testing.T) {
	f := night.Filter()
	if r, g, b := f.RGB(255, 255, 255); (color.NRGBA{r, g, b, 255}) != night.Paper {
		t.Fatalf("white became %v %v %v", r, g, b)
	}
	if r, g, b := f.RGB(0, 0, 0); (color.NRGBA{r, g, b, 255}) != night.Ink {
		t.Fatalf("black became %v %v %v", r, g, b)
	}
	// Dark blue text becomes a light blue; a pale yellow highlight a dark
	// yellow. Hue stays, lightness inverts.
	if r, g, b := f.RGB(0, 0, 139); b <= r || b <= g || int(r)+int(g)+int(b) <= 3*0x80 {
		t.Fatalf("dark blue became %v %v %v", r, g, b)
	}
	if r, g, b := f.RGB(255, 250, 160); r <= b || g <= b || int(r)+int(g)+int(b) >= 3*0x80 {
		t.Fatalf("pale yellow became %v %v %v", r, g, b)
	}
	img := image.NewNRGBA(image.Rect(0, 0, 2, 1))
	img.Pix = []uint8{0, 0, 0, 128, 255, 255, 255, 0}
	f.NRGBA(img, img.Rect)
	if got := (color.NRGBA{img.Pix[0], img.Pix[1], img.Pix[2], img.Pix[3]}); got != (color.NRGBA{night.Ink.R, night.Ink.G, night.Ink.B, 128}) || img.Pix[7] != 0 {
		t.Fatalf("alpha must stay: %v", img.Pix)
	}
	if day.Filter().Active() || day.Key() != "" {
		t.Fatal("a light theme adapts nothing")
	}
}

// Dark Reader's dynamic functions keep each role readable: in HSL, a
// background is always dark, text always light and a border between.
func TestDynamicRolesKeepTheirContrast(t *testing.T) {
	for _, c := range []color.NRGBA{{255, 255, 255, 255}, {240, 240, 255, 255}, {255, 230, 0, 255}, {20, 20, 20, 255}, {200, 0, 0, 255}} {
		bg, fg, border := night.Background(c), night.Text(c), night.Border(c)
		if toHSL(bg).l > 0.4+1e-9 || toHSL(fg).l < 0.55-0.01 || toHSL(border).l > toHSL(fg).l {
			t.Fatalf("%v: background %v text %v border %v", c, bg, fg, border)
		}
	}
	if got := night.Background(color.White); lightness(got) > lightness(night.Paper)+0.05 {
		t.Fatalf("white fill became %v", got)
	}
}

func paperImage(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = 255
	}
	return img
}

func rect(img *image.RGBA, r image.Rectangle, c color.RGBA) {
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			img.SetRGBA(x, y, c)
		}
	}
}

// Drawings and plots made for paper adapt; photographs keep their colors;
// a rendered object on white keeps its colors and loses only its white
// backdrop; a picture made for a dark background stays as it is.
func TestAnalysisChoosesHowAPictureAdapts(t *testing.T) {
	plot := paperImage(400, 300)
	rect(plot, image.Rect(40, 20, 42, 280), color.RGBA{0, 0, 0, 255})
	rect(plot, image.Rect(40, 278, 380, 280), color.RGBA{0, 0, 0, 255})
	for x := 42; x < 380; x++ {
		y := 260 - (x-42)*(x-42)/500
		rect(plot, image.Rect(x, y, x+1, y+3), color.RGBA{31, 119, 180, 255})
	}
	photo := image.NewRGBA(image.Rect(0, 0, 300, 200))
	rng := rand.New(rand.NewPCG(1, 2))
	for y := range 200 {
		for x := range 300 {
			v := uint8(150 + x/4 + rng.IntN(30))
			photo.SetRGBA(x, y, color.RGBA{v, uint8(120 + y/3), uint8(90 + rng.IntN(60)), 255})
		}
	}
	render := paperImage(300, 300)
	for y := 80; y < 220; y++ {
		for x := 80; x < 220; x++ {
			shade := uint8(60 + (x - 80) + rng.IntN(8))
			render.SetRGBA(x, y, color.RGBA{shade, uint8(shade / 3), uint8(shade / 4), 255})
		}
	}
	text := image.NewRGBA(image.Rect(0, 0, 200, 40))
	rect(text, image.Rect(10, 10, 190, 30), color.RGBA{0, 0, 0, 255})
	glow := image.NewRGBA(image.Rect(0, 0, 200, 40))
	rect(glow, image.Rect(10, 10, 190, 30), color.RGBA{230, 230, 230, 255})
	for _, tc := range []struct {
		name string
		img  image.Image
		want Treatment
	}{
		{"plot", plot, Adapt},
		{"photograph", photo, Keep},
		{"render on white", render, Backdrop},
		{"black text on transparency", text, Adapt},
		{"light text for dark pages", glow, Keep},
	} {
		if got := Analyze(tc.img, tc.img.Bounds()).Treatment(false); got != tc.want {
			t.Errorf("%s: %v, want %v (%+v)", tc.name, got, tc.want, Analyze(tc.img, tc.img.Bounds()))
		}
	}
}

// Only the white area connected to a picture's edges takes the page color;
// white inside the subject, such as a highlight, keeps its color.
func TestBackdropKeepsWhiteInsideTheSubject(t *testing.T) {
	img := paperImage(60, 60)
	rect(img, image.Rect(20, 20, 40, 40), color.RGBA{180, 20, 20, 255})
	rect(img, image.Rect(28, 28, 32, 32), color.RGBA{255, 255, 255, 255})
	f := night.Filter()
	f.Backdrop(img, img.Rect, img.Rect)
	if got := img.RGBAAt(2, 2); got != (color.RGBA{night.Paper.R, night.Paper.G, night.Paper.B, 255}) {
		t.Fatalf("backdrop %v", got)
	}
	if got := img.RGBAAt(25, 25); got != (color.RGBA{180, 20, 20, 255}) {
		t.Fatalf("subject %v", got)
	}
	if got := img.RGBAAt(30, 30); got != (color.RGBA{255, 255, 255, 255}) {
		t.Fatalf("highlight %v", got)
	}
}

// White that the subject encloses, such as the floor between the legs of a
// stand, is backdrop too when it is large and pure white.
func TestBackdropReachesEnclosedWhite(t *testing.T) {
	img := paperImage(120, 120)
	// A dark ring: the white inside it is not connected to the edges.
	rect(img, image.Rect(20, 20, 100, 24), color.RGBA{40, 40, 40, 255})
	rect(img, image.Rect(20, 96, 100, 100), color.RGBA{40, 40, 40, 255})
	rect(img, image.Rect(20, 20, 24, 100), color.RGBA{40, 40, 40, 255})
	rect(img, image.Rect(96, 20, 100, 100), color.RGBA{40, 40, 40, 255})
	night.Filter().Backdrop(img, img.Rect, img.Rect)
	paper := color.RGBA{night.Paper.R, night.Paper.G, night.Paper.B, 255}
	if got := img.RGBAAt(60, 60); got != paper {
		t.Fatalf("enclosed white %v", got)
	}
	if got := img.RGBAAt(22, 60); got != (color.RGBA{40, 40, 40, 255}) {
		t.Fatalf("ring %v", got)
	}
}

// Kept rectangles stay exactly as they are; the rest of the page adapts.
func TestFilterExceptKeepsPhotographs(t *testing.T) {
	img := paperImage(40, 10)
	keep := []image.Rectangle{image.Rect(5, 0, 15, 10), image.Rect(10, 2, 25, 8)}
	night.Filter().RGBAExcept(img, img.Rect, keep)
	for x := range 40 {
		kept := x >= 5 && x < 15 || x >= 10 && x < 25
		if got := img.RGBAAt(x, 5); kept != (got.R == 255) {
			t.Fatalf("x=%d kept=%v got %v", x, kept, got)
		}
	}
}

func TestShadedWhiteHighlightIsNotAHole(t *testing.T) {
	img := paperImage(180, 130)
	for y := 16; y < 112; y++ {
		for x := 30; x < 150; x++ {
			v := uint8(min(255, 280-absDiff(uint8(x), 90)*3-absDiff(uint8(y), 60)*2))
			img.SetRGBA(x, y, color.RGBA{v, v, v, 255})
		}
	}
	night.Filter().Backdrop(img, img.Rect, img.Rect)
	if got := img.RGBAAt(90, 60); got.R != 255 || got.G != 255 || got.B != 255 {
		t.Fatalf("white highlight on a shaded object turned into %v", got)
	}
}

func TestIllustrationPreservesPigmentsAndLiftsLabels(t *testing.T) {
	img := paperImage(480, 200)
	for y := 30; y < 150; y++ {
		for x := 60; x < 180; x++ {
			v := uint8(35 + (x-60)*3/2)
			img.SetRGBA(x, y, color.RGBA{220, v, v, 255})
			img.SetRGBA(x+220, y, color.RGBA{v, v, 220, 255})
		}
	}
	rect(img, image.Rect(192, 130, 195, 146), color.RGBA{0, 49, 88, 255})
	a := Analyze(img, img.Rect)
	if a.Treatment(false) != Backdrop {
		t.Fatalf("smooth illustration classified as paper: %+v", a)
	}
	night.Filter().Backdrop(img, img.Rect, img.Rect)
	if r, b := img.RGBAAt(90, 90), img.RGBAAt(310, 90); r != (color.RGBA{220, 80, 80, 255}) || b != (color.RGBA{80, 80, 220, 255}) {
		t.Fatalf("red or blue was recolored: %v %v", r, b)
	}
	if label := img.RGBAAt(193, 139); label.B <= label.R || label.G < 128 {
		t.Fatalf("dark blue caption is unreadable: %v", label)
	}
}

// The last slice of a large shaded shape may be smaller than a letter.
// Clipping it does not turn it into ink or allow another inversion.
func TestClippedSubjectDoesNotBecomeALabel(t *testing.T) {
	box := image.Rect(0, 0, 600, 240)
	sheet := image.NewRGBA(image.Rect(0, 160, 600, 240))
	rect(sheet, sheet.Rect, color.RGBA{255, 255, 255, 255})
	for y := 160; y < 180; y++ {
		width := (180 - y) * 3
		rect(sheet, image.Rect(180-width, y, 180+width, y+1), color.RGBA{32, 90, 185, 255})
	}
	before := sheet.RGBAAt(180, 170)
	night.Filter().Backdrop(sheet, sheet.Rect, box)
	if got := sheet.RGBAAt(180, 170); got != before {
		t.Fatalf("the bottom of a clipped shaded figure changed color from %v to %v", before, got)
	}
}

func TestDiagramInkPreservesLegendHuesAndContrast(t *testing.T) {
	f := night.Filter()
	for _, pigment := range []color.NRGBA{
		{0, 0, 255, 255}, {255, 0, 0, 255}, {0, 145, 0, 255},
		{12, 55, 98, 255}, {156, 30, 80, 255}, {240, 180, 0, 255},
	} {
		got := f.Color(pigment)
		if lightness(got)-lightness(night.Paper) < .38 {
			t.Errorf("%v is not legible on %v", got, night.Paper)
		}
		if delta := toHSL(got).h - toHSL(pigment).h; delta > 1 || delta < -1 {
			t.Errorf("changed hue: %v became %v", pigment, got)
		}
	}
}

func TestBackdropRemovesWhiteMatteAtTheSubjectEdge(t *testing.T) {
	img := paperImage(100, 100)
	rect(img, image.Rect(20, 20, 80, 80), color.RGBA{180, 20, 20, 255})
	// Half coverage of the subject over white, as in an antialiased edge.
	rect(img, image.Rect(19, 20, 20, 80), color.RGBA{218, 138, 138, 255})
	night.Filter().Backdrop(img, img.Rect, img.Rect)
	if edge := img.RGBAAt(19, 48); edge.R < 98 || edge.R > 110 || edge.G > 30 || edge.B > 35 {
		t.Fatalf("unexpected white outline on dark paper: %v", edge)
	}
}

// Runs of one color take a short way through the filter. Every pixel must
// still get what its own color alone gives.
func TestFilterRunsMatchSinglePixels(t *testing.T) {
	f := night.Filter()
	img := image.NewRGBA(image.Rect(0, 0, 64, 40))
	for i := 0; i < len(img.Pix); i += 4 {
		n := i / 4
		c := color.NRGBA{R: uint8(n / 5 * 13), G: uint8(n / 5 * 13), B: uint8(n / 7 * 13), A: []uint8{255, 255, 0, 90}[n/11%4]}
		img.Set(n%64, n/64, c)
	}
	want := image.NewRGBA(img.Rect)
	copy(want.Pix, img.Pix)
	for y := range 40 {
		for x := range 64 {
			f.RGBA(want, image.Rect(x, y, x+1, y+1))
		}
	}
	f.RGBA(img, img.Rect)
	if !bytes.Equal(img.Pix, want.Pix) {
		t.Fatal("a run of pixels got other colors than its pixels alone")
	}
}
