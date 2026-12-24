package scene3d

import (
	"image"
	"image/color"
	"math"
	"testing"
)

var (
	red   = color.RGBA{R: 255, A: 255}
	green = color.RGBA{G: 255, A: 255}
	bg    = color.RGBA{R: 1, G: 2, B: 3, A: 255}
)

// flatLight makes shading exact: every face shows its own color.
var flatLight = Light{Direction: Vec3{Z: -1}, Ambient: 1, Diffuse: 0}

// frontCamera looks at the origin from +Z with +Y up.
func frontCamera(distance float64) Camera {
	c := Camera{Up: Vec3{Y: 1}, FOV: math.Pi / 2, Distance: distance}
	c.lookFrom(Vec3{Z: distance}, Vec3{}, Vec3{Y: 1})
	c.SetHome()
	return c
}

func quad(z float64, size float64, col color.RGBA) *Mesh {
	return &Mesh{
		Positions: []Vec3{{-size, -size, z}, {size, -size, z}, {size, size, z}, {-size, size, z}},
		Triangles: [][3]uint32{{0, 1, 2}, {0, 2, 3}},
		Color:     col,
	}
}

func pixel(img *image.RGBA, x, y int) color.RGBA { return img.RGBAAt(x, y) }

func TestNearTriangleHidesFarOneInEitherOrder(t *testing.T) {
	cam := frontCamera(5)
	for _, order := range [][]*Mesh{{quad(-1, 1, red), quad(1, 1, green)}, {quad(1, 1, green), quad(-1, 1, red)}} {
		s := &Scene{Meshes: order}
		img := NewRenderer().Render(s, cam, Options{Width: 64, Height: 64, Background: bg, Light: flatLight})
		if got := pixel(img, 32, 32); got != green {
			t.Fatalf("center = %v, want the near green quad", got)
		}
		if got := pixel(img, 0, 0); got != bg {
			t.Fatalf("corner = %v, want background", got)
		}
	}
}

func TestSharedEdgesLeaveNoGaps(t *testing.T) {
	// A fan of thin triangles around the center covers a disc with no
	// background pixel inside it.
	m := &Mesh{Positions: []Vec3{{}}, Color: red}
	const n = 97
	for i := 0; i <= n; i++ {
		a := 2 * math.Pi * float64(i) / n
		m.Positions = append(m.Positions, Vec3{math.Cos(a), math.Sin(a), 0})
		if i > 0 {
			m.Triangles = append(m.Triangles, [3]uint32{0, uint32(i), uint32(i + 1)})
		}
	}
	img := NewRenderer().Render(&Scene{Meshes: []*Mesh{m}}, frontCamera(3), Options{Width: 120, Height: 120, Background: bg, Light: flatLight})
	for y := 30; y < 90; y++ {
		for x := 30; x < 90; x++ {
			dx, dy := float64(x)-59.5, float64(y)-59.5
			if dx*dx+dy*dy < 20*20 && pixel(img, x, y) != red {
				t.Fatalf("gap at (%d, %d)", x, y)
			}
		}
	}
}

func TestTrianglesCrossingTheNearPlaneAreClippedNotDropped(t *testing.T) {
	// A floor that runs under and behind the eye: most of its triangles
	// cross the near plane. The lower half of the image must show it, and the
	// upper half (above the horizon) must not.
	floor := &Mesh{Positions: []Vec3{{-100, -1, -100}, {100, -1, -100}, {100, -1, 100}, {-100, -1, 100}},
		Triangles: [][3]uint32{{0, 1, 2}, {0, 2, 3}}, Color: red}
	cam := Camera{Up: Vec3{Y: 1}, FOV: math.Pi / 2}
	cam.lookFrom(Vec3{0, 0, 0}, Vec3{0, 0, -1}, Vec3{Y: 1})
	cam.Distance = 1
	cam.SetHome()
	img := NewRenderer().Render(&Scene{Meshes: []*Mesh{floor}}, cam, Options{Width: 80, Height: 60, Background: bg, Light: flatLight})
	for _, p := range []image.Point{{40, 59}, {0, 59}, {79, 59}, {40, 40}} {
		if pixel(img, p.X, p.Y) != red {
			t.Fatalf("floor missing at %v", p)
		}
	}
	for _, p := range []image.Point{{40, 0}, {0, 10}, {79, 20}} {
		if pixel(img, p.X, p.Y) != bg {
			t.Fatalf("clipping drew above the horizon at %v: %v", p, pixel(img, p.X, p.Y))
		}
	}
}

func TestClipNearSplitsATriangleIntoTwoAndMarksTheCut(t *testing.T) {
	in := []clipVertex{{q: Vec3{0, 0, -1}, edge: true}, {q: Vec3{1, 0, 2}, edge: true}, {q: Vec3{-1, 0, 2}, edge: true}}
	out := clipNear(in, nil, 0.5)
	if len(out) != 4 {
		t.Fatalf("clipping one corner gives %d corners, want 4", len(out))
	}
	for _, v := range out {
		if v.q.Z < 0.5-1e-12 {
			t.Fatalf("corner %v is behind the near plane", v.q)
		}
	}
	cuts := 0
	for _, v := range out {
		if !v.edge {
			cuts++
		}
	}
	if cuts != 1 {
		t.Fatalf("%d sides marked as cut, want only the near-plane side", cuts)
	}
	if got := clipNear(in[:3], nil, 5); len(got) != 0 {
		t.Fatal("a triangle wholly behind the plane survived")
	}
}

func TestEveryFrameIsANewImage(t *testing.T) {
	s := &Scene{Meshes: []*Mesh{quad(0, 1, red)}}
	r := NewRenderer()
	cam := frontCamera(3)
	first := r.Render(s, cam, Options{Width: 32, Height: 32, Background: bg, Light: flatLight})
	snapshot := append([]uint8(nil), first.Pix...)
	cam.Pan(10, 0, 32, 32)
	second := r.Render(s, cam, Options{Width: 32, Height: 32, Background: bg, Light: flatLight})
	if &first.Pix[0] == &second.Pix[0] {
		t.Fatal("the renderer reused a delivered image")
	}
	for i := range snapshot {
		if snapshot[i] != first.Pix[i] {
			t.Fatal("the renderer changed a delivered image")
		}
	}
}

func TestMaxPixelsBoundsTheFrameAndKeepsTheAspect(t *testing.T) {
	img := NewRenderer().Render(&Scene{Meshes: []*Mesh{quad(0, 1, red)}}, frontCamera(3),
		Options{Width: 1280, Height: 800, MaxPixels: 1280 * 800 / 4})
	if b := img.Bounds(); b.Dx() != 640 || b.Dy() != 400 {
		t.Fatalf("frame %v, want 640 × 400", b)
	}
	if w, h := FrameSize(Options{Width: 100000, Height: 100000}); w*h > MaxFramePixels {
		t.Fatalf("unbounded frame %d × %d", w, h)
	}
}

func TestWireframeDrawsEdgesOnly(t *testing.T) {
	s := &Scene{Meshes: []*Mesh{quad(0, 1, red)}}
	img := NewRenderer().Render(s, frontCamera(2), Options{Width: 101, Height: 101, Background: bg, Style: Wireframe, Light: flatLight})
	if pixel(img, 40, 45) != bg || pixel(img, 60, 55) != bg {
		t.Fatal("wireframe filled the inside of a triangle")
	}
	edge := 0
	for x := range 101 {
		if pixel(img, x, 75) == red || pixel(img, x, 25) == red {
			edge++
		}
	}
	if edge == 0 {
		t.Fatal("wireframe drew no edge")
	}
	// The diagonal is an edge of both triangles; the quad's sides are edges
	// too, so the center row crosses at least three edges.
	crossings := 0
	for x := 1; x < 101; x++ {
		if pixel(img, x, 50) == red && pixel(img, x-1, 50) != red {
			crossings++
		}
	}
	if crossings < 3 {
		t.Fatalf("center row crosses %d edges, want 3", crossings)
	}
}

func TestLinesAndPointsAreDepthTested(t *testing.T) {
	wall := quad(0, 1, red)
	behind := &PointSet{Positions: []Vec3{{0, 0, -1}}, Color: green, Size: 10}
	front := &PointSet{Positions: []Vec3{{0.5, 0.5, 1}}, Color: green, Size: 10}
	line := &LineSet{Color: green, Width: 1}
	line.AddPolyline([]Vec3{{-0.8, -0.5, 0.5}, {0.2, -0.5, 0.5}}, nil)
	hidden := &LineSet{Color: green, Width: 1}
	hidden.AddPolyline([]Vec3{{-0.8, 0.2, -0.5}, {0.2, 0.2, -0.5}}, nil)
	s := &Scene{Meshes: []*Mesh{wall}, Points: []*PointSet{behind, front}, Lines: []*LineSet{line, hidden}}
	cam := frontCamera(4)
	img := NewRenderer().Render(s, cam, Options{Width: 100, Height: 100, Background: bg, Light: flatLight})
	if pixel(img, 50, 50) != red {
		t.Fatal("a point behind the wall shows through it")
	}
	x, y, _, _ := cam.View(100, 100).Project(Vec3{0.5, 0.5, 1})
	if pixel(img, int(x), int(y)) != green {
		t.Fatal("a point in front of the wall is hidden")
	}
	ex, ey, _, _ := cam.View(100, 100).Project(Vec3{-0.3, -0.5, 0.5})
	if pixel(img, int(ex), int(ey)) != green {
		t.Fatal("a line in front of the wall is hidden")
	}
	hx, hy, _, _ := cam.View(100, 100).Project(Vec3{-0.3, 0.2, -0.5})
	if pixel(img, int(hx), int(hy)) != red {
		t.Fatal("a line behind the wall shows through it")
	}
}

func TestVertexColorsInterpolateAndFaceColorsWin(t *testing.T) {
	m := quad(0, 1, red)
	m.VertexColors = []color.RGBA{red, red, green, green}
	img := NewRenderer().Render(&Scene{Meshes: []*Mesh{m}}, frontCamera(2), Options{Width: 100, Height: 100, Light: flatLight})
	top, bottom := pixel(img, 50, 30), pixel(img, 50, 70)
	if top.G <= bottom.G || bottom.R <= top.R {
		t.Fatalf("no gradient: top %v bottom %v", top, bottom)
	}
	m.FaceColors = []color.RGBA{green, green}
	img = NewRenderer().Render(&Scene{Meshes: []*Mesh{m}}, frontCamera(2), Options{Width: 100, Height: 100, Light: flatLight})
	if pixel(img, 50, 70) != green {
		t.Fatal("face colors did not win over vertex colors")
	}
}

func TestAxesGizmoDrawsInTheCorner(t *testing.T) {
	img := NewRenderer().Render(&Scene{}, frontCamera(2), Options{Width: 200, Height: 200, Background: bg, Axes: true})
	colored := 0
	for y := 100; y < 200; y++ {
		for x := range 100 {
			if pixel(img, x, y) != bg {
				colored++
			}
		}
	}
	if colored == 0 {
		t.Fatal("no gizmo")
	}
	if pixel(img, 150, 50) != bg {
		t.Fatal("gizmo outside its corner")
	}
}

func TestRenderSurvivesBadIndicesAndNonFinitePositions(t *testing.T) {
	m := &Mesh{Positions: []Vec3{{0, 0, 0}, {1, 0, 0}, {math.NaN(), 0, 0}, {0, math.Inf(1), 0}},
		Triangles: [][3]uint32{{0, 1, 2}, {0, 1, 3}, {0, 1, 99}}}
	l := &LineSet{Vertices: []Vec3{{}}, Segments: [][2]uint32{{0, 7}}}
	r := NewRenderer()
	scene := &Scene{Meshes: []*Mesh{m, quad(0, 1, green)}, Lines: []*LineSet{l}}
	img := r.Render(scene, frontCamera(2), Options{Width: 32, Height: 32, Background: bg, Light: flatLight})
	if pixel(img, 16, 16) != green || pixel(img, 0, 0) != bg {
		t.Fatal("invalid shapes obscured valid geometry or damaged the background")
	}
	if empty := r.Render(nil, frontCamera(2), Options{}); empty == nil || empty.Bounds().Empty() {
		t.Fatal("empty scene did not produce a usable frame")
	}
}

func TestRenderIsDeterministicAcrossBands(t *testing.T) {
	s := &Scene{Meshes: []*Mesh{sphereMesh(30, 30, true)}}
	cam := NewCamera(s)
	one := &Renderer{workers: 1}
	many := &Renderer{workers: 8}
	a := one.Render(s, cam, Options{Width: 173, Height: 131, Style: SolidAndWireframe, Axes: true})
	b := many.Render(s, cam, Options{Width: 173, Height: 131, Style: SolidAndWireframe, Axes: true})
	for i := range a.Pix {
		if a.Pix[i] != b.Pix[i] {
			t.Fatalf("pixel byte %d differs between one and eight workers", i)
		}
	}
}

// The solid shortcut must retain even a subpixel triangle if it covers
// a pixel center. Wireframe edges are not subject to that test.
func TestSubpixelSampleCoverage(t *testing.T) {
	for _, tc := range []struct {
		a, b, c float64
		want    bool
	}{{.49, .51, .5, true}, {.5, .5, .5, true}, {.52, 1, 1.49, false}, {-.5, -.51, -.4, false}, {7.49, 7.51, 7.6, true}, {8.5, 9, 10, false}} {
		if coversSample(tc.a, tc.b, tc.c, 8) != tc.want {
			t.Fatalf("sample test failed for %+v", tc)
		}
	}
	m := &Mesh{Positions: []Vec3{{-.01, -.01, 0}, {.01, -.01, 0}, {0, .01, 0}}, Triangles: [][3]uint32{{0, 1, 2}}, Color: red}
	scene := &Scene{Meshes: []*Mesh{m}}
	img := NewRenderer().Render(scene, frontCamera(2), Options{Width: 101, Height: 101, Light: flatLight, Background: bg})
	if got := img.RGBAAt(50, 50); got != red {
		t.Fatalf("missed subpixel face %v", got)
	}
}
