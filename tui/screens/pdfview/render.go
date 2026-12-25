package pdfview

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"math"
	"slices"
	"strconv"
	"sync"

	tea "charm.land/bubbletea/v2"

	"crude/tui/pdfdoc"
	"crude/tui/recolor"
	"crude/tui/rendering"
	"crude/tui/theme"
)

// Msg carries a worker's result, or a step of a scroll animation, to the
// Bubble Tea program. The owner passes it back to the Screen with Apply.
type Msg struct {
	owner *Screen
	doc   *pdfdoc.Document // the document the result is from

	tile      *tile
	measured  *measureResult
	outline   *outlineResult
	label     *labelResult
	text      *pageText
	opened    *openResult
	refreshed *refreshResult
	found     *searchBatch
	followed  *followed
	palette   *inkPictureResult
	frame     uint64 // animation step, when not zero
	job       any    // the key of the job that this answers
}

// markKind is what a highlight shows.
type markKind uint8

const (
	markMatch markKind = iota
	markCurrent
	markSelection
	markSaved
	markGuest // the frame of an agent's place
	markDrawing
)

// mark is a highlight rectangle in document pixels.
type mark struct {
	x0, y0, x1, y1 int
	kind           markKind
	art            *artwork // the picture of a markDrawing
	tint           uint8    // the crayon of a saved highlight, from one
}

// tileKey names one picture: a tile of one layout with its highlights.
type tileKey struct {
	layout   uint64
	row, col int
	marks    uint64 // hash of the highlights on the tile, 0 for none
}

// tile is a finished picture of part of the document.
type tile struct {
	tilePixels
	key     tileKey
	err     error
	clean   *tile
	patches []tilePixels // disjoint native highlights over the clean tile
}

// tilePixels is immutable after publication. A worker can reuse a finished
// band without holding a reference to any of the previous selection's peers.
type tilePixels struct {
	markers rendering.ImagePlaceholders
	stride  int
	image   *tea.TerminalImage
	pixels  *image.RGBA
	offset  image.Point // origin in the clean tile's cells
	marks   uint64
}

// tileJob is everything a worker needs to draw a tile.
type tileJob struct {
	bottomFirst bool // start a crossing tile on the second page, without changing its cache key
	clean       *tile
	previous    []tilePixels
	cells       image.Point
	key         tileKey
	rect        image.Rectangle // in document pixels, with the extra cell
	whole       image.Rectangle // the tile, when rect is one of its bands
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
	bg, edge, match, current, selection, saved, guest color.RGBA
	inks                                              [theme.InkCount]color.RGBA
	page                                              recolor.Theme
}

type textJob struct{ page int }
type measureJob struct{ start int }
type outlineResult struct {
	entries []pdfdoc.OutlineItem
	err     error
}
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
	outline bool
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
	// posted are the answers on their way to the view. A view that draws
	// frames meanwhile still lacks them, and must not ask again.
	posted         map[any]bool
	workers        int
	outlineStarted bool
	library        *Library
	content        string
}

func newRenderer(owner *Screen, doc *pdfdoc.Document, post func(tea.Msg), content string) *renderer {
	ctx, stop := context.WithCancel(context.Background())
	return &renderer{owner: owner, doc: doc, post: post, ctx: ctx, stop: stop,
		running: make(map[any]*job), posted: make(map[any]bool), library: owner.library, content: content}
}

// close cancels the queued and in-flight work of this document.
func (r *renderer) close() {
	r.stop()
	r.mu.Lock()
	r.queue = nil
	r.mu.Unlock()
}

func (j *job) key() any {
	if j.outline {
		return "outline"
	}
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
		if j.outline && r.outlineStarted {
			continue
		}
		key := j.key()
		if r.posted[key] {
			continue
		}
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
	if j.outline {
		r.outlineStarted = true
	}
	r.queue[0] = job{}
	r.queue = r.queue[1:]
	ctx, cancel := context.WithCancel(r.ctx)
	j.cancel = cancel
	r.running[j.key()] = &j
	return &j, ctx
}

// done ends a job. An answer goes to the view, unless nobody wants it now.
func (r *renderer) done(j *job, answer *Msg) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	j.cancel()
	key := j.key()
	if r.running[key] != j {
		return false
	}
	delete(r.running, key)
	if *answer == (Msg{}) || r.ctx.Err() != nil {
		return false
	}
	answer.job = key
	r.posted[key] = true
	return true
}

// took says that the view has an answer. It can ask the same again.
func (r *renderer) took(key any) {
	if r == nil || key == nil {
		return
	}
	r.mu.Lock()
	delete(r.posted, key)
	r.mu.Unlock()
}

func (r *renderer) work() {
	for {
		j, ctx := r.next()
		if j == nil {
			return
		}
		var msg Msg
		if j.outline {
			entries, err := r.doc.ReadOutline(ctx)
			msg = Msg{owner: r.owner, doc: r.doc, outline: &outlineResult{entries, err}}
		} else if j.measure != nil {
			start := j.measure.start
			pages, err := r.doc.Measure(r.ctx, start, min(start+pdfdoc.PageWindow, len(r.doc.Info().Pages)))
			msg = Msg{owner: r.owner, doc: r.doc, measured: &measureResult{start, pages, err}}
		} else if j.tile != nil {
			if t := r.drawTile(ctx, j.tile); t != nil {
				msg = Msg{owner: r.owner, doc: r.doc, tile: t}
			}
		} else {
			if text := r.readText(j.text.page); text != nil {
				msg = Msg{owner: r.owner, doc: r.doc, text: text}
			}
		}
		if r.done(j, &msg) {
			r.post(msg)
		}
	}
}

// pageText is a page's text, or why it could not be read.
type pageText struct {
	page   int
	text   *pdfdoc.PageText
	err    error
	blocks []pdfdoc.Box
}

// Coarse bounds let pointer events skip distant characters. Build once on
// the text worker, independently of zoom and the terminal's cell size.
const hitBlock = 32

func (pt *pageText) indexBoxes() {
	if pt.text == nil {
		return
	}
	pt.blocks = make([]pdfdoc.Box, (len(pt.text.Boxes)+hitBlock-1)/hitBlock)
	for i, b := range pt.text.Boxes {
		block := &pt.blocks[i/hitBlock]
		*block = block.Union(b)
	}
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
	pt := &pageText{page: page, text: text, err: err}
	pt.indexBoxes()
	return pt
}

// drawTile draws the pages of a tile over the background, adds its
// highlights and prepares the picture for the terminal.
func (r *renderer) drawTile(ctx context.Context, j *tileJob) *tile {
	if j.rect.Empty() || j.rect.Dx() > pdfdoc.MaxBitmapPixels/j.rect.Dy() {
		return &tile{key: j.key, err: pdfdoc.ErrDamaged}
	}
	if j.clean != nil {
		return r.drawHighlights(ctx, j)
	}
	key := j.rasterKey(r.content)
	base, err := r.library.tiles.Load(ctx, key, func(ctx context.Context) (*raster, error) {
		return r.paintTile(ctx, j)
	})
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		r.library.tiles.Forget(key)
		return &tile{key: j.key, err: err}
	}
	if len(j.marks) > 0 {
		// The cell preview has no separate native highlight layer.
		if base, err = r.tinted(ctx, j, base.pixels, image.Point{}); err != nil {
			return nil
		}
	}
	pic, err := base.prepare(ctx, j.protocol, j.cells)
	if ctx.Err() != nil {
		return nil
	}
	return &tile{key: j.key, tilePixels: pic, err: err}
}

func (r *raster) prepare(ctx context.Context, protocol tea.ImageProtocol, cells image.Point) (tilePixels, error) {
	resource, err := r.resource(ctx, protocol)
	if err != nil {
		return tilePixels{}, err
	}
	pic := tilePixels{image: resource, pixels: r.pixels, stride: cells.X}
	if resource != nil {
		pic.markers = rendering.NewImagePlaceholders(resource.ID(), cells.X, cells.Y)
	}
	return pic, nil
}

// maxWholeDrawing is the largest drawing kept in one piece for every tile.
// Closer zooms draw only the part that each tile shows.
const maxWholeDrawing = 4 << 20

func (r *renderer) artPixels(ctx context.Context, a *artwork, tile image.Rectangle, page recolor.Theme) (*image.NRGBA, error) {
	size := a.box.Size()
	region := image.Rectangle{Max: size}
	if a.live || size.X > maxWholeDrawing/size.Y {
		region = region.Intersect(tile.Sub(a.box.Min))
	}
	if a.live {
		// The stroke under the pointer changes with each motion.
		pic, err := a.Draw(ctx, size, region)
		if err == nil {
			page.Filter().NRGBA(pic, pic.Rect)
		}
		return pic, err
	}
	key := fmt.Sprintf("%s/%v/%v/%s", a.key, size, region, page.Key())
	pic, err := r.library.art.Load(ctx, key, func(ctx context.Context) (*image.NRGBA, error) {
		pic, err := a.Draw(ctx, size, region)
		if err == nil {
			// Drawings are ink on paper, like the page they lie on.
			page.Filter().NRGBA(pic, pic.Rect)
		}
		return pic, err
	})
	if err != nil && ctx.Err() == nil {
		r.library.art.Forget(key)
	}
	return pic, err
}

// artTheme is how a drawing adapts to a dark page. It follows the paper that
// it lies on: a scan or a photograph that keeps its own colors keeps those of
// the ink on it. A colorful illustration always keeps its own.
func (r *renderer) artTheme(ctx context.Context, j *tileJob, a *artwork) recolor.Theme {
	if !j.colors.page.Dark() || a.own {
		return recolor.Theme{}
	}
	center := a.box.Min.Add(a.box.Size().Div(2))
	for _, part := range j.pages {
		if !center.In(part.box) {
			continue
		}
		pictures, err := r.photos(ctx, part.page)
		if err != nil {
			break
		}
		for i := range pictures {
			p := &pictures[i]
			if center.Sub(part.box.Min).In(p.bounds(j.scale)) && p.treat(nil, image.Rectangle{}, r.wholePicture(ctx, part.page)) == recolor.Keep {
				return recolor.Theme{}
			}
		}
	}
	return j.colors.page
}

// wholePicture returns how to draw all of one picture of a page, small.
func (r *renderer) wholePicture(ctx context.Context, page int) func(pdfdoc.Box) *image.RGBA {
	return func(b pdfdoc.Box) *image.RGBA {
		const side = 256
		scale := min(1, side/max(1, b.X1-b.X0, b.Y1-b.Y0))
		box := (&photo{box: b}).bounds(scale)
		if box.Empty() {
			return nil
		}
		out := image.NewRGBA(image.Rectangle{Max: box.Size()})
		fill(out, out.Rect, paper)
		if r.doc.Render(ctx, page, scale, box, out, image.Point{}) != nil {
			return nil
		}
		return out
	}
}

// tinted adds a tile's marks to clean pixels. Drawings go on the paper
// first, so a highlight or selection tints them like printed ink. An error
// means the work was cancelled.
func (r *renderer) tinted(ctx context.Context, j *tileJob, clean *image.RGBA, source image.Point) (*raster, error) {
	pixels := image.NewRGBA(image.Rectangle{Max: j.rect.Size()})
	draw.Draw(pixels, pixels.Rect, clean, source, draw.Src)
	drawn := false
	for _, m := range j.marks {
		if m.art == nil {
			continue
		}
		pic, err := r.artPixels(ctx, m.art, j.whole, r.artTheme(ctx, j, m.art))
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			continue // a damaged drawing never hides its page
		}
		part := image.Rect(m.x0, m.y0, m.x1, m.y1)
		draw.Draw(pixels, part.Sub(j.rect.Min), pic, part.Min.Sub(m.art.box.Min), draw.Over)
		drawn = true
	}
	if drawn {
		clean, source = &image.RGBA{Pix: slices.Clone(pixels.Pix), Stride: pixels.Stride, Rect: pixels.Rect}, image.Point{}
	}
	dark := j.colors.page.Dark()
	for _, m := range j.marks {
		if m.art != nil {
			continue
		}
		c := j.colors.match
		switch m.kind {
		case markSaved:
			c = j.colors.saved
			if m.tint > 0 && m.tint <= theme.InkCount {
				c = j.colors.inks[m.tint-1]
			}
		case markCurrent:
			c = j.colors.current
		case markSelection:
			c = j.colors.selection
		case markGuest:
			at := image.Rect(m.x0, m.y0, m.x1, m.y1).Sub(j.rect.Min)
			draw.Draw(pixels, at, image.NewUniform(j.colors.guest), image.Point{}, draw.Src)
			continue
		}
		highlight(pixels, clean, source, image.Rect(m.x0, m.y0, m.x1, m.y1).Sub(j.rect.Min), c, dark)
	}
	return &raster{pixels: pixels}, nil
}

// Keep short highlights in one placement. For a longer selection, stripe
// on fixed cell boundaries so only the moving end needs quantization and
// transmission. All bands commit together under the same tile key.
func (r *renderer) drawHighlights(ctx context.Context, j *tileJob) *tile {
	t := &tile{key: j.key, clean: j.clean, tilePixels: j.clean.tilePixels}
	full, _ := j.highlightPatch()
	ch := j.rect.Dy() / j.cells.Y
	step := j.rect.Dy()
	if full.cells.Y > 3 {
		step = 2 * ch
	}
	var clipped []mark
	for y := j.rect.Min.Y; y < j.rect.Max.Y; y += step {
		if ctx.Err() != nil {
			return nil
		}
		part := *j
		if step < j.rect.Dy() {
			band := image.Rect(j.rect.Min.X, y, j.rect.Max.X, min(y+step, j.rect.Max.Y))
			clipped = clipMarks(clipped[:0], j.marks, band)
			if len(clipped) == 0 {
				continue
			}
			part.marks = clipped
		}
		patch, at := part.highlightPatch()
		hash := hashMarks(patch.marks)
		var pic tilePixels
		for _, old := range j.previous {
			if old.marks == hash && old.offset == at && old.pixels.Rect.Size() == patch.rect.Size() {
				pic = old
				break
			}
		}
		if pic.image == nil {
			base, err := r.tinted(ctx, &patch, j.clean.pixels, patch.rect.Min.Sub(j.rect.Min))
			if err != nil {
				return nil
			}
			pic, err = base.prepare(ctx, j.protocol, patch.cells)
			if ctx.Err() != nil {
				return nil
			}
			if err != nil {
				return &tile{key: j.key, err: err}
			}
			pic.offset, pic.marks = at, hash
		}
		t.patches = append(t.patches, pic)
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

// paintTile assembles immutable page strips. No second copy of the page
// or extraction of the text layer is needed for a selection.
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
	}
	return &raster{pixels: clean}, nil
}

// Adapt the unmarked strip once, before cutting it into terminal tiles. In
// particular, the edge of a highlight patch is never the edge of a picture.
func adaptSheet(sheet *image.RGBA, images []photo, scale float64, page recolor.Theme, whole func(pdfdoc.Box) *image.RGBA) {
	filter := page.Filter()
	var keep, backdrops []image.Rectangle
	for i := range images {
		p := &images[i]
		box := p.bounds(scale)
		if !box.Overlaps(sheet.Rect) {
			continue
		}
		treatment := p.treat(sheet, box, whole)
		if treatment != recolor.Adapt {
			keep = append(keep, box)
		}
		if treatment == recolor.Backdrop {
			backdrops = append(backdrops, box)
		}
	}
	filter.RGBAExcept(sheet, sheet.Rect, keep)
	for _, box := range backdrops {
		// Layered artwork is already composited by PDFium. Never recolor
		// a second picture through the first picture's white matte.
		if !overlappingImage(box, keep) {
			filter.Backdrop(sheet, sheet.Rect, box)
		}
	}
}

func overlappingImage(box image.Rectangle, images []image.Rectangle) bool {
	seen := false
	for _, other := range images {
		if box.Overlaps(other) {
			if seen || box != other {
				return true
			}
			seen = true
		}
	}
	return false
}

// Each image is classified once, from the unmarked pixels of the first sheet
// that shows it. A second, small PDFium render is needed only when that sheet
// shows too little of it, such as the blank margin of a scan.
type photo struct {
	box       pdfdoc.Box
	mu        sync.Mutex
	decided   bool
	treatment recolor.Treatment
}

func (p *photo) bounds(scale float64) image.Rectangle {
	return image.Rect(int(math.Floor(p.box.X0*scale)), int(math.Floor(p.box.Y0*scale)),
		int(math.Ceil(p.box.X1*scale)), int(math.Ceil(p.box.Y1*scale)))
}

// treat decides how a picture adapts. A failed read decides nothing: the
// picture keeps its colors until another sheet shows it.
func (p *photo) treat(sheet *image.RGBA, box image.Rectangle, whole func(pdfdoc.Box) *image.RGBA) recolor.Treatment {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.decided {
		return p.treatment
	}
	var analysis recolor.Analysis
	enough := false
	if sheet != nil {
		if rect := box.Intersect(sheet.Rect); rect.Dx() >= 4 && rect.Dy() >= 4 {
			analysis = recolor.Analyze(sheet, box)
			// Never infer that a whole figure is flat paper from a sliver
			// of empty margin in the first visible strip.
			enough = !analysis.Solid || rect == box
		}
	}
	if !enough {
		if whole == nil {
			return recolor.Keep
		}
		all := whole(p.box)
		if all == nil {
			return recolor.Keep
		}
		analysis = recolor.Analyze(all, all.Rect)
	}
	p.decided, p.treatment = true, analysis.Treatment(false)
	return p.treatment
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
	key := fmt.Sprintf("%s/%d/%x/%v/%s", r.content, part.page, j.scale, area, j.colors.page.Key())
	sheet, err := r.library.sheets.Load(ctx, key, func(ctx context.Context) (*image.RGBA, error) {
		page := image.NewRGBA(area)
		if err := r.doc.Render(ctx, part.page, j.scale, area, page, area.Min); err != nil {
			return nil, err
		}
		if j.colors.page.Dark() {
			adaptSheet(page, pictures, j.scale, j.colors.page, r.wholePicture(ctx, part.page))
		}
		return page, ctx.Err()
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

// Read each tint from the clean displayed pixels. Overlaps (including
// outward rounding to pixels) apply the last mark exactly once. Light paper
// uses multiply; dark paper gets a translucent wash, never a second inversion.
func highlight(img, clean *image.RGBA, origin image.Point, r image.Rectangle, c color.RGBA, dark bool) {
	r = r.Intersect(img.Rect)
	for y := r.Min.Y; y < r.Max.Y; y++ {
		dst := img.Pix[img.PixOffset(r.Min.X, y):][:r.Dx()*4]
		src := clean.Pix[clean.PixOffset(origin.X+r.Min.X, origin.Y+y):][:len(dst)]
		for i := 0; i < len(dst); i += 4 {
			if dark {
				dst[i] = uint8((5*uint16(src[i]) + 3*uint16(c.R)) >> 3)
				dst[i+1] = uint8((5*uint16(src[i+1]) + 3*uint16(c.G)) >> 3)
				dst[i+2] = uint8((5*uint16(src[i+2]) + 3*uint16(c.B)) >> 3)
			} else {
				dst[i] = uint8(uint16(src[i]) * uint16(c.R) / 255)
				dst[i+1] = uint8(uint16(src[i+1]) * uint16(c.G) / 255)
				dst[i+2] = uint8(uint16(src[i+2]) * uint16(c.B) / 255)
			}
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
