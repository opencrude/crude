package scene3d

import (
	"math"
	"testing"
)

func near(a, b, eps float64) bool { return math.Abs(a-b) <= eps }

func testCamera() Camera {
	c := Camera{Up: Vec3{Y: 1}, FOV: math.Pi / 2}
	c.Fit(Box{Min: Vec3{-1, -1, -1}, Max: Vec3{1, 1, 1}, Valid: true})
	c.Yaw, c.Pitch = 0, 0 // the eye on +X, looking at the origin
	c.SetHome()
	return c
}

func TestProjectionPutsTheTargetInTheCenterAndKeepsHandedness(t *testing.T) {
	c := testCamera()
	view := c.View(200, 100)
	x, y, depth, ok := view.Project(c.Target)
	if !ok || !near(x, 100, 1e-9) || !near(y, 50, 1e-9) || !near(depth, c.Distance, 1e-9) {
		t.Fatalf("target projects to (%v, %v) at depth %v, ok %v", x, y, depth, ok)
	}
	// The camera frame's right and up directions map to the screen's.
	_, right, up := c.frame()
	rx, _, _, _ := view.Project(right)
	_, uy, _, _ := view.Project(up)
	if rx <= 100 || uy >= 50 {
		t.Fatalf("right maps to x=%v and up to y=%v", rx, uy)
	}
	// With a 90° field of view a point at depth d and height d/2 is a
	// quarter of the image height above the center.
	d := c.Distance
	_, y, _, _ = view.Project(c.Target.Add(up.Scale(d / 2)))
	if !near(y, 25, 1e-9) {
		t.Fatalf("y = %v, want 25", y)
	}
	if _, _, _, ok := view.Project(c.Eye().Add(c.Eye().Sub(c.Target))); ok {
		t.Fatal("a point behind the eye projected")
	}
}

func TestOrbitStopsShortOfThePolesAndWraps(t *testing.T) {
	c := testCamera()
	c.Orbit(0, 10)
	if c.Pitch >= math.Pi/2 || c.Pitch < math.Pi/2-0.02 {
		t.Fatalf("pitch %v not clamped below the pole", c.Pitch)
	}
	eye := c.Eye()
	if !eye.Finite() || c.View(10, 10).right == (Vec3{}) {
		t.Fatal("view frame degenerates near the pole")
	}
	c.Orbit(7*math.Pi, 0)
	if c.Yaw < -math.Pi || c.Yaw > math.Pi {
		t.Fatalf("yaw %v not wrapped", c.Yaw)
	}
	before := c.Distance
	c.Orbit(1, -1)
	if !near(c.Eye().Sub(c.Target).Len(), before, 1e-9) {
		t.Fatal("orbit changed the distance")
	}
}

func TestPanKeepsThePointUnderThePointer(t *testing.T) {
	c := testCamera()
	w, h := 400, 300
	view := c.View(w, h)
	x0, y0, _, _ := view.Project(c.Target)
	anchor := c.Target
	c.Pan(30, -20, w, h)
	x1, y1, _, _ := c.View(w, h).Project(anchor)
	if !near(x1-x0, 30, 1e-6) || !near(y1-y0, -20, 1e-6) {
		t.Fatalf("anchor moved by (%v, %v), want (30, -20)", x1-x0, y1-y0)
	}
}

func TestZoomAtKeepsThePointUnderThePointer(t *testing.T) {
	c := testCamera()
	w, h := 400, 300
	_, right, up := c.frame()
	k := c.pixelSize(h, c.Distance)
	// The point on the target plane under pixel (300, 100).
	p := c.Target.Add(right.Scale(100 * k)).Add(up.Scale(50 * k))
	c.ZoomAt(2, 300, 100, w, h)
	x, y, _, _ := c.View(w, h).Project(p)
	if !near(x, 300, 1e-6) || !near(y, 100, 1e-6) {
		t.Fatalf("point moved to (%v, %v)", x, y)
	}
	c.Reset()
	if c != testCamera() {
		t.Fatal("reset did not return to the home view")
	}
}

func TestNewCameraUsesTheSceneHintAndFitsEverything(t *testing.T) {
	s := &Scene{Meshes: []*Mesh{{Positions: []Vec3{{0, 0, 0}, {10, 0, 0}, {0, 10, 0}}, Triangles: [][3]uint32{{0, 1, 2}}}}}
	c := NewCamera(s)
	view := c.View(100, 100)
	for _, p := range s.Meshes[0].Positions {
		x, y, _, ok := view.Project(p)
		if !ok || x < 0 || x > 100 || y < 0 || y > 100 {
			t.Fatalf("%v is outside the fitted view: (%v, %v)", p, x, y)
		}
	}
	s.Camera = &CameraHint{Eye: Vec3{5, 5, 40}, Target: Vec3{5, 5, 0}, Up: Vec3{Y: 1}}
	c = NewCamera(s)
	if !near(c.Eye().Sub(Vec3{5, 5, 40}).Len(), 0, 1e-6) {
		t.Fatalf("eye %v, want the hint", c.Eye())
	}
	c.Orbit(1, 0)
	c.Reset()
	if !near(c.Eye().Sub(Vec3{5, 5, 40}).Len(), 0, 1e-6) {
		t.Fatal("reset does not return to the hinted view")
	}
}
