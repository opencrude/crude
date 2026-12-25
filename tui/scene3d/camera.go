package scene3d

import "math"

// Camera looks at a target point from any side. Back is the direction from the
// target to the eye and Top is the direction that points up on the screen; both
// have length 1 and are perpendicular. No direction is special, so the view
// turns without a limit. Up is the scene's own up axis: it only sets the first
// view. Distance is from the target to the eye. FOV is the vertical field of
// view in radians. The zero Camera is not usable: start from NewCamera or call
// Fit.
type Camera struct {
	Target   Vec3
	Up       Vec3
	Back     Vec3
	Top      Vec3
	Distance float64
	FOV      float64

	home pose
}

type pose struct {
	target, back, top Vec3
	distance, fov     float64
	set               bool
}

// DefaultFOV is the vertical field of view of a new camera.
const DefaultFOV = 40 * math.Pi / 180

// NewCamera returns a camera that shows all of s: the view s asks for when it
// has one, else a three-quarter view. Reset returns to this view.
func NewCamera(s *Scene) Camera {
	c := Camera{Up: s.UpAxis(), FOV: DefaultFOV}
	c.Fit(s.Bounds())
	// The three-quarter view of Plotly: the eye on the (1, 1, 1) diagonal.
	c.lookFrom(c.Target.Add(Vec3{1, 1, 1}.Normalize().Scale(c.Distance)), c.Target, c.Up)
	if s != nil && s.Camera != nil {
		c.lookFrom(s.Camera.Eye, s.Camera.Target, s.Camera.Up)
	}
	c.SetHome()
	return c
}

// lookFrom puts the eye at eye, looking at target with up at the top.
func (c *Camera) lookFrom(eye, target, up Vec3) {
	if u := up.Normalize(); u != (Vec3{}) {
		c.Up = u
	}
	d := eye.Sub(target)
	dist := d.Len()
	if !eye.Finite() || !target.Finite() || dist <= 0 {
		return
	}
	c.Target, c.Distance = target, dist
	c.face(d.Scale(1 / dist))
}

// face looks along -back with the scene's up axis at the top. A view straight
// along the up axis has no such top; it gets the one that a map has.
func (c *Camera) face(back Vec3) {
	_, b, u := c.basis()
	c.Back = back
	c.Top = u.Sub(back.Scale(u.Dot(back)))
	if c.Top.Len() < 1e-6 {
		c.Top = b.Scale(math.Copysign(1, u.Dot(back)))
		c.Top = c.Top.Sub(back.Scale(c.Top.Dot(back)))
	}
	c.Top = c.Top.Normalize()
}

// SetHome makes the current view the one Reset returns to.
func (c *Camera) SetHome() {
	c.home = pose{target: c.Target, back: c.Back, top: c.Top, distance: c.Distance, fov: c.FOV, set: true}
}

// Rehome keeps the view of c and takes the home view of fresh, so that
// Reset shows a changed scene from its new first view. fresh is usually
// NewCamera of the changed scene.
func (c *Camera) Rehome(fresh Camera) { c.home = fresh.home }

// Reset returns to the view of the last SetHome, Fit or NewCamera.
func (c *Camera) Reset() {
	if !c.home.set {
		return
	}
	c.Target, c.Back, c.Top, c.Distance, c.FOV = c.home.target, c.home.back, c.home.top, c.home.distance, c.home.fov
}

// Fit centers the target in b and moves the eye back until all of b is in
// view, keeping the view direction. It also makes this view the home view.
func (c *Camera) Fit(b Box) {
	if c.FOV <= 0 || c.FOV >= math.Pi {
		c.FOV = DefaultFOV
	}
	if c.Up.Normalize() == (Vec3{}) {
		c.Up = Vec3{Y: 1}
	}
	if c.Back == (Vec3{}) {
		a, _, _ := c.basis()
		c.face(a)
	}
	c.Target = Vec3{}
	if b.Valid {
		c.Target = b.Center()
	}
	c.Distance = b.Radius() / math.Sin(c.FOV/2) * 1.05
	c.SetHome()
}

// Orbit moves the eye around the target by dx radians to the right and dy
// radians up, as the screen shows them now. The view turns about the axis
// across that direction, whatever the scene's up axis is.
func (c *Camera) Orbit(dx, dy float64) {
	angle := math.Hypot(dx, dy)
	if angle == 0 || math.IsNaN(angle) || math.IsInf(angle, 0) {
		return
	}
	along := c.right().Scale(dx / angle).Add(c.Top.Scale(dy / angle))
	sin, cos := math.Sincos(angle)
	back := c.Back.Scale(cos).Add(along.Scale(sin))
	turned := along.Scale(cos).Sub(c.Back.Scale(sin))
	c.set(back, c.Top.Add(turned.Sub(along).Scale(c.Top.Dot(along))))
}

// Roll turns the picture clockwise by angle radians.
func (c *Camera) Roll(angle float64) {
	if math.IsNaN(angle) || math.IsInf(angle, 0) {
		return
	}
	sin, cos := math.Sincos(angle)
	c.set(c.Back, c.Top.Scale(cos).Sub(c.right().Scale(sin)))
}

// set stores a turned view. Rounding errors of many small turns must not bend
// the picture, so the two directions are made perpendicular again.
func (c *Camera) set(back, top Vec3) {
	c.Back = back.Normalize()
	c.Top = top.Sub(c.Back.Scale(top.Dot(c.Back))).Normalize()
}

// right is the direction that points right on the screen.
func (c *Camera) right() Vec3 { return c.Top.Cross(c.Back) }

// Zoom moves the eye towards the target by factor: 2 halves the distance and
// 0.5 doubles it.
func (c *Camera) Zoom(factor float64) {
	if factor <= 0 || math.IsNaN(factor) || math.IsInf(factor, 0) {
		return
	}
	c.Distance = clamp(c.Distance/factor, c.minDistance(), c.maxDistance())
}

// ZoomAt zooms by factor and keeps the point on the target plane under the
// screen pixel (x, y) of a w × h view in place.
func (c *Camera) ZoomAt(factor, x, y float64, w, h int) {
	before := c.Distance
	c.Zoom(factor)
	if w <= 0 || h <= 0 || before <= 0 {
		return
	}
	// The pointer offset on the target plane scales with the distance.
	k := c.pixelSize(h, before)
	_, right, up := c.frame()
	offset := right.Scale((x - float64(w)/2) * k).Add(up.Scale(-(y - float64(h)/2) * k))
	c.Target = c.Target.Add(offset.Scale(1 - c.Distance/before))
}

// Pan moves the target by dx, dy screen pixels of a w × h view, so that the
// point under a dragging pointer stays under it.
func (c *Camera) Pan(dx, dy float64, w, h int) {
	if w <= 0 || h <= 0 {
		return
	}
	k := c.pixelSize(h, c.Distance)
	_, right, up := c.frame()
	c.Target = c.Target.Sub(right.Scale(dx * k)).Add(up.Scale(dy * k))
}

// pixelSize is the scene length that one pixel covers on the target plane.
func (c *Camera) pixelSize(h int, distance float64) float64 {
	return 2 * distance * math.Tan(c.fov()/2) / float64(h)
}

// Size is how large the camera shows its target, 1 at the first view, with the
// least and the most that Zoom gives.
func (c *Camera) Size() (now, least, most float64) {
	home := c.home.distance
	if !c.home.set || home <= 0 {
		home = c.Distance
	}
	return home / c.Distance, home / c.maxDistance(), home / c.minDistance()
}

func (c *Camera) minDistance() float64 {
	if c.home.set && c.home.distance > 0 {
		return c.home.distance * 1e-4
	}
	return 1e-9
}

func (c *Camera) maxDistance() float64 {
	if c.home.set && c.home.distance > 0 {
		return c.home.distance * 1e3
	}
	return math.MaxFloat64 / 4
}

func (c *Camera) fov() float64 {
	if c.FOV <= 0 || c.FOV >= math.Pi {
		return DefaultFOV
	}
	return c.FOV
}

// basis returns two directions perpendicular to the up axis and to each
// other, and the up axis itself.
func (c *Camera) basis() (a, b, u Vec3) {
	u = c.Up.Normalize()
	if u == (Vec3{}) {
		u = Vec3{Y: 1}
	}
	ref := Vec3{X: 1}
	if math.Abs(u.X) > .9 {
		ref = Vec3{Y: 1}
	}
	a = ref.Sub(u.Scale(ref.Dot(u))).Normalize()
	b = u.Cross(a)
	return a, b, u
}

// Eye returns the position of the eye.
func (c *Camera) Eye() Vec3 {
	return c.Target.Add(c.Back.Scale(c.Distance))
}

// frame returns the view direction and the screen right and up directions.
func (c *Camera) frame() (forward, right, up Vec3) {
	return c.Back.Scale(-1), c.right(), c.Top
}

// View maps scene coordinates to camera coordinates: x right, y up and z the
// distance in front of the eye.
type View struct {
	eye, right, up, forward Vec3
	focal                   float64 // pixels per unit at depth 1
	cx, cy                  float64
	near                    float64
}

// View returns the projection of c into a w × h pixel image.
func (c *Camera) View(w, h int) View {
	forward, right, up := c.frame()
	w, h = max(1, w), max(1, h)
	return View{
		eye: c.Eye(), right: right, up: up, forward: forward,
		focal: float64(h) / 2 / math.Tan(c.fov()/2),
		cx:    float64(w) / 2, cy: float64(h) / 2,
		near: max(c.Distance*1e-3, 1e-9),
	}
}

// Camera returns p in camera coordinates.
func (v View) Camera(p Vec3) Vec3 {
	d := p.Sub(v.eye)
	return Vec3{d.Dot(v.right), d.Dot(v.up), d.Dot(v.forward)}
}

// Screen projects a point in camera coordinates to pixel coordinates. The
// point must be in front of the near plane.
func (v View) Screen(q Vec3) (x, y float64) {
	return v.cx + q.X*v.focal/q.Z, v.cy - q.Y*v.focal/q.Z
}

// Near returns the distance of the near clipping plane.
func (v View) Near() float64 { return v.near }

// Project returns the pixel position and depth of p, and false when p is
// behind the near plane.
func (v View) Project(p Vec3) (x, y, depth float64, ok bool) {
	q := v.Camera(p)
	if q.Z < v.near || !q.Finite() {
		return 0, 0, q.Z, false
	}
	x, y = v.Screen(q)
	return x, y, q.Z, true
}

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
