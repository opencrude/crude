package scene3d

import "math"

// Depth tests compare 1/z, so a larger value is closer. Lines and edges get
// a small relative bias so that they win over the surface they lie on.
const lineDepthBias = 1.0 + 1.0/512

// rasterBand draws the rows of band b: background, triangles, triangle
// edges, line segments and points, in that order. Bands own disjoint rows of
// the image and depth buffer.
func (f *frame) rasterBand(b int, jobs []*renderJob) {
	y0, y1 := b*f.bandH, min(f.h, (b+1)*f.bandH)
	if y0 >= y1 {
		return
	}
	row := f.pix[y0*f.w*4 : (y0+1)*f.w*4]
	for x := 0; x < f.w; x++ {
		copy(row[x*4:x*4+4], f.bg[:])
	}
	for y := y0 + 1; y < y1; y++ {
		copy(f.pix[y*f.w*4:(y+1)*f.w*4], row)
	}
	clear(f.depth[y0*f.w : y1*f.w])
	if f.style != Wireframe {
		for _, j := range jobs {
			if j.kind != triangleJob {
				continue
			}
			for _, i := range j.bins[b] {
				f.fillTriangle(&j.tris[i], j.grads, y0, y1)
			}
		}
	}
	if f.style != Solid {
		for _, j := range jobs {
			if j.kind != triangleJob {
				continue
			}
			for _, i := range j.bins[b] {
				f.triangleEdges(&j.tris[i], y0, y1)
			}
		}
	}
	for _, j := range jobs {
		switch j.kind {
		case segmentJob:
			for _, i := range j.bins[b] {
				s := &j.segs[i]
				f.line(s.x0, s.y0, s.z0, s.x1, s.y1, s.z1, s.c0, s.c1, s.width, y0, y1)
			}
		case pointJob:
			for _, i := range j.bins[b] {
				f.disc(&j.points[i], y0, y1)
			}
		}
	}
}

// fillTriangle fills the pixels whose centers are inside t. Each row covers
// the span where all three edge functions are nonnegative. Two triangles that
// share an edge compute the same bound for it, so no pixel falls between them.
func (f *frame) fillTriangle(t *screenTri, grads []colorGradient, y0, y1 int) {
	ys, ye := max(int(t.minY), y0), min(int(t.maxY), y1-1)
	var a, b, c [3]float64
	for i := range 3 {
		k := (i + 1) % 3
		a[i] = t.y[i] - t.y[k]
		b[i] = t.x[k] - t.x[i]
		c[i] = t.x[i]*t.y[k] - t.x[k]*t.y[i]
	}
	var g *colorGradient
	if t.grad >= 0 {
		g = &grads[t.grad]
	}
	w := f.w
	for y := ys; y <= ye; y++ {
		py := float64(y) + .5
		lo, hi := math.Inf(-1), math.Inf(1)
		empty := false
		for i := range 3 {
			v := b[i]*py + c[i]
			switch {
			case a[i] > 0:
				lo = max(lo, -v/a[i])
			case a[i] < 0:
				hi = min(hi, -v/a[i])
			case v < 0:
				empty = true
			}
		}
		if empty || !(lo <= hi) {
			continue
		}
		xs := max(int(t.minX), int(math.Ceil(max(lo-.5, float64(t.minX)-1))))
		xe := min(int(t.maxX), int(math.Floor(min(hi-.5, float64(t.maxX)+1))))
		if xs > xe {
			continue
		}
		fx := float64(xs) + .5 - t.x[0]
		fy := py - t.y[0]
		z := t.z0 + t.dzdx*fx + t.dzdy*fy
		dz := t.dzdx
		depth := f.depth[y*w+xs : y*w+xe+1]
		pix := f.pix[(y*w+xs)*4 : (y*w+xe+1)*4]
		if g == nil {
			col := t.color
			for x := range depth {
				if zf := float32(z); zf > depth[x] {
					depth[x] = zf
					p := pix[x*4 : x*4+4 : x*4+4]
					p[0], p[1], p[2], p[3] = col[0], col[1], col[2], col[3]
				}
				z += dz
			}
			continue
		}
		cr := g.c[0] + g.dx[0]*fx + g.dy[0]*fy
		cg := g.c[1] + g.dx[1]*fx + g.dy[1]*fy
		cb := g.c[2] + g.dx[2]*fx + g.dy[2]*fy
		for x := range depth {
			if zf := float32(z); zf > depth[x] {
				depth[x] = zf
				p := pix[x*4 : x*4+4 : x*4+4]
				p[0], p[1], p[2], p[3] = channel(cr), channel(cg), channel(cb), 255
			}
			z += dz
			cr += g.dx[0]
			cg += g.dx[1]
			cb += g.dx[2]
		}
	}
}

func channel(v float64) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(v)
}

// triangleEdges draws the original edges of t. Over a surface the edges are
// darker than it; alone they take the surface color.
func (f *frame) triangleEdges(t *screenTri, y0, y1 int) {
	col := t.color
	if f.style == SolidAndWireframe {
		for i := range 3 {
			col[i] = uint8(float64(col[i]) * .45)
		}
	}
	z := func(x, y float64) float64 { return t.z0 + t.dzdx*(x-t.x[0]) + t.dzdy*(y-t.y[0]) }
	for i := range 3 {
		if t.edges&(1<<i) == 0 {
			continue
		}
		k := (i + 1) % 3
		ax, ay, bx, by := t.x[i], t.y[i], t.x[k], t.y[k]
		if max(ay, by) < float64(y0)-1 || min(ay, by) > float64(y1)+1 {
			continue
		}
		f.line(ax, ay, z(ax, ay), bx, by, z(bx, by), col, col, 1, y0, y1)
	}
}

// pixelRange clips integral endpoints to [lo, hi) before conversion to int.
// Huge projected coordinates and indeterminate spans must not become indices.
func pixelRange(start, end float64, lo, hi int) (int, int) {
	start, end = max(float64(lo), start), min(float64(hi), end)
	if !(start < end) {
		return 0, 0
	}
	return int(start), int(end)
}

// line draws a segment of the given pixel width into rows y0..y1-1 with a
// depth test. It steps along the major axis one pixel at a time.
func (f *frame) line(x0, y0, z0, x1, y1, z1 float64, c0, c1 [4]uint8, width float64, rowLo, rowHi int) {
	dx, dy := x1-x0, y1-y0
	// Width comes from the figure and may exceed even the integer range.
	// Intersect a stroke with this band before converting or visiting pixels.
	span := max(1, math.Round(width))
	before, after := math.Floor((span-1)/2), math.Floor(span/2)+1
	gradient := c0 != c1
	plot := func(x, y int, z float64, t float64) {
		if x < 0 || x >= f.w || y < rowLo || y >= rowHi {
			return
		}
		i := y*f.w + x
		if float32(z*lineDepthBias) < f.depth[i] {
			return
		}
		f.depth[i] = float32(z)
		col := c0
		if gradient {
			col = lerpColor(c0, c1, t)
		}
		p := f.pix[i*4 : i*4+4 : i*4+4]
		p[0], p[1], p[2], p[3] = col[0], col[1], col[2], col[3]
	}
	if math.Abs(dy) >= math.Abs(dx) {
		if dy == 0 {
			plot(int(math.Floor(x0)), int(math.Floor(y0)), z0, 0)
			return
		}
		start, end := pixelRange(math.Ceil(min(y0, y1)-.5), math.Floor(max(y0, y1)-.5)+1, rowLo, rowHi)
		for y := start; y < end; y++ {
			t := (float64(y) + .5 - y0) / dy
			x := math.Floor(x0 + t*dx)
			z := z0 + t*(z1-z0)
			if span == 1 {
				plot(int(x), y, z, t)
				continue
			}
			lo, hi := pixelRange(x-before, x+after, 0, f.w)
			for col := lo; col < hi; col++ {
				plot(col, y, z, t)
			}
		}
		return
	}
	// X-major: only the columns whose rows can reach this band.
	tLo, tHi := 0.0, 1.0
	if dy != 0 {
		ta := (float64(rowLo) - span - y0) / dy
		tb := (float64(rowHi) + span - y0) / dy
		tLo, tHi = max(0, min(ta, tb)), min(1, max(ta, tb))
		if tLo > tHi {
			return
		}
	} else if y0 < float64(rowLo)-span || y0 > float64(rowHi)+span {
		return
	}
	xa, xb := x0+tLo*dx, x0+tHi*dx
	start, end := pixelRange(math.Ceil(min(xa, xb)-.5), math.Floor(max(xa, xb)-.5)+1, 0, f.w)
	for x := start; x < end; x++ {
		t := (float64(x) + .5 - x0) / dx
		y := math.Floor(y0 + t*dy)
		z := z0 + t*(z1-z0)
		if span == 1 {
			plot(x, int(y), z, t)
			continue
		}
		lo, hi := pixelRange(y-before, y+after, rowLo, rowHi)
		for row := lo; row < hi; row++ {
			plot(x, row, z, t)
		}
	}
}

// disc fills a round point with a depth test.
func (f *frame) disc(p *screenPoint, y0, y1 int) {
	if p.r < .75 {
		x, y := int(math.Floor(p.x)), int(math.Floor(p.y))
		if x >= 0 && x < f.w && y >= y0 && y < y1 {
			f.setPixel(x, y, p.z, p.color)
		}
		return
	}
	ys, ye := pixelRange(math.Ceil(p.y-p.r-.5), math.Floor(p.y+p.r-.5)+1, y0, y1)
	r2 := p.r * p.r
	for y := ys; y < ye; y++ {
		dy := float64(y) + .5 - p.y
		half := math.Sqrt(max(0, r2-dy*dy))
		xs, xe := pixelRange(math.Ceil(p.x-half-.5), math.Floor(p.x+half-.5)+1, 0, f.w)
		for x := xs; x < xe; x++ {
			f.setPixel(x, y, p.z, p.color)
		}
	}
}

func (f *frame) setPixel(x, y int, z float64, col [4]uint8) {
	i := y*f.w + x
	if float32(z) < f.depth[i] {
		return
	}
	f.depth[i] = float32(z)
	p := f.pix[i*4 : i*4+4 : i*4+4]
	p[0], p[1], p[2], p[3] = col[0], col[1], col[2], col[3]
}
