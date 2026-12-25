package viewmodel

import (
	"fmt"
	"sync"

	"crude/internal/termstream"
	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/ui"
)

// touch_plane.go publishes content that the viewer moves and zooms itself
// (ui.TouchPlaner), and sends the touch state behind the frame that it is
// about.

// touchPlane is the content of a surface for the viewer, or nil.
func (m *App) touchPlane(host *ui.Host, area ui.Rect, s ui.TouchSurface, dx, dy int) *termstream.Plane {
	planer, ok := s.(ui.TouchPlaner)
	if !ok {
		return nil
	}
	p, ok := planer.TouchPlane()
	if !ok {
		return nil
	}
	out := &termstream.Plane{Owner: string(s.ID()) + "/" + p.Owner, ID: p.Layout, Scale: p.Scale, Min: p.Min, Max: p.Max, Fit: p.Fit,
		X: p.X, Y: p.Y, W: p.W, H: p.H, Ground: hexColor(m.rootHost.Tokens().Color(ui.ColorBg)), Serial: m.viewer.planeSerial, Ready: p.Ready,
		ImageW: p.PictureW, ImageH: p.PictureH, Actual: p.Actual, Free: p.Free,
		Fixed: m.fixedOver(host, area, s.ID(), dx, dy)}
	for _, t := range p.Pictures {
		out.Tiles = append(out.Tiles, termstream.PlaneTile{ID: t.Image, X: t.X, Y: t.Y, W: t.W, H: t.H, Soft: t.Soft})
	}
	for _, page := range p.Pages {
		out.Pages = append(out.Pages, termstream.PlanePage(page))
	}
	return out
}

func hexColor(c cell.Color) string {
	rgb := rendering.CellPixelColor(c)
	return fmt.Sprintf("#%02x%02x%02x", rgb.R, rgb.G, rgb.B)
}

// touchQueue holds the newest touch state until the frame of it is written. A
// viewer that got it earlier would look for pictures and cells that are still
// on their way.
type touchQueue struct{ box *touchBox }

type touchBox struct {
	mu         sync.Mutex
	state      termstream.Touch
	made, sent int
}

func (q *touchQueue) add(state termstream.Touch) {
	if q.box == nil {
		q.box = &touchBox{}
	}
	q.box.mu.Lock()
	defer q.box.mu.Unlock()
	q.box.state = state
	q.box.made++
}

// written returns the function that sends what waits now, or nil. A frame that
// is never written leaves it to the next one.
func (q *touchQueue) written(send func(termstream.Touch)) func() {
	b := q.box
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.sent == b.made {
		return nil
	}
	state, until := b.state, b.made
	return func() {
		b.mu.Lock()
		late := b.sent >= until
		b.sent = max(b.sent, until)
		b.mu.Unlock()
		if !late {
			send(state)
		}
	}
}

// touchWritten sends what a touch viewer must know after a frame.
func (m *App) touchWritten() func() {
	ahead := m.aheadWritten()
	if m.viewer.hosted == nil {
		return ahead
	}
	touch := m.viewer.touchOut.written(m.viewer.hosted.ShowTouch)
	if touch == nil {
		return ahead
	}
	return func() {
		if ahead != nil {
			ahead()
		}
		touch()
	}
}
