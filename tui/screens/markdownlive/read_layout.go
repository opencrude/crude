package markdownlive

import (
	"context"
	"strings"
	"sync"
	"time"

	"crude/tui/ui"
)

// ReadLayout holds measurements for one read-only document, not its pixels.
// A reply can have more pictures than the raster cache can ever hold at once.
// Its next pass must only wait for the requests it has not yet measured.
type ReadLayout struct {
	mu      sync.Mutex
	current *readMeasurements
}

type readMeasurements struct {
	owner *ReadPictures
	src   string
	width int
	mu    sync.Mutex
	items map[string]pictureResult
	// Retain just the latest preview of a growing block, not one source
	// and callback for every intermediate version of a long diagram.
	draft *readDraft
}

type readDraft struct {
	place               picturePlace
	requested, measured string
	result              pictureResult
}

func (l *ReadLayout) forRead(p *ReadPictures, src string, width int) *readMeasurements {
	l.mu.Lock()
	defer l.mu.Unlock()
	// The request key includes the drawing source, kind and fit. An append
	// keeps finished measurements and lets in-flight work join the next pass.
	m := l.current
	if m == nil || m.owner != p || m.width != width || !strings.HasPrefix(src, m.src) {
		m = &readMeasurements{owner: p, width: width, items: make(map[string]pictureResult)}
		l.current = m
	}
	m.src = src
	return m
}

// Image measures a picture in the block-based transcript and completion
// readers using the same worker, layout and viewport as a document.
func (p *ReadPictures) Image(destination string, cols, rows int, layout *ReadLayout) (*ui.Picture, bool) {
	var m *readMeasurements
	if layout != nil {
		// A document can contain several image widths, including its icon.
		// Each individual fit already includes the width in its request key.
		m = layout.forRead(p, "", 0)
	}
	result := p.measure(pictureRequest{kind: kindImage, source: destination, maxCols: cols, maxRows: rows}, m)
	return result.picture, result.pending
}

func (m *readMeasurements) record(key string, req pictureRequest, result pictureResult) pictureResult {
	if pic := result.picture; pic != nil {
		p := m.owner
		result.picture = ui.MeasuredPicture(pic.Cols, pic.Rows, func() *ui.Picture {
			return p.show(key, req)
		})
		result.reverse = nil
	}
	m.mu.Lock()
	if !req.editing {
		m.items[key] = result
	} else if d := m.draft; d != nil && d.requested == key && d.place == req.places()[0] && result.picture != nil {
		d.measured, d.result = key, result
	}
	m.mu.Unlock()
	return result
}

// lookup returns the exact fit or, while another line of a drawing is
// pending, the last measured fit at that opening fence. Only a closed
// block joins the document's permanent measurements.
func (m *readMeasurements) lookup(key string, r pictureRequest) (pictureResult, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if got, ok := m.items[key]; ok || r.head == 0 {
		return got, ok
	}
	place := r.places()[0]
	d := m.draft
	if d == nil || d.place != place {
		if !r.editing {
			return pictureResult{}, false
		}
		d = &readDraft{place: place}
		m.draft = d
	}
	d.requested = key
	if d.measured == key {
		if !r.editing {
			m.items[key] = d.result
			m.draft = nil
		}
		return d.result, true
	}
	return d.result, false
}

func (p *ReadPictures) measure(r pictureRequest, m *readMeasurements) pictureResult {
	if r.kind == kindMath && (p == nil || !nativeGraphics(p.source)) {
		return mathAsText(r)
	}
	if p == nil || p.source == nil {
		return pictureResult{}
	}
	key := r.key()
	var previous pictureResult
	if m != nil {
		got, ok := m.lookup(key, r)
		if ok {
			return got
		}
		previous = got
	}
	if got, ok, _ := p.cache.Lookup(key); ok {
		if m != nil {
			return m.record(key, r, got)
		}
		return got
	}
	p.start(key, r, m)
	if previous.picture != nil {
		previous.stale = true
		return previous
	}
	return pictureResult{pending: true, late: p.late(key)}
}

// late reports a drawing that takes longer than drawPatience. The first call
// arranges one more layout for that moment.
func (p *ReadPictures) late(key string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if since, ok := p.asked[key]; ok {
		return time.Since(since) >= drawPatience
	}
	if p.asked == nil {
		p.asked = make(map[string]time.Time)
	}
	p.asked[key] = time.Now()
	if p.ready != nil {
		time.AfterFunc(drawPatience, func() {
			p.mu.Lock()
			_, waits := p.asked[key]
			p.mu.Unlock()
			if waits {
				p.ready()
			}
		})
	}
	return false
}

func (p *ReadPictures) start(key string, r pictureRequest, m *readMeasurements) {
	start := p.cache.Start
	if r.inlineFormula() {
		start = p.cache.StartInline
	}
	start(key, func(ctx context.Context) (pictureResult, error) {
		got := draw(ctx, p.source, r)
		if ctx.Err() == nil {
			if m != nil {
				m.record(key, r, got)
			}
			p.mu.Lock()
			delete(p.asked, key)
			if v := p.visible[key]; v != nil && !v.done {
				v.picture, v.done = got.picture, true
			}
			p.mu.Unlock()
		}
		return got, nil
	}, p.ready)
}

// Visible pixels outlive eviction but only for the lifetime of the viewport.
// A placement and its painted cells must refer to the same drawing.
type visiblePicture struct {
	picture *ui.Picture
	seen    bool
	done    bool
}

func (p *ReadPictures) show(key string, req pictureRequest) *ui.Picture {
	p.mu.Lock()
	if p.visible == nil {
		p.visible = make(map[string]*visiblePicture)
	}
	v := p.visible[key]
	if v == nil {
		v = &visiblePicture{}
		p.visible[key] = v
	}
	v.seen = true
	if !v.done {
		if got, ok, _ := p.cache.Lookup(key); ok {
			v.picture, v.done = got.picture, true
		}
	}
	pic, pending := v.picture, !v.done
	p.repaint = p.repaint || pending
	p.mu.Unlock()
	if pending {
		p.start(key, req, nil)
	}
	return pic
}

// FinishFrame retires pictures no longer on screen after visible placement
// collection. Retained rows keep their dimensions and can scroll back in.
func (p *ReadPictures) FinishFrame() {
	if p == nil {
		return
	}
	p.mu.Lock()
	for key, v := range p.visible {
		if !v.seen {
			delete(p.visible, key)
		}
		v.seen = false
	}
	p.mu.Unlock()
}

// TakeRepaint reports a visible raster miss, which needs paint, not reflow.
func (p *ReadPictures) TakeRepaint() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	repaint := p.repaint
	p.repaint = false
	return repaint
}
