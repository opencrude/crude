package pdfview

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"math"
	"strconv"
	"sync"
	"sync/atomic"
	"unicode"

	tea "charm.land/bubbletea/v2"

	"crude/tui/pdfdoc"
	"crude/tui/recolor"
	"crude/tui/rendering"
)

// Msg carries a worker's result, or a step of a scroll animation, to the
// Bubble Tea program. The owner passes it back to the Screen with Apply.
type Msg struct {
	owner *Screen
	doc   *pdfdoc.Document // the document the result is from

	tile     *tile
	measured *measureResult
	label    *labelResult
	text     *pageText
	opened   *openResult
	found    *searchBatch
	frame    uint64 // animation step, when not zero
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

// tile is a finished picture of part of the document.
type tile struct {
	markers []string
	stride  int
	key     tileKey
	err     error
	image   *tea.TerminalImage
	pixels  *image.RGBA // the picture, for Sixel and the cell preview
	paper   *image.RGBA // unfiltered original for highlighting without PDFium
	clean   *tile       // a native highlight covers only part of this tile
	offset  image.Point // highlight origin in the clean tile's cells
}

// tileJob is everything a worker needs to draw a tile.
type tileJob struct {
	bottomFirst bool // start a crossing tile on the second page, without changing its cache key
	clean       *tile
	cells       image.Point
	key         tileKey
	rect        image.Rectangle // in document pixels, with the extra cell
	band        image.Rectangle // viewport-aligned group of tiles
	scale       float64
	pages       []pagePart
	marks       []mark
	colors      palette
	protocol    tea.ImageProtocol
}

// pagePart is a page that meets a tile, in document pixels.
type pagePart struct {
	page int
	box  image.Rectangle
}

// palette is the colors a tile draws with, from the theme. page is the
// dark page that pages made for paper adapt to; it does not adapt when the
// theme is light or the user keeps the original colors.
type palette struct {
	bg, edge, match, current, selection color.RGBA
	page                                recolor.Theme
}

type textJob struct{ page int }
type measureJob struct{ start int }
type measureResult struct {
	start int
	pages []pdfdoc.Page
	err   error
}

// job is a tile or a page's text to read.
type job struct {
	cancel  context.CancelFunc
	wanted  bool
	tile    *tileJob
	text    *textJob
	measure *measureJob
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
	running map[any]*job
	workers int
	library *Library
	content string
}

func newRenderer(owner *Screen, doc *pdfdoc.Document, post func(tea.Msg), content string) *renderer {
	ctx, stop := context.WithCancel(context.Background())
	return &renderer{owner: owner, doc: doc, post: post, ctx: ctx, stop: stop,
		running: make(map[any]*job), library: owner.library, content: content}
}

// close cancels the queued and in-flight work of this document.
func (r *renderer) close() {
	r.stop()
	r.mu.Lock()
	r.queue = nil
	r.mu.Unlock()
}

func (j *job) key() any {
	if j.tile != nil {
		return j.tile.key
	}
	if j.measure != nil {
		return *j.measure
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
	for _, queued := range r.queue {
		delete(r.running, queued.key())
	}
	clear(r.queue)
	r.queue = r.queue[:0]
	for _, active := range r.running {
		active.wanted = false
	}
	for _, j := range jobs {
		key := j.key()
		if active, ok := r.running[key]; !ok {
			r.running[key] = nil // queued, not yet assigned to a worker
			r.queue = append(r.queue, j)
		} else if active != nil {
			active.wanted = true
		}
	}
	// A distant jump must not wait behind a speculative image decode.
	// Retire by identity: returning to the same tile can start a new job
	// before the interrupted one has unwound.
	for key, active := range r.running {
		if active != nil && active.tile != nil && !active.wanted {
			delete(r.running, key)
			active.cancel()
		}
	}
	for r.workers < min(pdfdoc.Workers(), len(r.running)) {
		r.workers++
		go r.work()
	}
}

func (r *renderer) next() (*job, context.Context) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.queue) == 0 || r.ctx.Err() != nil {
		r.workers--
		return nil, nil
	}
	j := r.queue[0]
	r.queue[0] = job{}
	r.queue = r.queue[1:]
	ctx, cancel := context.WithCancel(r.ctx)
	j.cancel = cancel
	r.running[j.key()] = &j
	return &j, ctx
}

func (r *renderer) done(j *job) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	j.cancel()
	key := j.key()
	if r.running[key] != j {
		return false
	}
	delete(r.running, key)
	return true
}

func (r *renderer) work() {
	for {
		j, ctx := r.next()
		if j == nil {
			return
		}
		var msg Msg
		if j.measure != nil {
			start := j.measure.start
			pages, err := r.doc.Measure(r.ctx, start, min(start+pdfdoc.PageWindow, len(r.doc.Info().Pages)))
			msg = Msg{owner: r.owner, doc: r.doc, measured: &measureResult{start, pages, err}}
		} else if j.tile != nil {
			if t := r.drawTile(ctx, j.tile); t != nil {
				msg = Msg{owner: r.owner, doc: r.doc, tile: t}
			}
		} else {
			msg = Msg{owner: r.owner, doc: r.doc, text: r.readText(j.text.page)}
		}
		if r.done(j) && (msg.tile != nil || msg.text != nil || msg.measured != nil) && r.ctx.Err() == nil {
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
	key := r.content + "/" + strconv.Itoa(page)
	text, err := r.library.pages.Load(r.ctx, key, func(ctx context.Context) (*pdfdoc.PageText, error) { return r.doc.Text(ctx, page) })
	if err != nil {
		r.library.pages.Forget(key)
	}
	if r.ctx.Err() != nil {
		return nil
	}
	return &pageText{page: page, text: text, err: err}
}

// drawTile draws the pages of a tile over the background, adds its
// highlights and prepares the picture for the terminal.
func (r *renderer) drawTile(ctx context.Context, j *tileJob) *tile {
	if j.rect.Empty() || j.rect.Dx() > pdfdoc.MaxBitmapPixels/j.rect.Dy() {
		return &tile{key: j.key, err: pdfdoc.ErrDamaged}
	}
	var base *raster
	var offset, source image.Point
	var err error
	if j.clean != nil {
		// Crop before filtering and quantization. Both the clean tile
		// and its marker coordinates stay unchanged around the patch.
		patch, origin := j.highlightPatch()
		source = patch.rect.Min.Sub(j.rect.Min)
		base, offset, j = &raster{paper: j.clean.paper}, origin, &patch
	} else {
		key := j.rasterKey(r.content)
		base, err = r.library.tiles.Load(ctx, key, func(ctx context.Context) (*raster, error) {
			return r.paintTile(ctx, j)
		})
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			r.library.tiles.Forget(key)
			return &tile{key: j.key, err: err}
		}
	}
	if len(j.marks) > 0 {
		pixels := image.NewRGBA(image.Rectangle{Max: j.rect.Size()})
		draw.Draw(pixels, pixels.Rect, base.paper, source, draw.Src)
		if err := r.finishTile(ctx, j, pixels, j.marks); err != nil {
			return &tile{key: j.key, err: err}
		}
		base = &raster{pixels: pixels}
	}
	resource, err := base.resource(ctx, j.protocol)
	if ctx.Err() != nil {
		return nil
	}
	if err != nil {
		return &tile{key: j.key, err: err}
	}
	t := &tile{key: j.key, image: resource, pixels: base.pixels, stride: j.cells.X, clean: j.clean, offset: offset}
	if resource != nil {
		t.paper = base.paper
		// Generate only the actual tile grid, off Update.
		t.markers = make([]string, j.cells.X*j.cells.Y)
		for row := range j.cells.Y {
			for col := range j.cells.X {
				t.markers[row*t.stride+col] = rendering.ImagePlaceholder(resource.ID(), row, col)
			}
		}
	}
	return t
}

// highlightPatch aligns the marked rectangle to whole terminal cells.
func (j tileJob) highlightPatch() (tileJob, image.Point) {
	var rect image.Rectangle
	for _, m := range j.marks {
		rect = rect.Union(image.Rect(m.x0, m.y0, m.x1, m.y1))
	}
	rect = rect.Intersect(j.rect).Sub(j.rect.Min)
	cw, ch := j.rect.Dx()/j.cells.X, j.rect.Dy()/j.cells.Y
	start := image.Pt(rect.Min.X/cw, rect.Min.Y/ch)
	end := image.Pt((rect.Max.X+cw-1)/cw, (rect.Max.Y+ch-1)/ch)
	j.rect = image.Rect(start.X*cw, start.Y*ch, end.X*cw, end.Y*ch).Add(j.rect.Min)
	j.cells = end.Sub(start)
	return j, start
}

// paintTile keeps the original paper for highlights. A light or original
// page already is its paper and needs no copy.
func (r *renderer) paintTile(ctx context.Context, j *tileJob) (*raster, error) {
	clean := image.NewRGBA(image.Rectangle{Max: j.rect.Size()})
	fill(clean, clean.Rect, j.colors.bg)
	for i := range j.pages {
		if j.bottomFirst {
			i = len(j.pages) - 1 - i
		}
		part := j.pages[i]
		box := part.box.Intersect(j.rect)
		if box.Empty() {
			continue
		}
		// The page's edge: one pixel of the border color around it.
		edge := part.box.Inset(-1).Intersect(j.rect)
		fill(clean, edge.Sub(j.rect.Min), j.colors.edge)
		fill(clean, box.Sub(j.rect.Min), paper)
		clip := box.Sub(part.box.Min)
		var pictures []photo
		if j.colors.page.Dark() || clip.Dx() < part.box.Dx() {
			objects, err := r.photos(ctx, part.page)
			if err != nil && (j.colors.page.Dark() || ctx.Err() != nil) {
				return nil, err
			}
			pictures = objects
		}
		sheet, err := r.renderPart(ctx, part, j, clip, pictures)
		if err != nil {
			return nil, err
		}
		draw.Draw(clean, box.Sub(j.rect.Min), sheet, clip.Min, draw.Src)
		if j.colors.page.Dark() {
			for i := range pictures {
				pictures[i].sample(sheet, j.scale)
			}
		}
	}
	base := &raster{paper: clean, pixels: clean}
	if j.colors.page.Dark() {
		base.pixels = image.NewRGBA(clean.Rect)
		copy(base.pixels.Pix, clean.Pix)
		if err := r.finishTile(ctx, j, base.pixels, nil); err != nil {
			return nil, err
		}
	}
	return base, nil
}

// Highlights go on paper before the theme adapts it. Photographs keep
// their colors.
func (r *renderer) finishTile(ctx context.Context, j *tileJob, clean *image.RGBA, marks []mark) error {
	for _, m := range marks {
		c := j.colors.match
		switch m.kind {
		case markCurrent:
			c = j.colors.current
		case markSelection:
			c = j.colors.selection
		}
		highlight(clean, image.Rect(m.x0, m.y0, m.x1, m.y1).Sub(j.rect.Min), c)
	}
	filter := j.colors.page.Filter()
	if !filter.Active() {
		return nil
	}
	for _, part := range j.pages {
		box := part.box.Intersect(j.rect)
		if box.Empty() {
			continue
		}
		photos, err := r.photos(ctx, part.page)
		if err != nil {
			return err
		}
		var keep, backdrops []image.Rectangle
		for i := range photos {
			p := &photos[i]
			whole := p.bounds(j.scale).Add(part.box.Min).Sub(j.rect.Min)
			if whole.Intersect(box.Sub(j.rect.Min)).Empty() {
				continue
			}
			treatment := p.treatment.Load()
			if treatment == uint32(recolor.Adapt) {
				continue
			}
			keep = append(keep, whole)
			if treatment == uint32(recolor.Backdrop) {
				backdrops = append(backdrops, whole)
			}
		}
		area := box.Sub(j.rect.Min)
		filter.RGBAExcept(clean, area, keep)
		if len(backdrops) == 0 {
			continue
		}
		// Text drawn over a cut-out, such as a figure's label, takes the
		// page's ink first; then the backdrop around it adapts.
		text, err := r.library.pages.Load(ctx, r.content+"/"+strconv.Itoa(part.page), func(ctx context.Context) (*pdfdoc.PageText, error) {
			return r.doc.Text(ctx, part.page)
		})
		if err != nil {
			r.library.pages.Forget(r.content + "/" + strconv.Itoa(part.page))
			text = nil
		}
		// Loose character boxes overlap, and so may pictures: filter each
		// pixel once.
		mask := make([]bool, area.Dx()*area.Dy())
		for _, whole := range backdrops {
			inside := whole.Intersect(area)
			for i := 0; text != nil && i < len(text.Boxes); i++ {
				b := text.Boxes[i]
				if b.Empty() || unicode.IsSpace(text.Text[i]) {
					continue
				}
				glyph := image.Rect(int(math.Floor(b.X0*j.scale)), int(math.Floor(b.Y0*j.scale)),
					int(math.Ceil(b.X1*j.scale)), int(math.Ceil(b.Y1*j.scale))).Add(part.box.Min).Sub(j.rect.Min).Intersect(inside)
				for y := glyph.Min.Y; y < glyph.Max.Y; y++ {
					row := mask[(y-area.Min.Y)*area.Dx():]
					for x := glyph.Min.X; x < glyph.Max.X; x++ {
						row[x-area.Min.X] = true
					}
				}
			}
		}
		filter.RGBAMask(clean, area, mask)
		for _, whole := range backdrops {
			filter.Backdrop(clean, whole.Intersect(area), whole)
		}
	}
	return nil
}

// Each image is classified once, from the unmarked pixels of the first
// sheet that shows it. No second PDFium render is needed for dark mode.
type photo struct {
	box       pdfdoc.Box
	once      sync.Once
	treatment atomic.Uint32
}

func (p *photo) bounds(scale float64) image.Rectangle {
	return image.Rect(int(math.Floor(p.box.X0*scale)), int(math.Floor(p.box.Y0*scale)),
		int(math.Ceil(p.box.X1*scale)), int(math.Ceil(p.box.Y1*scale)))
}

func (p *photo) sample(sheet *image.RGBA, scale float64) {
	rect := p.bounds(scale).Intersect(sheet.Rect)
	if !rect.Empty() {
		p.once.Do(func() {
			if rect.Dx() >= 4 && rect.Dy() >= 4 {
				p.treatment.Store(uint32(recolor.Analyze(sheet, rect).Treatment(false)))
			}
		})
	}
}

func (r *renderer) photos(ctx context.Context, page int) ([]photo, error) {
	key := r.content + "/photos/" + strconv.Itoa(page)
	got, err := r.library.photos.Load(ctx, key, func(ctx context.Context) ([]photo, error) {
		images, err := r.doc.Images(ctx, page)
		if err != nil || len(images) == 0 {
			return nil, err
		}
		out := make([]photo, len(images))
		for i, b := range images {
			out[i].box = b
		}
		return out, nil
	})
	if err != nil && ctx.Err() == nil {
		r.library.photos.Forget(key)
	}
	return got, err
}

// One clipped page strip serves every tile it covers. A sliver of the
// next page never forces PDFium to render all its off-screen images.
func (r *renderer) renderPart(ctx context.Context, part pagePart, j *tileJob, clip image.Rectangle, pictures []photo) (*image.RGBA, error) {
	area := part.box.Intersect(j.band).Sub(part.box.Min)
	// Decode independent columns in parallel. If a scan crosses the
	// column boundary, both tiles should instead share the same decode.
	column := area.Intersect(image.Rect(clip.Min.X, area.Min.Y, clip.Max.X, area.Max.Y))
	shared := false
	for i := range pictures {
		if rect := pictures[i].bounds(j.scale).Intersect(area); rect.Overlaps(column) && !rect.In(column) {
			shared = true
			break
		}
	}
	if !shared {
		area = column
	}
	if !clip.In(area) || area.Empty() || area.Dx() > (2<<20)/area.Dy() {
		area = clip
	}
	key := fmt.Sprintf("%s/%d/%x/%v", r.content, part.page, j.scale, area)
	sheet, err := r.library.sheets.Load(ctx, key, func(ctx context.Context) (*image.RGBA, error) {
		page := image.NewRGBA(area)
		return page, r.doc.Render(ctx, part.page, j.scale, area, page, area.Min)
	})
	if err != nil && ctx.Err() == nil {
		r.library.sheets.Forget(key)
	}
	return sheet, err
}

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
