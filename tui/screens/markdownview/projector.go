package markdownview

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"crude/internal/metrics"
	"crude/tui/chatprojection"
	"crude/tui/theme"
	"crude/tui/ui"
)

// Kind is the language of the document a tab renders.
type Kind uint8

const (
	// Markdown renders the document's blocks with their pictures.
	Markdown Kind = iota
	// SVG draws the whole document as one picture.
	SVG
	// Typst renders a Typst document's markup, like Markdown, and draws its
	// equations and code with the Typst engine.
	Typst
)

// Pictures draws the images of a rendered document. It runs on the
// projector's worker, so it may read files and decode images before it
// returns; it never reports a picture as pending.
type Pictures interface {
	chatprojection.PictureSource
	// Draw draws a whole SVG document for at most maxCols × maxRows cells.
	Draw(source []byte, maxCols, maxRows int) (Drawing, error)
}

// Drawing is an SVG document drawn for the preview.
type Drawing struct {
	Picture *ui.Picture
	// Width and Height are the image's own size in pixels.
	Width, Height int
	// Missing names the parts of the image that the preview does not show.
	Missing []string
}

// Request is one SVG source revision to draw at one size.
type Request struct {
	Text     string
	Revision uint64
	Width    int
	Height   int
	Theme    *theme.Theme
	Pictures Pictures
}

func (r Request) same(o Request) bool {
	return r.Revision == o.Revision && r.Width == o.Width && r.Height == o.Height && r.Theme == o.Theme && r.Pictures == o.Pictures
}

// RenderedMsg delivers a finished Document to the Screen that requested it.
type RenderedMsg struct {
	projector *Projector
	seq       uint64
	doc       *Document
}

// Context retires a blocked result delivery when the tab closes.
func (m RenderedMsg) Context() context.Context { return m.projector.ctx }

// Projector draws the SVG preview on a worker. Only the newest request
// waits behind the one in progress.
type Projector struct {
	deliver func(tea.Msg)
	ctx     context.Context
	cancel  context.CancelFunc

	mu      sync.Mutex
	seq     uint64
	running bool
	waiting *Request

	// Only the running worker writes the drawing and row version.
	version uint64
	// last is the last SVG drawing without an error, kept while the source
	// has one.
	last lastDrawing
}

type lastDrawing struct {
	Drawing
	width, height int
	pictures      Pictures
}

// NewProjector returns a projector that hands finished documents to deliver,
// from a worker goroutine.
func NewProjector(deliver func(tea.Msg)) *Projector {
	ctx, cancel := context.WithCancel(context.Background())
	return &Projector{deliver: deliver, ctx: ctx, cancel: cancel}
}

// Request starts rendering r, or makes it the next rendering.
func (p *Projector) Request(r Request) uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ctx.Err() != nil {
		return 0
	}
	p.seq++
	if p.running {
		p.waiting = &r
		return p.seq
	}
	p.running = true
	go p.run(r, p.seq)
	return p.seq
}

// Close drops waiting work. A rendering in progress finishes and is not
// delivered.
func (p *Projector) Close() {
	p.mu.Lock()
	p.cancel()
	p.waiting = nil
	p.mu.Unlock()
}

func (p *Projector) run(r Request, seq uint64) {
	for {
		if p.last.Picture == nil && p.deliver != nil && strings.TrimSpace(r.Text) != "" {
			if fast, ok := r.Pictures.(interface {
				QuickDrawing([]byte, int, int) (Drawing, bool)
			}); ok {
				if quick, ready := fast.QuickDrawing([]byte(r.Text), r.Width, max(1, r.Height-1)); ready && p.ctx.Err() == nil {
					doc := p.drawingDocument(r, r.Width, quick, nil, true)
					p.deliver(RenderedMsg{projector: p, seq: seq, doc: doc})
				}
			}
		}
		start := time.Now()
		doc := p.renderDrawing(r, max(1, r.Width))
		drawingTime.Since(start)
		// Delivery still owns the worker. Keep just the newest edit while
		// waiting for the UI, the same as while drawing.
		if p.ctx.Err() == nil && doc != nil && p.deliver != nil {
			p.deliver(RenderedMsg{projector: p, seq: seq, doc: doc})
		}
		p.mu.Lock()
		closed, next := p.ctx.Err() != nil, p.waiting
		p.waiting = nil
		if next == nil || closed {
			p.running = false
		}
		nextSeq := p.seq
		p.mu.Unlock()
		if next == nil || closed {
			return
		}
		r, seq = *next, nextSeq
	}
}

var drawingTime = metrics.NewLatency(metrics.Meta{Name: "render.svg.preview", Group: metrics.GroupRender,
	Title: "SVG preview", Help: "Time to draw an SVG preview on a worker.", Warn: 150_000, Crit: 750_000})

// renderDrawing draws an SVG document as one picture that fits the preview,
// centered, under a line that states its size. While the source has an error
// the line states it, above the last drawing that worked.
func (p *Projector) renderDrawing(r Request, width int) *Document {
	var drawn Drawing
	var err error
	if r.Pictures != nil && strings.TrimSpace(r.Text) != "" {
		drawn, err = r.Pictures.Draw([]byte(r.Text), width, max(1, r.Height-1))
	}
	return p.drawingDocument(r, width, drawn, err, false)
}

func (p *Projector) drawingDocument(r Request, width int, drawn Drawing, err error, refining bool) *Document {
	var status []chatprojection.PaintLine
	var picture *ui.Picture
	if strings.TrimSpace(r.Text) == "" {
		p.last = lastDrawing{}
	} else if r.Pictures == nil {
		status = statusRows("Drawing the image…", width, ui.ColorMuted)
	} else {
		last := p.last
		switch {
		case err != nil && last.Picture != nil && last.width == width && last.height == r.Height && last.pictures == r.Pictures:
			status = statusRows("Showing the last drawing. "+sentence(err.Error())+" Fix the source to update it.", width, ui.ColorWarning)
			picture = last.Picture
		case err != nil:
			status = statusRows(sentence(err.Error())+" Fix the source to see the drawing.", width, ui.ColorWarning)
		default:
			p.last = lastDrawing{Drawing: drawn, width: width, height: r.Height, pictures: r.Pictures}
			picture = drawn.Picture
			size := fmt.Sprintf("%d × %d pixels", drawn.Width, drawn.Height)
			if len(drawn.Missing) > 0 {
				status = statusRows(size+". This preview does not show "+strings.Join(drawn.Missing, ", ")+".", width, ui.ColorWarning)
			} else {
				status = statusRows(size, width, ui.ColorMuted)
			}
		}
	}
	lines := status
	plain := make([]string, len(lines))
	for i, line := range lines {
		plain[i] = line.PlainText()
	}
	p.version++
	return &Document{Rows: []chatprojection.MessageRow{{ID: "drawing", ToggleLine: -1, Version: p.version, Lines: plain, Native: lines}},
		Drawing: picture, Refining: refining, Height: len(lines), Revision: r.Revision, Width: width}
}

// statusRows is one line about the drawing, in role.
func statusRows(text string, width int, role ui.SemanticColor) []chatprojection.PaintLine {
	rows := chatprojection.TextRows(text, width, nil)
	for i := range rows {
		for j := range rows[i].Spans {
			rows[i].Spans[j].Role = role
		}
	}
	return rows
}

// sentence starts text with a capital letter and ends it with a period.
func sentence(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return text
	}
	r, size := utf8.DecodeRuneInString(text)
	text = string(unicode.ToUpper(r)) + text[size:]
	if !strings.HasSuffix(text, ".") {
		text += "."
	}
	return text
}
