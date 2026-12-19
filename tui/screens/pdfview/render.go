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
}

// tileJob is everything a worker needs to draw a tile.
type tileJob struct {
	cells    image.Point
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
	running map[any]bool
	workers int
	library *Library
	content string
}

func newRenderer(owner *Screen, doc *pdfdoc.Document, post func(tea.Msg), content string) *renderer {
	ctx, stop := context.WithCancel(context.Background())
	return &renderer{owner: owner, doc: doc, post: post, ctx: ctx, stop: stop,
		running: make(map[any]bool), library: owner.library, content: content}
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
		delete(r.running, jobKey(queued))
	}
	clear(r.queue)
	r.queue = r.queue[:0]
	for _, j := range jobs {
		if !r.running[jobKey(j)] {
			r.running[jobKey(j)] = true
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
		if j.measure != nil {
			start := j.measure.start
			pages, err := r.doc.Measure(r.ctx, start, min(start+64, len(r.doc.Info().Pages)))
			msg = Msg{owner: r.owner, doc: r.doc, measured: &measureResult{start, pages, err}}
		} else if j.tile != nil {
			if t := r.drawTile(j.tile); t != nil {
				msg = Msg{owner: r.owner, doc: r.doc, tile: t}
			}
		} else {
			msg = Msg{owner: r.owner, doc: r.doc, text: r.readText(j.text.page)}
		}
		r.done(j)
		if (msg.tile != nil || msg.text != nil || msg.measured != nil) && r.ctx.Err() == nil {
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
func (r *renderer) drawTile(j *tileJob) *tile {
	if j.rect.Empty() || j.rect.Dx() > pdfdoc.MaxBitmapPixels/j.rect.Dy() {
		return &tile{key: j.key, err: pdfdoc.ErrDamaged}
	}
	key := j.rasterKey(r.content)
	base, err := r.library.tiles.Load(r.ctx, key, func(ctx context.Context) (*raster, error) {
		pixels, err := r.paintTile(ctx, j, nil)
		return &raster{pixels: pixels}, err
	})
	if err != nil {
		r.library.tiles.Forget(key)
		return &tile{key: j.key, err: err}
	}
	pixels := base.pixels
	if len(j.marks) > 0 {
		// Highlights go on the paper before it adapts to the theme, so a
		// match keeps its color and the text over it stays readable.
		if pixels, err = r.paintTile(r.ctx, j, j.marks); err != nil {
			return &tile{key: j.key, err: err}
		}
		base = &raster{pixels: pixels}
	}
	resource := base.resource(j.protocol)
	if r.ctx.Err() != nil {
		return nil
	}
	t := &tile{key: j.key, image: resource, pixels: pixels, stride: j.cells.X}
	// Generate only the actual tile grid, off Update. Only the image ID
	// changes on a marked copy; the shared pixels stay immutable.
	if resource != nil {
		t.markers = make([]string, j.cells.X*j.cells.Y)
		for row := range j.cells.Y {
			for col := range j.cells.X {
				t.markers[row*t.stride+col] = rendering.ImagePlaceholder(resource.ID(), row, col)
			}
		}
	}
	return t
}

// paintTile draws the tile's pages on paper, adds the highlights and
// adapts the pages to a dark theme. Photographs keep their colors.
func (r *renderer) paintTile(ctx context.Context, j *tileJob, marks []mark) (*image.RGBA, error) {
	clean := image.NewRGBA(image.Rectangle{Max: j.rect.Size()})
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
		if err := r.renderPart(ctx, part, j.scale, clip, clean, box.Min.Sub(j.rect.Min)); err != nil {
			return nil, err
		}
	}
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
		return clean, nil
	}
	for _, part := range j.pages {
		box := part.box.Intersect(j.rect)
		if box.Empty() {
			continue
		}
		photos, err := r.photos(ctx, part.page, part.box.Size(), j.scale)
		if err != nil {
			return nil, err
		}
		var keep, backdrops []image.Rectangle
		for _, p := range photos {
			b := p.box
			whole := image.Rect(int(math.Floor(b.X0*j.scale)), int(math.Floor(b.Y0*j.scale)),
				int(math.Ceil(b.X1*j.scale)), int(math.Ceil(b.Y1*j.scale))).Add(part.box.Min).Sub(j.rect.Min)
			if whole.Intersect(box.Sub(j.rect.Min)).Empty() {
				continue
			}
			keep = append(keep, whole)
			if p.backdrop {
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
	return clean, nil
}

// photoSheetWidth is the width of the page drawing that tells photographs
// from drawings: large enough for each image to show what it is, small
// enough to draw quickly. Every zoom and tile reads the same answer.
const photoSheetWidth = 800

// photo is a raster image of a page that keeps its colors on a dark page,
// in points. backdrop marks one whose white backdrop takes the page color.
type photo struct {
	box      pdfdoc.Box
	backdrop bool
}

// photos returns the raster images of a page that look like photographs.
// A dark page keeps them as they are; drawings, plots and scans made for
// paper adapt with the rest of the page.
func (r *renderer) photos(ctx context.Context, page int, size image.Point, scale float64) ([]photo, error) {
	key := r.content + "/photos/" + strconv.Itoa(page)
	got, err := r.library.photos.Load(ctx, key, func(ctx context.Context) ([]photo, error) {
		images, err := r.doc.Images(ctx, page)
		if err != nil || len(images) == 0 {
			return nil, err
		}
		w, h := float64(size.X)/scale, float64(size.Y)/scale
		s := math.Min(4, photoSheetWidth/math.Max(1, w))
		sheet := image.NewRGBA(image.Rect(0, 0, max(1, int(math.Ceil(w*s))), max(1, int(math.Ceil(h*s)))))
		var out []photo
		if sheet.Rect.Dx() > pdfdoc.MaxBitmapPixels/sheet.Rect.Dy() {
			for _, b := range images {
				out = append(out, photo{box: b})
			}
			return out, nil
		}
		if err := r.doc.Render(ctx, page, s, sheet.Rect, sheet, image.Point{}); err != nil {
			return nil, err
		}
		for _, b := range images {
			rect := image.Rect(int(b.X0*s), int(b.Y0*s), int(math.Ceil(b.X1*s)), int(math.Ceil(b.Y1*s))).Intersect(sheet.Rect)
			// An image too small to judge stays as it is.
			treatment := recolor.Keep
			if rect.Dx() >= 4 && rect.Dy() >= 4 {
				treatment = recolor.Analyze(sheet, rect).Treatment(false)
			}
			if treatment != recolor.Adapt {
				out = append(out, photo{box: b, backdrop: treatment == recolor.Backdrop})
			}
		}
		return out, nil
	})
	if err != nil {
		r.library.photos.Forget(key)
	}
	return got, err
}

// A scan is often one compressed image spanning many tiles. For a page
// within the working set, decode it once and copy the requested windows.
// High zoom and posters must never allocate a page-sized bitmap.
func (r *renderer) renderPart(ctx context.Context, part pagePart, scale float64, clip image.Rectangle, dst *image.RGBA, at image.Point) error {
	size := part.box.Size()
	if size.Y <= 0 || size.X > (2<<20)/size.Y {
		return r.doc.Render(ctx, part.page, scale, clip, dst, at)
	}
	key := fmt.Sprintf("%s/%d/%x/%dx%d", r.content, part.page, scale, size.X, size.Y)
	sheet, err := r.library.sheets.Load(ctx, key, func(ctx context.Context) (*image.RGBA, error) {
		page := image.NewRGBA(image.Rectangle{Max: size})
		return page, r.doc.Render(ctx, part.page, scale, page.Rect, page, image.Point{})
	})
	if err != nil {
		r.library.sheets.Forget(key)
		return err
	}
	draw.Draw(dst, image.Rectangle{Min: at, Max: at.Add(clip.Size())}, sheet, clip.Min, draw.Src)
	return nil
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
