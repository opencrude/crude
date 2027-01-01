package gitdiff

import (
	"context"
	"errors"
	"fmt"
	"image"
	"math"
	"slices"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
)

// BandPictures supplies the shell's asynchronous drawing cache. A miss paints
// the current cell geometry, never an old picture at the new scroll position.
type BandPictures interface {
	BandPicture(BandStrip, bool) *ui.Picture
}

// BandStrip is an immutable snapshot of the visible divider, in local rows.
// It contains no file names, source text or references to document storage.
type BandStrip struct {
	Graphics             ui.ImageGraphics
	Cols, Rows           int
	base, deleted, added cell.Color
	paths                []joinRows
	key                  string
}

// Key identifies the geometry and palette, independent of the file and tab.
func (s BandStrip) Key() string { return s.key }

type bandPaint struct {
	pictures         BandPictures
	visible, scratch []joinRows
	prefetched       bool
	offset           int
	revision         uint64
	last             BandStrip
	placement        tea.ImagePlacement
}

// SetBandPictures connects this comparison to the shared picture cache.
func (document *Document) SetBandPictures(source BandPictures) { document.bands.pictures = source }

// AppendImagePlacements publishes the resource paired with this frame's cells.
func (document *Document) AppendImagePlacements(out []tea.ImagePlacement) []tea.ImagePlacement {
	if document.bands.placement.Image != nil && !document.Bounds().Empty() && document.flowsSides() {
		return append(out, document.bands.placement)
	}
	return out
}

// The strip never needs more pixels than an interactive Sixel view. Extremely
// tall grids and unsupported cell sizes keep the same connected cell bands.
const bandPixelBudget = 640000

func (s BandStrip) supported() bool {
	g := s.Graphics
	return g.CanDrawCurves() && s.Rows > 0 && s.Rows <= 255 && s.Cols >= minJoinWidth && s.Cols <= maxJoinWidth &&
		s.Cols*g.CellWidth*s.Rows*g.CellHeight <= bandPixelBudget &&
		(g.Protocol != tea.ImageSixel || tea.SixelSizeSupported(s.Cols, s.Rows, g.CellWidth, g.CellHeight))
}

func (s BandStrip) withPaths(paths []joinRows) BandStrip {
	s.paths = slices.Clone(paths)
	s.key = fmt.Sprintf("git-bands:%v", s)
	return s
}

func (document *Document) paintBands(buf *surface.CellBuffer, x, y int, s BandStrip) bool {
	b := &document.bands
	if len(b.visible) == 0 || b.pictures == nil || !s.supported() {
		return false
	}
	if p := b.last; p.Graphics != s.Graphics || p.Cols != s.Cols || p.Rows != s.Rows || p.base != s.base || p.deleted != s.deleted || p.added != s.added || !slices.Equal(p.paths, b.visible) {
		b.last = s.withPaths(b.visible)
		b.prefetched = false
	}
	picture := b.pictures.BandPicture(b.last, false)
	if !s.Graphics.Native(picture) || picture.Cols != s.Cols || picture.Rows != s.Rows {
		return false
	}
	for row := range s.Rows {
		picture.PaintRow(buf, x, y+row, row, s.Cols, true, s.base)
	}
	b.placement = s.Graphics.Placement(picture)
	offset := document.scroll.Offset()
	if !b.prefetched || b.offset != offset || b.revision != document.fileRevision {
		delta := 0
		if b.revision == document.fileRevision {
			delta = offset - b.offset
		}
		b.prefetched, b.offset, b.revision = true, offset, document.fileRevision
		document.prefetchBands(s, delta)
	}
	return true
}

// Prepare adjacent wheel and keyboard positions only after the current
// viewport is ready. This is bounded by the pixel budget of one active view.
// A cache miss or a longer jump always paints the actual, current geometry.
func (document *Document) prefetchBands(s BandStrip, delta int) {
	b := &document.bands
	pixels := s.Rows * s.Cols * s.Graphics.CellWidth * s.Graphics.CellHeight
	budget := bandPixelBudget / pixels
	steps := []int{ui.WheelNotch, -ui.WheelNotch, 1, -1}
	// During an accelerating gesture, prepare the next nearby steps in
	// that direction, and one ordinary notch in case the user reverses.
	if distance := max(delta, -delta); distance >= ui.WheelNotch && distance < s.Rows {
		dir := delta / distance
		steps = []int{delta, -dir * ui.WheelNotch, delta + dir, delta + 2*dir, delta - dir, dir * ui.WheelNotch}
	}
	for i, step := range steps {
		if slices.Contains(steps[:i], step) {
			continue
		}
		if budget == 0 {
			break
		}
		offset := document.scroll.Offset() + step
		if offset < 0 || offset > document.scroll.MaxOffset() {
			continue
		}
		_, b.scratch = document.visibleBands(document.sideTops(offset), b.scratch)
		if len(b.scratch) == 0 || slices.Equal(b.scratch, b.visible) {
			continue
		}
		b.pictures.BandPicture(s.withPaths(b.scratch), true)
		budget--
	}
}

// Draw rasterizes the two boundaries of every change on a picture worker.
// Both boundaries use the same monotone cubic with horizontal end tangents:
// the order of adjacent edits is preserved even when the panes run far apart.
// Interpolate before clipping, or the bands will slide when a tip leaves view.
func (s BandStrip) Draw(ctx context.Context) (*image.RGBA, error) {
	if !s.supported() {
		return nil, errors.New("unsupported change band dimensions")
	}
	w, h := s.Cols*s.Graphics.CellWidth, s.Rows*s.Graphics.CellHeight
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	base := rendering.CellPixelColor(s.base)
	// Average four horizontal samples. Integrating the covered vertical interval
	// gives antialiased subpixel edges without allocating a supersampled bitmap.
	const samples = 4
	column := make([][3]float64, h)
	for x := range w {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		clear(column)
		for sub := range samples {
			t := (float64(x) + (float64(sub)+.5)/samples) / float64(w)
			u := t * t * (3 - 2*t)
			blend := func(a, b int) float64 { return (float64(a) + float64(b-a)*u) * float64(s.Graphics.CellHeight) }
			for _, j := range s.paths {
				a, b := blend(j.old0, j.new0), blend(j.old1, j.new1)
				left, right := s.deleted, s.added
				switch {
				case j.old0 == j.old1:
					left = right
				case j.new0 == j.new1:
					right = left
				}
				if b-a < 1 {
					mid := (a + b) / 2
					a, b = mid-.5, mid+.5
				}
				if a >= float64(h) || b <= 0 {
					continue
				}
				ink := rendering.CellPixelColor(left.Blend(right, float32(u)))
				for y := max(0, int(a)); y < min(h, int(math.Ceil(b))); y++ {
					area := (min(float64(y+1), b) - max(float64(y), a)) / samples
					column[y][0] += area * (float64(ink.R) - float64(base.R))
					column[y][1] += area * (float64(ink.G) - float64(base.G))
					column[y][2] += area * (float64(ink.B) - float64(base.B))
				}
			}
		}
		for y, c := range column {
			p := img.Pix[y*img.Stride+x*4:][:4]
			p[0], p[1], p[2], p[3] = uint8(float64(base.R)+c[0]+.5), uint8(float64(base.G)+c[1]+.5), uint8(float64(base.B)+c[2]+.5), 255
		}
	}
	return img, nil
}
