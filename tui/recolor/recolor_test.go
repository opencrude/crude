package recolor

import (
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
// invert their lightness, as Dark Reader's invertNHue does.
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
