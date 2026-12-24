package scene3d

import (
	"image"
	"image/color"
	"math"
	"runtime"
	"sync"
	"sync/atomic"
)

// Style selects how meshes are drawn.
type Style uint8

const (
	// Solid draws shaded triangles.
	Solid Style = iota
	// Wireframe draws only triangle edges.
	Wireframe
	// SolidAndWireframe draws shaded triangles with darker edges.
	SolidAndWireframe
)

// Next returns the style after s, wrapping around.
func (s Style) Next() Style { return (s + 1) % 3 }

// String returns the name of s as a user reads it.
func (s Style) String() string {
	switch s {
	case Wireframe:
		return "Wireframe"
	case SolidAndWireframe:
		return "Solid and wireframe"
	default:
		return "Solid"
	}
}

// Light is a directional light in camera coordinates (x right, y up, z into
// the screen). Direction points from the surface towards the light.
// Surfaces are lit on both sides.
type Light struct {
	Direction        Vec3
	Ambient, Diffuse float64
}

// DefaultLight is a head light above and to the left of the eye.
var DefaultLight = Light{Direction: Vec3{-0.35, 0.5, -1}, Ambient: 0.32, Diffuse: 0.72}

// MaxFramePixels is the largest frame Render returns.
const MaxFramePixels = 4096 * 4096

// Options control one frame.
type Options struct {
	// Width and Height are the requested frame size in pixels.
	Width, Height int
	// MaxPixels, when positive, bounds the frame: a larger request renders a
	// smaller frame with the same aspect, and point sizes and line widths
	// shrink with it. Callers use it to bound the cost of frames during a
	// drag.
	MaxPixels int
	// Background fills every pixel that no geometry covers. It is used as
	// given, so a zero value is transparent.
	Background color.RGBA
	Style      Style
	// Axes draws a small orientation gizmo in the lower left corner.
	Axes bool
	// Light is the light; the zero value selects DefaultLight.
	Light Light
	// Scale multiplies point sizes and line widths; 0 means 1.
	Scale float64
}

// FrameSize returns the size of the frame that Render returns for opt.
func FrameSize(opt Options) (w, h int) {
	w, h = max(1, opt.Width), max(1, opt.Height)
	limit := MaxFramePixels
	if opt.MaxPixels > 0 {
		limit = min(limit, opt.MaxPixels)
	}
	if float64(w)*float64(h) > float64(limit) {
		s := math.Sqrt(float64(limit) / (float64(w) * float64(h)))
		w, h = max(1, int(float64(w)*s)), max(1, int(float64(h)*s))
		// A subpixel side rounds up to one. The long side must then fit
		// the budget on its own, even for an extreme aspect ratio.
		w, h = min(w, limit), min(h, limit)
	}
	return w, h
}

// Renderer draws scenes. It keeps its depth buffer and scratch memory between
// frames, so one Renderer serves one view. A Renderer is not safe for
// concurrent use; it uses every CPU core inside one Render call.
type Renderer struct {
	workers int
	depth   []float32
	verts   []viewVertex
	jobs    []*renderJob
	used    int
}

// NewRenderer returns a renderer that uses all CPU cores.
func NewRenderer() *Renderer { return &Renderer{workers: runtime.GOMAXPROCS(0)} }

// SetWorkers sets how many goroutines one Render call uses; n below 1
// selects all CPU cores.
func (r *Renderer) SetWorkers(n int) {
	if n < 1 {
		n = runtime.GOMAXPROCS(0)
	}
	r.workers = n
}

// viewVertex is a mesh position in camera coordinates and, in front of the
// near plane, on screen.
type viewVertex struct {
	q      Vec3
	sx, sy float64
	ok     bool // every coordinate is finite
}

// frame is the state that the raster phase of one Render call shares.
type frame struct {
	w, h      int
	pix       []uint8
	depth     []float32
	bandH     int
	bands     int
	style     Style
	bg        [4]uint8
	lineScale float64
}

type renderJob struct {
	kind       jobKind
	item       int // mesh, line set or point set index
	base       int // first transformed vertex of this mesh
	start, end int
	tris       []screenTri
	grads      []colorGradient
	segs       []screenSeg
	points     []screenPoint
	bins       [][]int32
}

type jobKind uint8

const (
	triangleJob jobKind = iota
	segmentJob
	pointJob
)

// screenTri is a triangle on screen with positive area. Depth is 1/z,
// which is affine on screen, so larger is closer.
type screenTri struct {
	x, y                   [3]float64
	z0, dzdx, dzdy         float64
	minX, maxX, minY, maxY int32
	grad                   int32 // index in renderJob.grads, or -1
	color                  [4]uint8
	edges                  uint8 // bit i: draw the edge from vertex i to i+1
}

// colorGradient interpolates vertex colors over a triangle.
type colorGradient struct {
	c, dx, dy [3]float64 // value at (x0, y0) and slopes
}

type screenSeg struct {
	x0, y0, z0, x1, y1, z1 float64
	c0, c1                 [4]uint8
	width                  float64
	minY, maxY             int32
}

type screenPoint struct {
	x, y, z, r float64
	color      [4]uint8
}

const (
	jobTriangles = 8192
	jobItems     = 16384
)

// Render draws s through cam and returns a new image. The renderer never
// keeps or changes the image after it returns.
func (r *Renderer) Render(s *Scene, cam Camera, opt Options) *image.RGBA {
	if r.workers <= 0 {
		r.workers = runtime.GOMAXPROCS(0)
	}
	w, h := FrameSize(opt)
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	if cap(r.depth) < w*h {
		r.depth = make([]float32, w*h)
	}
	scale := opt.Scale
	if scale <= 0 {
		scale = 1
	}
	scale *= float64(h) / float64(max(1, opt.Height))
	f := &frame{w: w, h: h, pix: img.Pix, depth: r.depth[:w*h], style: opt.Style, lineScale: scale,
		bg: [4]uint8{opt.Background.R, opt.Background.G, opt.Background.B, opt.Background.A}}
	f.bandH = max(8, (h+r.workers*6-1)/(r.workers*6))
	f.bands = (h + f.bandH - 1) / f.bandH
	view := cam.View(w, h)
	light := opt.Light
	if light == (Light{}) {
		light = DefaultLight
	}
	light.Direction = light.Direction.Normalize()

	r.used = 0
	if s != nil {
		r.transform(s, view)
		r.planJobs(s)
		jobs := r.jobs[:r.used]
		r.parallel(len(jobs), func(i int) { r.setup(s, jobs[i], view, f, light) })
	}
	jobs := r.jobs[:r.used]
	r.parallel(f.bands, func(b int) { f.rasterBand(b, jobs) })
	if opt.Axes {
		drawAxes(f, view)
	}
	return img
}

// parallel runs fn(0..n-1) on up to r.workers goroutines.
func (r *Renderer) parallel(n int, fn func(int)) {
	workers := min(r.workers, n)
	if workers <= 1 {
		for i := range n {
			fn(i)
		}
		return
	}
	var next atomic.Int64
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for {
				i := int(next.Add(1)) - 1
				if i >= n {
					return
				}
				fn(i)
			}
		})
	}
	wg.Wait()
}

// transform moves every mesh position into camera coordinates once.
func (r *Renderer) transform(s *Scene, view View) {
	total := 0
	for _, m := range s.Meshes {
		total += len(m.Positions)
	}
	if cap(r.verts) < total {
		r.verts = make([]viewVertex, total)
	}
	r.verts = r.verts[:total]
	type span struct {
		mesh, start, base int
	}
	var spans []span
	base := 0
	for mi, m := range s.Meshes {
		for start := 0; start < len(m.Positions); start += jobItems {
			spans = append(spans, span{mi, start, base})
		}
		base += len(m.Positions)
	}
	near := view.Near()
	r.parallel(len(spans), func(i int) {
		sp := spans[i]
		pos := s.Meshes[sp.mesh].Positions
		end := min(len(pos), sp.start+jobItems)
		out := r.verts[sp.base+sp.start : sp.base+end]
		for k, p := range pos[sp.start:end] {
			q := view.Camera(p)
			v := viewVertex{q: q, ok: q.Finite()}
			if v.ok && q.Z >= near {
				v.sx, v.sy = view.Screen(q)
			}
			out[k] = v
		}
	})
}

func (r *Renderer) job() *renderJob {
	if r.used == len(r.jobs) {
		r.jobs = append(r.jobs, &renderJob{})
	}
	j := r.jobs[r.used]
	r.used++
	return j
}

// planJobs splits the scene into independent setup jobs.
func (r *Renderer) planJobs(s *Scene) {
	base := 0
	for mi, m := range s.Meshes {
		for start := 0; start < len(m.Triangles); start += jobTriangles {
			j := r.job()
			j.base = base
			j.kind, j.item, j.start, j.end = triangleJob, mi, start, min(len(m.Triangles), start+jobTriangles)
		}
		base += len(m.Positions)
	}
	for li, l := range s.Lines {
		for start := 0; start < len(l.Segments); start += jobItems {
			j := r.job()
			j.kind, j.item, j.start, j.end = segmentJob, li, start, min(len(l.Segments), start+jobItems)
		}
	}
	for pi, p := range s.Points {
		for start := 0; start < len(p.Positions); start += jobItems {
			j := r.job()
			j.kind, j.item, j.start, j.end = pointJob, pi, start, min(len(p.Positions), start+jobItems)
		}
	}
}

func (r *Renderer) setup(s *Scene, j *renderJob, view View, f *frame, light Light) {
	if cap(j.bins) < f.bands {
		j.bins = make([][]int32, f.bands)
	}
	j.bins = j.bins[:f.bands]
	for b := range j.bins {
		j.bins[b] = j.bins[b][:0]
	}
	j.tris, j.grads, j.segs, j.points = j.tris[:0], j.grads[:0], j.segs[:0], j.points[:0]
	switch j.kind {
	case triangleJob:
		m := s.Meshes[j.item]
		setupTriangles(j, m, r.verts[j.base:j.base+len(m.Positions)], view, f, light)
	case segmentJob:
		setupSegments(j, s.Lines[j.item], view, f)
	case pointJob:
		setupPoints(j, s.Points[j.item], view, f)
	}
}

// clipVertex is a polygon corner during near-plane clipping. edge reports
// whether the polygon side from this corner to the next is part of an
// original triangle edge.
type clipVertex struct {
	q    Vec3
	c    [3]float64
	edge bool
}

func setupTriangles(j *renderJob, m *Mesh, verts []viewVertex, view View, f *frame, light Light) {
	near := view.Near()
	n := uint32(len(verts))
	var poly, out [8]clipVertex
	for t := j.start; t < j.end; t++ {
		ix := m.Triangles[t]
		if ix[0] >= n || ix[1] >= n || ix[2] >= n {
			continue
		}
		a, b, c := &verts[ix[0]], &verts[ix[1]], &verts[ix[2]]
		if !a.ok || !b.ok || !c.ok {
			continue
		}
		inA, inB, inC := a.q.Z >= near, b.q.Z >= near, c.q.Z >= near
		if !inA && !inB && !inC {
			continue
		}
		// fillTriangle samples pixel centers. If either projected interval
		// misses every sample, no pixel can survive. Edges have a separate
		// coverage rule, and clipped vertices do not yet have projections.
		if f.style == Solid && inA && inB && inC &&
			(!coversSample(a.sx, b.sx, c.sx, f.w) || !coversSample(a.sy, b.sy, c.sy, f.h)) {
			continue
		}
		normal := b.q.Sub(a.q).Cross(c.q.Sub(a.q)).Normalize()
		if normal == (Vec3{}) {
			continue
		}
		shade := light.Ambient + light.Diffuse*math.Abs(normal.Dot(light.Direction))
		shade = min(shade, 1.2)
		shades := [3]float64{shade, shade, shade}
		if len(m.Normals) == len(verts) {
			for k := range 3 {
				if vn := m.Normals[ix[k]]; vn != (Vec3{}) {
					cam := Vec3{vn.Dot(view.right), vn.Dot(view.up), vn.Dot(view.forward)}
					shades[k] = min(light.Ambient+light.Diffuse*math.Abs(cam.Dot(light.Direction)), 1.2)
				}
			}
		}
		var colors [3][3]float64
		vertexColored := false
		switch {
		case len(m.FaceColors) == len(m.Triangles):
			fc := m.FaceColors[t]
			colors[0] = [3]float64{float64(fc.R), float64(fc.G), float64(fc.B)}
			colors[1], colors[2] = colors[0], colors[0]
		case len(m.VertexColors) == len(verts):
			for k := range 3 {
				vc := m.VertexColors[ix[k]]
				colors[k] = [3]float64{float64(vc.R), float64(vc.G), float64(vc.B)}
			}
			vertexColored = colors[0] != colors[1] || colors[0] != colors[2]
		default:
			base := m.Color
			if base == (color.RGBA{}) {
				base = defaultMeshColor
			}
			colors[0] = [3]float64{float64(base.R), float64(base.G), float64(base.B)}
			colors[1], colors[2] = colors[0], colors[0]
		}
		for k := range colors {
			for ch := range 3 {
				colors[k][ch] *= shades[k]
			}
		}
		if shades[0] != shades[1] || shades[0] != shades[2] {
			vertexColored = true
		}
		if inA && inB && inC {
			emitTriangle(j, f, [3]float64{a.sx, b.sx, c.sx}, [3]float64{a.sy, b.sy, c.sy},
				[3]float64{1 / a.q.Z, 1 / b.q.Z, 1 / c.q.Z}, colors, vertexColored, 7)
			continue
		}
		poly[0] = clipVertex{a.q, colors[0], true}
		poly[1] = clipVertex{b.q, colors[1], true}
		poly[2] = clipVertex{c.q, colors[2], true}
		k := clipNear(poly[:3], out[:0], near)
		for i := 1; i+1 < len(k); i++ {
			v0, v1, v2 := k[0], k[i], k[i+1]
			var xs, ys, zs [3]float64
			for idx, v := range [3]clipVertex{v0, v1, v2} {
				xs[idx], ys[idx] = view.Screen(v.q)
				zs[idx] = 1 / v.q.Z
			}
			var edges uint8
			if i == 1 && v0.edge {
				edges |= 1
			}
			if v1.edge {
				edges |= 2
			}
			if i+2 == len(k) && v2.edge {
				edges |= 4
			}
			emitTriangle(j, f, xs, ys, zs, [3][3]float64{v0.c, v1.c, v2.c}, vertexColored, edges)
		}
	}
}

// clipNear clips a convex polygon to the half space in front of the near
// plane (Sutherland–Hodgman).
func clipNear(in, out []clipVertex, near float64) []clipVertex {
	for i := range in {
		p, n := in[i], in[(i+1)%len(in)]
		pIn, nIn := p.q.Z >= near, n.q.Z >= near
		if pIn {
			out = append(out, p)
		}
		if pIn != nIn {
			t := (near - p.q.Z) / (n.q.Z - p.q.Z)
			x := clipVertex{q: p.q.Lerp(n.q, t)}
			x.q.Z = near
			for ch := range 3 {
				x.c[ch] = p.c[ch] + (n.c[ch]-p.c[ch])*t
			}
			// Entering, the rest of the side is original; leaving, the next
			// side runs along the near plane.
			x.edge = !pIn && p.edge
			out = append(out, x)
		}
	}
	return out
}

func pack(c [3]float64) [4]uint8 {
	return [4]uint8{uint8(clamp(c[0], 0, 255)), uint8(clamp(c[1], 0, 255)), uint8(clamp(c[2], 0, 255)), 255}
}

func coversSample(a, b, c float64, limit int) bool {
	lo, hi := min(a, b, c)-.5, max(a, b, c)-.5
	return hi >= 0 && lo < float64(limit) && math.Ceil(lo) <= hi
}

func emitTriangle(j *renderJob, f *frame, x, y, z [3]float64, colors [3][3]float64, vertexColored bool, edges uint8) {
	area := (x[1]-x[0])*(y[2]-y[0]) - (x[2]-x[0])*(y[1]-y[0])
	if !(math.Abs(area) > 1e-12) { // also rejects NaN
		return
	}
	if area < 0 {
		x[1], x[2] = x[2], x[1]
		y[1], y[2] = y[2], y[1]
		z[1], z[2] = z[2], z[1]
		colors[1], colors[2] = colors[2], colors[1]
		edges = edges&2 | (edges&1)<<2 | (edges&4)>>2
		area = -area
	}
	minX := math.Floor(min(x[0], min(x[1], x[2])))
	maxX := math.Ceil(max(x[0], max(x[1], x[2])))
	minY := math.Floor(min(y[0], min(y[1], y[2])))
	maxY := math.Ceil(max(y[0], max(y[1], y[2])))
	if maxX < 0 || maxY < 0 || minX >= float64(f.w) || minY >= float64(f.h) {
		return
	}
	t := screenTri{x: x, y: y, z0: z[0], grad: -1, edges: edges,
		minX: int32(max(minX, 0)), maxX: int32(min(maxX, float64(f.w-1))),
		minY: int32(max(minY, 0)), maxY: int32(min(maxY, float64(f.h-1)))}
	ex1, ey1, ex2, ey2 := x[1]-x[0], y[1]-y[0], x[2]-x[0], y[2]-y[0]
	plane := func(v0, v1, v2 float64) (dx, dy float64) {
		return ((v1-v0)*ey2 - (v2-v0)*ey1) / area, ((v2-v0)*ex1 - (v1-v0)*ex2) / area
	}
	t.dzdx, t.dzdy = plane(z[0], z[1], z[2])
	avg := [3]float64{}
	for ch := range 3 {
		avg[ch] = (colors[0][ch] + colors[1][ch] + colors[2][ch]) / 3
	}
	t.color = pack(avg)
	if vertexColored {
		g := colorGradient{c: colors[0]}
		for ch := range 3 {
			g.dx[ch], g.dy[ch] = plane(colors[0][ch], colors[1][ch], colors[2][ch])
		}
		t.grad = int32(len(j.grads))
		j.grads = append(j.grads, g)
	}
	index := int32(len(j.tris))
	j.tris = append(j.tris, t)
	for b := int(t.minY) / f.bandH; b <= int(t.maxY)/f.bandH; b++ {
		j.bins[b] = append(j.bins[b], index)
	}
}

func colorAt(colors []color.RGBA, i uint32, fallback color.RGBA) [4]uint8 {
	c := fallback
	if int(i) < len(colors) {
		c = colors[i]
	}
	if c == (color.RGBA{}) {
		c = defaultMeshColor
	}
	return [4]uint8{c.R, c.G, c.B, 255}
}

func setupSegments(j *renderJob, l *LineSet, view View, f *frame) {
	near := view.Near()
	width := l.Width
	if width <= 0 {
		width = 2
	}
	width = max(1, width*f.lineScale)
	n := uint32(len(l.Vertices))
	for s := j.start; s < j.end; s++ {
		seg := l.Segments[s]
		if seg[0] >= n || seg[1] >= n {
			continue
		}
		p0, p1 := view.Camera(l.Vertices[seg[0]]), view.Camera(l.Vertices[seg[1]])
		if !p0.Finite() || !p1.Finite() || p0.Z < near && p1.Z < near {
			continue
		}
		c0, c1 := colorAt(l.Colors, seg[0], l.Color), colorAt(l.Colors, seg[1], l.Color)
		if p0.Z < near {
			t := (near - p0.Z) / (p1.Z - p0.Z)
			p0 = p0.Lerp(p1, t)
			p0.Z = near
			c0 = lerpColor(c0, c1, t)
		} else if p1.Z < near {
			t := (near - p1.Z) / (p0.Z - p1.Z)
			p1 = p1.Lerp(p0, t)
			p1.Z = near
			c1 = lerpColor(c1, c0, t)
		}
		x0, y0 := view.Screen(p0)
		x1, y1 := view.Screen(p1)
		sg := screenSeg{x0: x0, y0: y0, z0: 1 / p0.Z, x1: x1, y1: y1, z1: 1 / p1.Z, c0: c0, c1: c1, width: width}
		if !clipSegment(&sg, f) {
			continue
		}
		index := int32(len(j.segs))
		j.segs = append(j.segs, sg)
		for b := int(sg.minY) / f.bandH; b <= int(sg.maxY)/f.bandH; b++ {
			j.bins[b] = append(j.bins[b], index)
		}
	}
}

func lerpColor(a, b [4]uint8, t float64) [4]uint8 {
	var out [4]uint8
	for i := range out {
		out[i] = uint8(clamp(float64(a[i])+(float64(b[i])-float64(a[i]))*t, 0, 255))
	}
	return out
}

// clipSegment clips the segment to the frame grown by its width
// (Liang–Barsky) and sets its row range. Depth is affine on screen, so it
// interpolates linearly.
func clipSegment(s *screenSeg, f *frame) bool {
	pad := s.width + 1
	minX, minY, maxX, maxY := -pad, -pad, float64(f.w)+pad, float64(f.h)+pad
	dx, dy := s.x1-s.x0, s.y1-s.y0
	t0, t1 := 0.0, 1.0
	for _, edge := range [4][2]float64{{-dx, s.x0 - minX}, {dx, maxX - s.x0}, {-dy, s.y0 - minY}, {dy, maxY - s.y0}} {
		p, q := edge[0], edge[1]
		if p == 0 {
			if q < 0 {
				return false
			}
			continue
		}
		r := q / p
		if p < 0 {
			t0 = max(t0, r)
		} else {
			t1 = min(t1, r)
		}
		if t0 > t1 {
			return false
		}
	}
	x0, y0, z0 := s.x0+t0*dx, s.y0+t0*dy, s.z0+t0*(s.z1-s.z0)
	x1, y1, z1 := s.x0+t1*dx, s.y0+t1*dy, s.z0+t1*(s.z1-s.z0)
	c0, c1 := lerpColor(s.c0, s.c1, t0), lerpColor(s.c0, s.c1, t1)
	s.x0, s.y0, s.z0, s.x1, s.y1, s.z1, s.c0, s.c1 = x0, y0, z0, x1, y1, z1, c0, c1
	half := s.width / 2
	lo := math.Floor(min(y0, y1) - half - 1)
	hi := math.Ceil(max(y0, y1) + half + 1)
	if hi < 0 || lo >= float64(f.h) || !(lo <= hi) {
		return false
	}
	s.minY, s.maxY = int32(max(lo, 0)), int32(min(hi, float64(f.h-1)))
	return true
}

func setupPoints(j *renderJob, p *PointSet, view View, f *frame) {
	for i := j.start; i < j.end; i++ {
		x, y, z, ok := view.Project(p.Positions[i])
		if !ok {
			continue
		}
		size := p.Size
		if i < len(p.Sizes) && p.Sizes[i] > 0 {
			size = p.Sizes[i]
		}
		if size <= 0 {
			size = 6
		}
		r := max(.5, size*f.lineScale/2)
		if !(x+r >= 0 && y+r >= 0 && x-r < float64(f.w) && y-r < float64(f.h)) {
			continue
		}
		index := int32(len(j.points))
		j.points = append(j.points, screenPoint{x: x, y: y, z: 1 / z, r: r, color: colorAt(p.Colors, uint32(i), p.Color)})
		lo, hi := int(max(0, y-r)), int(min(float64(f.h-1), y+r))
		for b := lo / f.bandH; b <= hi/f.bandH; b++ {
			j.bins[b] = append(j.bins[b], index)
		}
	}
}
