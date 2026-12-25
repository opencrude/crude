package pdfview

import (
	"image"
	"math"

	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
)

// soft.go keeps a small picture of each page near the view of a touch viewer.
// A finger can throw a zoomed page several views away at once, and no sharp
// tile is there so early. The viewer draws the soft page under the sharp ones,
// so that it never shows an empty place.

const (
	// softWidth is the width of a soft page in pixels.
	softWidth = 300
	// softReach is how many views around the view have soft pages. A glide of
	// the viewer (plane.js) goes less far.
	softReach = 6
	maxSoft   = 14
	// softLayout is the layout of soft pages in a tileKey. Layouts of the view
	// start at one, and soft pages stay when the zoom makes a new one.
	softLayout = 0
)

// softPages are the pages that the fingers can reach next, the closest first.
func (s *Screen) softPages() []int {
	if !s.planar() || len(s.layout.pages) == 0 {
		return nil
	}
	l, f := s.layout, s.fingers
	_, y := s.view()
	top, h := float64(y), float64(l.viewH)
	if f.looking && f.layout == s.layoutID {
		top, h = f.top, f.h
	}
	middle := min(l.pageAt(top+h/2), len(l.pages)-1)
	near := func(page int) bool {
		p := l.pages[page]
		return float64(p.y) < top+h+softReach*h && float64(p.y+p.h) > top-softReach*h
	}
	pages := []int{middle}
	for d := 1; d < len(l.pages) && len(pages) < maxSoft; d++ {
		below, above := middle+d < len(l.pages) && near(middle+d), middle-d >= 0 && near(middle-d)
		if below {
			pages = append(pages, middle+d)
		}
		if above && len(pages) < maxSoft {
			pages = append(pages, middle-d)
		}
		if !below && !above {
			break
		}
	}
	return pages
}

// softSize is the scale of the soft picture of a page, and the page in it.
func (s *Screen) softSize(page int) (scale float64, box image.Rectangle) {
	p := s.info.Pages[page]
	if p.W <= 0 || p.H <= 0 {
		return 0, image.Rectangle{}
	}
	scale = softWidth / max(p.W, p.H/2)
	return scale, image.Rect(0, 0, int(math.Round(p.W*scale)), int(math.Round(p.H*scale)))
}

// softJobs are the soft pages to draw.
func (s *Screen) softJobs() (jobs []job) {
	pages := s.softPages()
	if len(pages) == 0 {
		return nil
	}
	colors := s.colors()
	if colors != s.softColors {
		s.softColors = colors
		s.dropSoft()
	}
	for _, page := range pages {
		scale, box := s.softSize(page)
		if s.soft[page] != nil || box.Empty() {
			continue
		}
		// A placement takes whole cells.
		cells := image.Pt((box.Dx()+s.cellWidth-1)/s.cellWidth, (box.Dy()+s.cellHeight-1)/s.cellHeight)
		rect := image.Rect(0, 0, cells.X*s.cellWidth, cells.Y*s.cellHeight)
		jobs = append(jobs, job{tile: &tileJob{key: tileKey{layout: softLayout, row: page}, rect: rect, whole: rect, band: rect, scale: scale,
			colors: colors, protocol: s.graphics, cells: cells, pages: []pagePart{{page: page, box: box}}}})
	}
	return jobs
}

// takeSoft keeps a soft page, and only those near the view.
func (s *Screen) takeSoft(t *tile) bool {
	if t.image == nil || t.err != nil {
		return false
	}
	if s.soft == nil {
		s.soft = make(map[int]*tile)
	}
	s.soft[t.key.row] = t
	s.softBytes += t.cost()
	if len(s.soft) > maxSoft {
		keep := make(map[int]*tile, maxSoft)
		bytes := 0
		for _, page := range s.softPages() {
			if have := s.soft[page]; have != nil {
				keep[page] = have
				bytes += have.cost()
			}
		}
		s.soft, s.softBytes = keep, bytes
	}
	return true
}

func (s *Screen) dropSoft() {
	clear(s.soft)
	s.softBytes = 0
}

// softPlacements uploads the soft pages.
func (s *Screen) softPlacements(out []tea.ImagePlacement) []tea.ImagePlacement {
	for _, page := range s.softPages() {
		if t := s.soft[page]; t != nil {
			out = append(out, s.placement(&t.tilePixels))
		}
	}
	return out
}

// softPictures are the uploaded soft pages in the size of the layout.
func (s *Screen) softPictures() (out []ui.PlanePicture) {
	l := s.layout
	for _, page := range s.softPages() {
		t := s.soft[page]
		if t == nil || !s.uploaded[t.image] {
			continue
		}
		_, box := s.softSize(page)
		at := l.pages[page]
		grow := float64(at.w) / float64(box.Dx())
		out = append(out, ui.PlanePicture{Image: t.image.ID(), Soft: true,
			X: float64(at.x) / float64(l.cellW), Y: float64(at.y) / float64(l.cellH),
			W: float64(t.pixels.Rect.Dx()) * grow / float64(l.cellW), H: float64(t.pixels.Rect.Dy()) * grow / float64(l.cellH)})
	}
	return out
}
