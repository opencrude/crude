package scene3d

import "math"

// Camera orbits a target point. Yaw turns around the up axis and Pitch tilts
// towards it; both are in radians. Distance is from the target to the eye.
// FOV is the vertical field of view in radians. The zero Camera is not
// usable: start from NewCamera or call Fit.
type Camera struct {
	Target   Vec3
	Up       Vec3
	Yaw      float64
	Pitch    float64
	Distance float64
	FOV      float64

	home pose
}

type pose struct {
	target                    Vec3
	yaw, pitch, distance, fov float64
	set                       bool
}

// maxPitch keeps the eye short of the poles, where the view direction would
// be parallel to the up axis and the orbit would flip.
const maxPitch = math.Pi/2 - 0.01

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

// lookFrom sets the orbit so that the eye is at eye and looks at target.
func (c *Camera) lookFrom(eye, target, up Vec3) {
	if u := up.Normalize(); u != (Vec3{}) {
		c.Up = u
	}
	d := eye.Sub(target)
	dist := d.Len()
	if !eye.Finite() || !target.Finite() || dist <= 0 {
		return
	}
	a, b, u := c.basis()
	d = d.Scale(1 / dist)
	c.Target, c.Distance = target, dist
	c.Pitch = clamp(math.Asin(clamp(d.Dot(u), -1, 1)), -maxPitch, maxPitch)
	c.Yaw = math.Atan2(d.Dot(b), d.Dot(a))
}

// SetHome makes the current view the one Reset returns to.
func (c *Camera) SetHome() {
	c.home = pose{target: c.Target, yaw: c.Yaw, pitch: c.Pitch, distance: c.Distance, fov: c.FOV, set: true}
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
	c.Target, c.Yaw, c.Pitch, c.Distance, c.FOV = c.home.target, c.home.yaw, c.home.pitch, c.home.distance, c.home.fov
}

// Fit centers the target in b and moves the eye back until all of b is in
// view, keeping the orbit angles. It also makes this view the home view.
func (c *Camera) Fit(b Box) {
	if c.FOV <= 0 || c.FOV >= math.Pi {
		c.FOV = DefaultFOV
	}
	if c.Up.Normalize() == (Vec3{}) {
		c.Up = Vec3{Y: 1}
	}
	c.Target = Vec3{}
	if b.Valid {
		c.Target = b.Center()
	}
	c.Distance = b.Radius() / math.Sin(c.FOV/2) * 1.05
	c.SetHome()
}

// Orbit turns the eye around the target by dx radians of yaw and dy radians
// of pitch. Pitch stops short of the poles.
func (c *Camera) Orbit(dx, dy float64) {
	c.Yaw = math.Remainder(c.Yaw+dx, 2*math.Pi)
	c.Pitch = clamp(c.Pitch+dy, -maxPitch, maxPitch)
}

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
// other, and the up axis itself. Yaw zero looks from +a.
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
	a, b, u := c.basis()
	cp := math.Cos(c.Pitch)
	d := a.Scale(cp * math.Cos(c.Yaw)).Add(b.Scale(cp * math.Sin(c.Yaw))).Add(u.Scale(math.Sin(c.Pitch)))
	return c.Target.Add(d.Scale(c.Distance))
}

// frame returns the view direction and the screen right and up directions.
func (c *Camera) frame() (forward, right, up Vec3) {
	_, _, u := c.basis()
	forward = c.Target.Sub(c.Eye()).Normalize()
	right = forward.Cross(u).Normalize()
	if right == (Vec3{}) {
		right = Vec3{X: 1}
	}
	up = right.Cross(forward)
	return forward, right, up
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
