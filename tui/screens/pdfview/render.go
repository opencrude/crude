package pdfview

import (
	"bytes"
	"container/list"
	"context"
	"image"
	"image/color"
	"image/png"
	"sync"

	tea "charm.land/bubbletea/v2"

	"crude/tui/pdfdoc"
)

// Msg carries a worker's result, or a step of a scroll animation, to the
// Bubble Tea program. The owner passes it back to the Screen with Apply.
type Msg struct {
	owner *Screen
	doc   *pdfdoc.Document // the document the result is from

	tile   *tile
	text   *pageText
	opened *openResult
	found  *searchBatch
	frame  uint64 // animation step, when not zero
}

// markKind is what a highlight shows.
type markKind uint8

const (
	markMatch markKind = iota
	markCurrent
	markSelection
)

// mark is a highlight rectangle in document pixels.
type mark struct {
	x0, y0, x1, y1 int
	kind           markKind
}

// tileKey names one picture: a tile of one layout with its highlights.
type tileKey struct {
	layout   uint64
	row, col int
	marks    uint64 // hash of the highlights on the tile, 0 for none
}

func (k tileKey) clean() cleanKey { return cleanKey{k.layout, k.row, k.col} }

type cleanKey struct {
	layout   uint64
	row, col int
}

// tile is a finished picture of part of the document.
type tile struct {
	key    tileKey
	image  *tea.TerminalImage
	pixels *image.RGBA // the picture, for Sixel and the cell preview
}

// tileJob is everything a worker needs to draw a tile.
type tileJob struct {
	key      tileKey
	rect     image.Rectangle // in document pixels, with the extra cell
	scale    float64
	pages    []pagePart
	marks    []mark
	colors   palette
	protocol tea.ImageProtocol
}

// pagePart is a page that meets a tile, in document pixels.
type pagePart struct {
	page int
	box  image.Rectangle
}

// palette is the colors a tile draws with, from the theme.
type palette struct {
	bg, edge, match, current, selection color.RGBA
}

type textJob struct{ page int }

// job is a tile or a page's text to read.
type job struct {
	tile *tileJob
	text *textJob
}

// renderer draws tiles and reads page text on worker goroutines. want
// replaces the queue, so the newest view always comes first and old work
// that has not started is dropped.
type renderer struct {
	owner *Screen
	doc   *pdfdoc.Document
	post  func(tea.Msg)
	ctx   context.Context
	stop  context.CancelFunc

	mu      sync.Mutex
	queue   []job
	running map[any]bool
	workers int
	clean   *pixelCache
}

func newRenderer(owner *Screen, doc *pdfdoc.Document, post func(tea.Msg)) *renderer {
	ctx, stop := context.WithCancel(context.Background())
	return &renderer{owner: owner, doc: doc, post: post, ctx: ctx, stop: stop,
		running: make(map[any]bool), clean: newPixelCache(cleanBudget)}
}

// close stops the workers. Work in progress ends at the next page.
func (r *renderer) close() {
	r.stop()
	r.mu.Lock()
	r.queue = nil
	r.mu.Unlock()
}

func jobKey(j job) any {
	if j.tile != nil {
		return j.tile.key
	}
	return *j.text
}

// want replaces the queue with jobs, in order of need.
func (r *renderer) want(jobs []job) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ctx.Err() != nil {
		return
	}
	r.queue = r.queue[:0]
	for _, j := range jobs {
		if !r.running[jobKey(j)] {
			r.queue = append(r.queue, j)
		}
	}
	for r.workers < pdfdoc.Workers() && r.workers < len(r.queue) {
		r.workers++
		go r.work()
	}
}

func (r *renderer) next() (job, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.queue) == 0 || r.ctx.Err() != nil {
		r.workers--
		return job{}, false
	}
	j := r.queue[0]
	r.queue = r.queue[1:]
	r.running[jobKey(j)] = true
	return j, true
}

func (r *renderer) done(j job) {
	r.mu.Lock()
	delete(r.running, jobKey(j))
	r.mu.Unlock()
}

func (r *renderer) work() {
	for {
		j, ok := r.next()
		if !ok {
			return
		}
		var msg Msg
		if j.tile != nil {
			if t := r.drawTile(j.tile); t != nil {
				msg = Msg{owner: r.owner, doc: r.doc, tile: t}
			}
		} else {
			msg = Msg{owner: r.owner, doc: r.doc, text: r.readText(j.text.page)}
		}
		r.done(j)
		if (msg.tile != nil || msg.text != nil) && r.ctx.Err() == nil {
			r.post(msg)
		}
	}
}

// pageText is a page's text, or why it could not be read.
type pageText struct {
	page int
	text *pdfdoc.PageText
	err  error
}

func (r *renderer) readText(page int) *pageText {
	text, err := r.doc.Text(r.ctx, page)
	if r.ctx.Err() != nil {
		return nil
	}
	return &pageText{page: page, text: text, err: err}
}

// drawTile draws the pages of a tile over the background, adds its
// highlights and prepares the picture for the terminal.
func (r *renderer) drawTile(j *tileJob) *tile {
	clean := r.clean.get(j.key.clean())
	if clean == nil {
		clean = image.NewRGBA(image.Rectangle{Max: j.rect.Size()})
		fill(clean, clean.Rect, j.colors.bg)
		for _, part := range j.pages {
			box := part.box.Intersect(j.rect)
			if box.Empty() {
				continue
			}
			// The page's edge: one pixel of the border color around it.
			edge := part.box.Inset(-1).Intersect(j.rect)
			fill(clean, edge.Sub(j.rect.Min), j.colors.edge)
			fill(clean, box.Sub(j.rect.Min), paper)
			clip := box.Sub(part.box.Min)
			if err := r.doc.Render(r.ctx, part.page, j.scale, clip, clean, box.Min.Sub(j.rect.Min)); err != nil {
				if r.ctx.Err() != nil {
					return nil
				}
				// A page that cannot be drawn stays blank paper.
			}
		}
		r.clean.put(j.key.clean(), clean)
	}
	pixels := clean
	if len(j.marks) > 0 {
		pixels = image.NewRGBA(clean.Rect)
		copy(pixels.Pix, clean.Pix)
		for _, m := range j.marks {
			c := j.colors.match
			switch m.kind {
			case markCurrent:
				c = j.colors.current
			case markSelection:
				c = j.colors.selection
			}
			highlight(pixels, image.Rect(m.x0, m.y0, m.x1, m.y1).Sub(j.rect.Min), c)
		}
	}
	var resource *tea.TerminalImage
	switch j.protocol {
	case tea.ImageKitty:
		var b bytes.Buffer
		enc := png.Encoder{CompressionLevel: png.BestSpeed, BufferPool: pngBuffers}
		if err := enc.Encode(&b, pixels); err != nil {
			return nil
		}
		resource = tea.NewTerminalImage(b.Bytes(), nil)
	case tea.ImageSixel:
		resource = tea.NewTerminalImage(nil, pixels)
	}
	if r.ctx.Err() != nil {
		return nil
	}
	return &tile{key: j.key, image: resource, pixels: pixels}
}

type bufferPool struct{ p sync.Pool }

func (b *bufferPool) Get() *png.EncoderBuffer {
	if v, ok := b.p.Get().(*png.EncoderBuffer); ok {
		return v
	}
	return nil
}

func (b *bufferPool) Put(v *png.EncoderBuffer) { b.p.Put(v) }

var pngBuffers = &bufferPool{}

// paper is the color of a page before PDFium draws it.
var paper = color.RGBAModel.Convert(color.White).(color.RGBA)

func fill(img *image.RGBA, r image.Rectangle, c color.RGBA) {
	r = r.Intersect(img.Rect)
	if r.Empty() {
		return
	}
	row := img.Pix[img.PixOffset(r.Min.X, r.Min.Y):]
	for x := range r.Dx() {
		row[x*4], row[x*4+1], row[x*4+2], row[x*4+3] = c.R, c.G, c.B, 255
	}
	n := r.Dx() * 4
	for y := r.Min.Y + 1; y < r.Max.Y; y++ {
		copy(img.Pix[img.PixOffset(r.Min.X, y):][:n], row[:n])
	}
}

// highlight multiplies the pixels by c, as a highlighter pen does: paper
// takes the color and dark text stays dark.
func highlight(img *image.RGBA, r image.Rectangle, c color.RGBA) {
	r = r.Intersect(img.Rect)
	for y := r.Min.Y; y < r.Max.Y; y++ {
		row := img.Pix[img.PixOffset(r.Min.X, y):][:r.Dx()*4]
		for i := 0; i < len(row); i += 4 {
			row[i] = uint8(uint16(row[i]) * uint16(c.R) / 255)
			row[i+1] = uint8(uint16(row[i+1]) * uint16(c.G) / 255)
			row[i+2] = uint8(uint16(row[i+2]) * uint16(c.B) / 255)
		}
	}
}

// cleanBudget bounds the pixels of drawn tiles kept without highlights, so
// a new highlight does not draw the page again.
const cleanBudget = 96 << 20

// pixelCache keeps the newest pictures within a byte budget.
type pixelCache struct {
	mu     sync.Mutex
	budget int
	size   int
	order  *list.List
	items  map[cleanKey]*list.Element
}

type pixelEntry struct {
	key cleanKey
	img *image.RGBA
}

func newPixelCache(budget int) *pixelCache {
	return &pixelCache{budget: budget, order: list.New(), items: make(map[cleanKey]*list.Element)}
}

func (c *pixelCache) get(k cleanKey) *image.RGBA {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.items[k]; ok {
		c.order.MoveToFront(e)
		return e.Value.(*pixelEntry).img
	}
	return nil
}

func (c *pixelCache) put(k cleanKey, img *image.RGBA) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.items[k]; ok {
		return
	}
	c.items[k] = c.order.PushFront(&pixelEntry{key: k, img: img})
	c.size += len(img.Pix)
	for c.size > c.budget && c.order.Len() > 1 {
		last := c.order.Back()
		c.order.Remove(last)
		e := last.Value.(*pixelEntry)
		delete(c.items, e.key)
		c.size -= len(e.img.Pix)
	}
}

// For reports whether the message is for s.
func (m Msg) For(s *Screen) bool { return m.owner == s }

// Discard closes what a message holds when no screen takes it: a document
// that finished opening after its pane closed.
func (m Msg) Discard() {
	if o := m.opened; o != nil && o.doc != nil {
		o.doc.Close()
		if o.release != nil {
			o.release()
		}
		o.doc = nil
	}
}
