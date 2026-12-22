package recolor

import "image"

// Treatment is how a picture adapts to a dark page.
type Treatment uint8

const (
	// Keep preserves photographs and pictures made for a dark background.
	Keep Treatment = iota
	// Adapt maps the paper and ink of a drawing onto the theme.
	Adapt
	// Backdrop protects shaded subjects while adapting their paper and labels.
	Backdrop
)

// Treatment chooses how a picture adapts. Vector plots follow the paper
// policy, but continuous-tone artwork can be embedded in a drawing too.
func (a Analysis) Treatment(vector bool) Treatment {
	switch {
	case a.Backdrop && !a.Transparent && a.Photo():
		return Backdrop
	case a.ForPaper(vector):
		return Adapt
	case a.Backdrop && !a.Transparent:
		return Backdrop
	}
	return Keep
}

const backdropBorder = 0.85

// A neutral, nearly flat matte. Do not follow a gradual change from white
// to the pale blue of a shaded object as though it were all empty paper.
func whitePaper(r, g, b uint8) bool { return min(r, g, b) >= 244 }

// Backdrop separates connected regions of the original picture, before
// changing any pixels. Area alone cannot tell an enclosed white gap from a
// specular highlight. A gap has a hard boundary; a highlight rolls off into
// the surrounding shading. Small isolated strokes on paper are labels, not
// photographs. Keep their counters and antialiasing with the letters.
func (f *Filter) Backdrop(img *image.RGBA, r, box image.Rectangle) {
	if !f.Active() || img == nil {
		return
	}
	r = r.Intersect(img.Rect).Intersect(box)
	if r.Empty() {
		return
	}
	const (
		white byte = iota + 1
		visited
		matte
		ink
	)
	w, h := r.Dx(), r.Dy()
	mask := make([]byte, w*h)
	for y := range h {
		row := img.Pix[img.PixOffset(r.Min.X, r.Min.Y+y):][:w*4]
		for x := range w {
			p := row[x*4:][:4]
			if p[3] != 255 {
				mask[y*w+x] = visited
			} else if whitePaper(p[0], p[1], p[2]) {
				mask[y*w+x] = white
			}
		}
	}
	// Queue horizontal spans, not individual pixels. A flat white field
	// costs one entry per row. Bound scratch even for a noisy mask.
	type span struct{ left, right, y int }
	var spans []span
	const maxSpans = 1 << 16
	for start, kind := range mask {
		if kind >= visited {
			continue
		}
		spans = spans[:0]
		push := func(x, y int) int {
			line := mask[y*w:][:w]
			left := x
			for left > 0 && line[left-1] == kind {
				left--
			}
			for x < w && line[x] == kind {
				x++
			}
			for i := left; i < x; i++ {
				line[i] = visited
			}
			spans = append(spans, span{left, x, y})
			return x
		}
		push(start%w, start/w)
		left, right, top, bottom := w, 0, h, 0
		size, soft, edges := 0, 0, 0
		for i := 0; i < len(spans); i++ {
			s := spans[i]
			left, right = min(left, s.left), max(right, s.right)
			top, bottom = min(top, s.y), max(bottom, s.y+1)
			size += s.right - s.left
			if kind == white {
				for _, x := range [...]int{s.left - 1, s.right} {
					if x >= 0 && x < w {
						p := img.Pix[img.PixOffset(r.Min.X+x, r.Min.Y+s.y):][:3]
						edges++
						if min(p[0], p[1], p[2]) > 200 {
							soft++
						}
					}
				}
			}
			for _, y := range [...]int{s.y - 1, s.y + 1} {
				if y < 0 || y >= h {
					continue
				}
				for x := s.left; x < s.right; {
					if mask[y*w+x] != kind {
						x++
						continue
					}
					if len(spans) == maxSpans {
						return
					}
					x = push(x, y)
				}
			}
		}
		result := byte(ink)
		if kind == white {
			edge := left+r.Min.X == box.Min.X || right+r.Min.X == box.Max.X || top+r.Min.Y == box.Min.Y || bottom+r.Min.Y == box.Max.Y
			// A counter inside a label (for example the hole in B) is
			// surrounded by ink that we have already marked for adaptation.
			counter := start >= w && mask[start-w] == ink
			if !edge && !counter && (size < max(64, w*h/2000) || edges == 0 || soft*4 > edges) {
				continue
			}
			result = matte
		} else {
			// A strip may show only the tip of a much larger object. Do
			// not infer a letter's size from an incomplete component.
			clipped := left == 0 && r.Min.X != box.Min.X || right == w && r.Max.X != box.Max.X ||
				top == 0 && r.Min.Y != box.Min.Y || bottom == h && r.Max.Y != box.Max.Y
			width, height := right-left, bottom-top
			solid := min(height, width) > 5 && size*20 > width*height*19
			if clipped || solid || height > max(10, box.Dy()/6) || width > max(16, box.Dx()/3) {
				continue
			}
		}
		for _, s := range spans {
			for x := s.left; x < s.right; x++ {
				mask[s.y*w+x] = result
			}
		}
	}
	for y := range h {
		row := img.Pix[img.PixOffset(r.Min.X, r.Min.Y+y):][:w*4]
		for x, kind := range mask[y*w:][:w] {
			p := row[x*4:][:4]
			if kind == ink || kind == matte {
				p[0], p[1], p[2] = f.RGB(p[0], p[1], p[2])
			} else if p[3] == 255 {
				// Replace the white contribution in an antialiased edge.
				// Only sample inward from known paper, never from a crop
				// boundary or the inside of a specular highlight.
				i := y*w + x
				if x > 0 && x+1 < w && mask[i-1] == matte && mask[i+1] == visited {
					f.unmatte(p, row[(x+1)*4:])
				} else if x > 0 && x+1 < w && mask[i+1] == matte && mask[i-1] == visited {
					f.unmatte(p, row[(x-1)*4:])
				} else if y > 0 && y+1 < h && mask[i-w] == matte && mask[i+w] == visited {
					f.unmatte(p, img.Pix[img.PixOffset(r.Min.X+x, r.Min.Y+y+1):])
				} else if y > 0 && y+1 < h && mask[i+w] == matte && mask[i-w] == visited {
					f.unmatte(p, img.Pix[img.PixOffset(r.Min.X+x, r.Min.Y+y-1):])
				}
			}
		}
	}
}

// Estimate the fractional coverage of the subject from its darkest channel.
// Only change pixels consistent with white mixed into the adjacent color.
func (f *Filter) unmatte(p, inside []byte) {
	a := 255 - int(min(p[0], p[1], p[2]))
	b := 255 - int(min(inside[0], inside[1], inside[2]))
	if inside[3] != 255 || a+12 >= b {
		return
	}
	for c := range 3 {
		d := (255-int(p[c]))*b - (255-int(inside[c]))*a
		if d < -12*b || d > 12*b {
			return
		}
	}
	for c := range 3 {
		p[c] = uint8((int(inside[c])*a + int(f.lift[c][0])*(b-a)) / b)
	}
}

// BackdropNRGBA treats only opaque pixels, identical in both storage formats.
func (f *Filter) BackdropNRGBA(img *image.NRGBA, r image.Rectangle) {
	if img != nil {
		view := &image.RGBA{Pix: img.Pix, Stride: img.Stride, Rect: img.Rect}
		f.Backdrop(view, r, r)
	}
}
