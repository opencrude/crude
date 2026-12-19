package recolor

import "image"

// Treatment is how a picture adapts to a dark page.
type Treatment uint8

const (
	// Keep leaves the picture as it is: a photograph, or a picture made
	// for a dark background.
	Keep Treatment = iota
	// Adapt filters the whole picture, as Dark Reader inverts an image
	// made for paper.
	Adapt
	// Backdrop keeps a photograph's subject and gives only its white
	// backdrop the page color, as a cut-out on the dark page.
	Backdrop
)

// Treatment chooses how a picture adapts. vector marks a drawing, which
// is never a photograph.
func (a Analysis) Treatment(vector bool) Treatment {
	switch {
	case a.ForPaper(vector):
		return Adapt
	case a.Backdrop && !a.Transparent:
		return Backdrop
	}
	return Keep
}

// A backdrop pixel is near white and nearly gray. Lighter pixels take more
// of the page color, so the subject's antialiased edge stays smooth.
const (
	backdropLow    = 0.86
	backdropHigh   = 0.97
	backdropChroma = 40
	backdropBorder = 0.85
)

func backdropWeight(r, g, b uint8) float64 {
	hi, lo := max(r, g, b), min(r, g, b)
	if int(hi)-int(lo) > backdropChroma {
		return 0
	}
	l := (0.2126*float64(r) + 0.7152*float64(g) + 0.0722*float64(b)) / 255
	if l <= backdropLow {
		return 0
	}
	return min(1, (l-backdropLow)/(backdropHigh-backdropLow))
}

// Backdrop gives the white backdrop of the picture in box the page color,
// inside r, the part of box that img holds. The backdrop is the near-white
// area connected to the picture's own edges; white inside the subject,
// such as a highlight, keeps its color. A pure white backdrop also shows
// through large gaps the subject encloses, such as between the legs of a
// stand. The pixels are opaque.
func (f *Filter) Backdrop(img *image.RGBA, r, box image.Rectangle) {
	if !f.Active() || img == nil {
		return
	}
	r = r.Intersect(img.Rect).Intersect(box)
	w, h := r.Dx(), r.Dy()
	if w <= 0 || h <= 0 {
		return
	}
	seen := make([]bool, w*h)
	stack := make([]int, 0, 1024)
	at := func(i int) []uint8 { return img.Pix[img.PixOffset(r.Min.X+i%w, r.Min.Y+i/w):][:4] }
	near := func(i int) bool {
		p := at(i)
		return p[3] == 255 && backdropWeight(p[0], p[1], p[2]) > 0
	}
	pure := func(i int) bool {
		p := at(i)
		return p[3] == 255 && min(p[0], p[1], p[2]) >= pureWhite
	}
	// grow visits the area of accepted pixels around the stack.
	grow := func(accept func(int) bool, visit func(int)) {
		for len(stack) > 0 {
			i := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			visit(i)
			x, y := i%w, i/w
			for _, n := range [4][2]int{{x - 1, y}, {x + 1, y}, {x, y - 1}, {x, y + 1}} {
				if n[0] < 0 || n[1] < 0 || n[0] >= w || n[1] >= h {
					continue
				}
				if j := n[1]*w + n[0]; !seen[j] && accept(j) {
					seen[j] = true
					stack = append(stack, j)
				}
			}
		}
	}
	adapt := func(i int) {
		p := at(i)
		weight := backdropWeight(p[0], p[1], p[2])
		fr, fg, fb := f.RGB(p[0], p[1], p[2])
		mix := func(a, b uint8) uint8 { return uint8(float64(a) + (float64(b)-float64(a))*weight + 0.5) }
		p[0], p[1], p[2] = mix(p[0], fr), mix(p[1], fg), mix(p[2], fb)
	}
	// Seeds lie on the picture's own edges, not where a tile cuts it.
	edge, pureEdge := 0, 0
	seed := func(x, y int) {
		i := y*w + x
		edge++
		if pure(i) {
			pureEdge++
		}
		if !seen[i] && near(i) {
			seen[i] = true
			stack = append(stack, i)
		}
	}
	for x := range w {
		if r.Min.Y == box.Min.Y {
			seed(x, 0)
		}
		if r.Max.Y == box.Max.Y {
			seed(x, h-1)
		}
	}
	for y := range h {
		if r.Min.X == box.Min.X {
			seed(0, y)
		}
		if r.Max.X == box.Max.X {
			seed(w-1, y)
		}
	}
	// Decide on pure white before the fill changes the edge.
	grow(near, adapt)
	if edge == 0 || pureEdge*2 < edge {
		return
	}
	minArea := max(64, w*h/2000)
	var area []int
	for i := range seen {
		if seen[i] || !pure(i) {
			continue
		}
		seen[i] = true
		area = area[:0]
		stack = append(stack, i)
		grow(pure, func(j int) { area = append(area, j) })
		if len(area) >= minArea {
			for _, j := range area {
				adapt(j)
			}
		}
	}
}

// BackdropNRGBA is Backdrop for a picture with straight alpha, such as a
// fitted image. Transparent pixels are never part of a backdrop.
func (f *Filter) BackdropNRGBA(img *image.NRGBA, r image.Rectangle) {
	if !f.Active() || img == nil {
		return
	}
	r = r.Intersect(img.Rect)
	if r.Empty() {
		return
	}
	// The same pixels as an opaque premultiplied image: alpha 255 only.
	view := &image.RGBA{Pix: img.Pix, Stride: img.Stride, Rect: img.Rect}
	f.Backdrop(view, r, r)
}

// pureWhite is the least channel of the white that a rendering or a
// product photograph has behind its subject.
const pureWhite = 250
