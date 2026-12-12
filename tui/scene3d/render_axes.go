package scene3d

import (
	"math"
	"sort"
)

// Axis colors of the orientation gizmo: X red, Y green, Z blue.
var axisColors = [3][4]uint8{{232, 84, 84, 255}, {96, 200, 96, 255}, {92, 144, 240, 255}}

// axisGlyphs are 3 × 5 bitmaps of the letters X, Y and Z, one row per entry
// with the high bit on the left.
var axisGlyphs = [3][5]uint8{
	{0b101, 0b101, 0b010, 0b101, 0b101},
	{0b101, 0b101, 0b010, 0b010, 0b010},
	{0b111, 0b001, 0b010, 0b100, 0b111},
}

// drawAxes draws the scene axes as seen from the camera in the lower left
// corner, on top of everything. Axes that point away from the eye are drawn
// first so that nearer ones cover them.
func drawAxes(f *frame, view View) {
	size := clamp(float64(min(f.w, f.h))*.09, 5, 72)
	pad := max(2, size*.45)
	cx, cy := pad+size, float64(f.h)-pad-size
	if cx > float64(f.w) || cy < 0 {
		return
	}
	type axis struct {
		dx, dy, depth float64
		index         int
	}
	axes := make([]axis, 3)
	for i, d := range [3]Vec3{{X: 1}, {Y: 1}, {Z: 1}} {
		axes[i] = axis{d.Dot(view.right), -d.Dot(view.up), d.Dot(view.forward), i}
	}
	sort.Slice(axes, func(a, b int) bool { return axes[a].depth > axes[b].depth })
	width := max(1, math.Round(size/24))
	for _, a := range axes {
		ex, ey := cx+a.dx*size, cy+a.dy*size
		overlayLine(f, cx, cy, ex, ey, width, axisColors[a.index])
		scale := max(1, int(size/22))
		gx := int(math.Round(cx + a.dx*(size+4*float64(scale)) - 1.5*float64(scale)))
		gy := int(math.Round(cy + a.dy*(size+4*float64(scale)) - 2.5*float64(scale)))
		if size >= 14 {
			overlayGlyph(f, gx, gy, scale, axisGlyphs[a.index], axisColors[a.index])
		}
	}
}

func overlayPixel(f *frame, x, y int, col [4]uint8) {
	if x < 0 || y < 0 || x >= f.w || y >= f.h {
		return
	}
	i := (y*f.w + x) * 4
	copy(f.pix[i:i+4], col[:])
}

func overlayLine(f *frame, x0, y0, x1, y1, width float64, col [4]uint8) {
	steps := int(max(math.Abs(x1-x0), math.Abs(y1-y0))) + 1
	span := int(width)
	for s := 0; s <= steps; s++ {
		t := float64(s) / float64(steps)
		x, y := int(math.Floor(x0+(x1-x0)*t)), int(math.Floor(y0+(y1-y0)*t))
		for ox := 0; ox < span; ox++ {
			for oy := 0; oy < span; oy++ {
				overlayPixel(f, x+ox, y+oy, col)
			}
		}
	}
}

func overlayGlyph(f *frame, x, y, scale int, glyph [5]uint8, col [4]uint8) {
	for row, bits := range glyph {
		for c := 0; c < 3; c++ {
			if bits&(1<<(2-c)) == 0 {
				continue
			}
			for oy := 0; oy < scale; oy++ {
				for ox := 0; ox < scale; ox++ {
					overlayPixel(f, x+c*scale+ox, y+row*scale+oy, col)
				}
			}
		}
	}
}
