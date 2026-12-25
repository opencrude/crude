package scene3d

import (
	"math"
	"testing"
)

func near(a, b, eps float64) bool { return math.Abs(a-b) <= eps }

func testCamera() Camera {
	c := Camera{Up: Vec3{Y: 1}, FOV: math.Pi / 2}
	c.Fit(Box{Min: Vec3{-1, -1, -1}, Max: Vec3{1, 1, 1}, Valid: true})
	c.lookFrom(c.Target.Add(Vec3{X: c.Distance}), c.Target, c.Up)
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

// A drag must reach every view. The view used to stop above and below the
// model, and always turned around the model's own up axis.
func TestOrbitTurnsWithoutALimitInEveryDirection(t *testing.T) {
	for _, step := range []struct{ dx, dy float64 }{{.1, 0}, {0, .1}, {0, -.1}, {.06, .08}} {
		c := testCamera()
		start := c
		over := false
		for range 1000 {
			_, right, up := c.frame()
			before := c.Back
			c.Orbit(step.dx, step.dy)
			// The eye always moves the way the pointer asks, on the screen of
			// that moment, and by the same angle.
			moved := c.Back.Sub(before)
			if step.dx*moved.Dot(right) < 0 || step.dy*moved.Dot(up) < 0 || !near(before.Dot(c.Back), math.Cos(.1), 1e-9) {
				t.Fatalf("%v: turned from %v to %v", step, before, c.Back)
			}
			over = over || c.Top.Dot(c.Up) < -.9
			if !near(c.Top.Len(), 1, 1e-9) || !near(c.Back.Len(), 1, 1e-9) || !near(c.Top.Dot(c.Back), 0, 1e-9) {
				t.Fatalf("%v: the view bent: %+v", step, c)
			}
		}
		if step.dx == 0 && !over {
			t.Fatalf("%v: the view never went over the top", step)
		}
		if !near(c.Eye().Sub(c.Target).Len(), start.Distance, 1e-9) {
			t.Fatal("orbit changed the distance")
		}
		c.Reset()
		if c != start {
			t.Fatal("reset did not return to the first view")
		}
	}
	// A whole turn comes back to the same picture.
	c := testCamera()
	c.Orbit(0, 2*math.Pi)
	if c.Back.Sub(testCamera().Back).Len() > 1e-9 || c.Top.Sub(testCamera().Top).Len() > 1e-9 {
		t.Fatalf("a whole turn ended at %+v", c)
	}
}

func TestRollTurnsThePictureClockwise(t *testing.T) {
	c := testCamera()
	_, _, up := c.frame()
	p := c.Target.Add(up)
	c.Roll(math.Pi / 2)
	x, y, _, _ := c.View(100, 100).Project(p)
	if x <= 51 || !near(y, 50, 1e-9) {
		t.Fatalf("the top of the picture is at (%v, %v) after a quarter turn clockwise", x, y)
	}
	if c.Back != testCamera().Back {
		t.Fatal("roll moved the eye")
	}
}

// A view straight down is not special: it has a top and the drag works there.
func TestViewAlongTheUpAxisIsAMap(t *testing.T) {
	c := testCamera()
	c.lookFrom(Vec3{Y: 5}, Vec3{}, Vec3{Y: 1})
	if c.Back != (Vec3{Y: 1}) || c.right() != (Vec3{X: 1}) {
		t.Fatalf("from above: %+v, right %v", c, c.right())
	}
	c.lookFrom(Vec3{Y: -5}, Vec3{}, Vec3{Y: 1})
	if c.Back != (Vec3{Y: -1}) || c.right() != (Vec3{X: 1}) {
		t.Fatalf("from below: %+v, right %v", c, c.right())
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
