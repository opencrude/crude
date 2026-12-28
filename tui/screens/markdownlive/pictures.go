package markdownlive

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/internal/logger"
	"crude/tui/cell"
	"crude/tui/imagepreview"
	"crude/tui/mathtext"
	"crude/tui/rendering"
	"crude/tui/ui"
)

// pictureKind is what a picture shows.
type pictureKind uint8

const (
	kindImage pictureKind = iota
	kindMath
	kindMermaid
	kindTypst
	kindHeading
)

// pictureRequest asks for one picture, fitted to at most maxCols × maxRows
// cells. source is an image's destination, TeX, Mermaid or Typst source,
// and preamble the Typst rules that come before a Typst part.
type pictureRequest struct {
	kind               pictureKind
	source             string
	preamble           string
	display            bool
	maxCols, maxRows   int
	scale              int
	ink, paper, cursor cell.Color
	// head and tail place the source in the document: one more than the
	// bytes before it and after it, or zero for no place. They are not
	// part of the key. An edit inside or above a part keeps one of them,
	// so the view can show the part's last drawing while the new one is
	// drawn (see places).
	head, tail int
	// editing is a drawing the caret is in. Its failure waits for a pause
	// in typing before it replaces the last drawing.
	editing bool
}

type picturePlace struct {
	offset           int
	kind             pictureKind
	display, fromEnd bool
}

// places names where a request is in its document, by the bytes before it
// and by the bytes after it. Headings have none: their pictures are their
// text, so an old one is never a stand-in.
func (r pictureRequest) places() [2]picturePlace {
	if r.kind == kindHeading || r.head == 0 {
		return [2]picturePlace{}
	}
	return [2]picturePlace{{r.head, r.kind, r.display, false}, {r.tail, r.kind, r.display, true}}
}

func (r pictureRequest) inlineFormula() bool {
	return !r.display && (r.kind == kindMath || r.kind == kindTypst)
}

// errorSettle is how long a failure of a drawing being typed in waits. An
// unfinished formula fails at most keystrokes; the last drawing stays.
const errorSettle = 700 * time.Millisecond

func (r pictureRequest) key() string {
	var buf [96]byte
	b := append(buf[:0], byte('0'+r.kind))
	if r.kind == kindHeading {
		b = append(b, byte(r.scale))
		for _, color := range []cell.Color{r.ink, r.paper, r.cursor} {
			b = append(b, color.R, color.G, color.B)
		}
	}
	if r.display {
		b = append(b, 'd')
	}
	if r.preamble != "" {
		b = append(b, ':')
		b = append(b, imagepreview.TextKey(r.preamble)...)
	}
	b = strconv.AppendInt(b, int64(r.maxCols), 10)
	b = strconv.AppendInt(append(b, 'x'), int64(r.maxRows), 10)
	b = append(b, '|')
	b = append(b, imagepreview.TextKey(r.source)...)
	return string(b)
}

// pictureResult is what the view knows of a picture now. Exactly one of
// picture, text, err and pending is set, or none when there is nothing to
// show, such as an image a terminal without graphics cannot draw.
type pictureResult struct {
	picture *ui.Picture
	reverse *ui.Picture // same heading glyphs in the block cursor's colors
	missing []headingGlyph
	// baseline is the row of an inline formula that lines up with the
	// text beside it.
	baseline int
	// text is math written as Unicode text where the terminal shows no
	// pictures.
	text    []string
	err     string
	pending bool
	// late marks a drawing that is still pending after drawPatience. Its
	// text shows until it is done.
	late    bool
	waitKey string // the actual cache key, including any narrower refit
	// stale marks the last drawing of the same place, shown while the
	// changed source draws. It is never a loading animation.
	stale bool
}

// waiting reports a drawing whose loading block shows. A late one shows its
// text instead.
func (r pictureResult) waiting() bool { return r.pending && !r.late }

// Pictures draws the pictures of a document. Its methods run on worker
// goroutines, never on the UI goroutine, and may take as long as they need.
// The view asks for each picture once per Pictures value: give the view a
// new value when the theme or the terminal's graphics change.
type Pictures interface {
	// Graphics is how the terminal draws pictures; tea.ImageNone means it
	// draws none.
	Graphics() ui.ImageGraphics
	// Image draws the image at destination, relative to the document.
	Image(ctx context.Context, destination string, maxCols, maxRows int) (*ui.Picture, error)
	// Math draws TeX and returns the row of its baseline.
	Math(ctx context.Context, tex string, display bool, maxCols, maxRows int) (*ui.Picture, int, error)
	// Mermaid draws a Mermaid diagram.
	Mermaid(ctx context.Context, source string, maxCols, maxRows int) (*ui.Picture, error)
	// Typst draws a part of a Typst document, after the rules in preamble,
	// and returns the row of an inline part's baseline.
	Typst(ctx context.Context, source, preamble string, display bool, maxCols, maxRows int) (*ui.Picture, int, error)
}

// PictureMsg delivers a finished picture to the view that asked for it.
type PictureMsg struct {
	owner *pictureCache
	ctx   context.Context
	gen   uint64
	key   string
	req   *pictureRequest
	res   pictureResult
	// skipped is a job that a newer request at its place replaced before
	// it started.
	skipped bool
	// late is a job that takes longer than drawPatience.
	late bool
}

// Context retires delivery with the drawing generation that produced it.
func (m PictureMsg) Context() context.Context { return m.ctx }

const maxPictureEntries = 512

func pictureBytes(result pictureResult) int64 {
	return max(128, result.picture.RasterBytes()+result.reverse.RasterBytes())
}

// pictureCache keeps the pictures of one view and draws missing ones on a
// few workers. It is used on the UI goroutine only; workers hand results
// back through deliver.
type pictureCache struct {
	source  Pictures
	deliver func(tea.Msg)
	gen     uint64
	entries map[string]*pictureEntry
	visible map[string]*pictureEntry
	bytes   int64
	// use counts lookups, to drop the least recently used entries.
	use    uint64
	ctx    context.Context
	cancel context.CancelFunc
	// File reads and cold block compilers must not strand inline math.
	mu                      sync.Mutex
	quick, inline, diagrams pictureQueue
	// version counts the pictures that arrived, so layouts that waited
	// for one lay out again.
	version uint64
	// mathText caches the Unicode text of formulas.
	mathText map[string][]string
	// drawn maps each place to the last drawing used there by layout.
	drawn map[picturePlace]string
	// wanted maps each place to the key asked for there last. A worker
	// skips a queued job that a newer request at its place replaced.
	// Guarded by mu.
	wanted map[picturePlace]string
}

type pictureQueue struct {
	jobs    []pictureJob
	workers int
	pending int // UI-owned, includes results waiting for delivery
}

type pictureEntry struct {
	res              pictureResult
	lastUse          uint64
	picture, reverse *ui.Picture
	seen             bool
	bytes            int64
	queue            *pictureQueue
	patience         *time.Timer
}

// A single paragraph or list can be larger than the reuse cache. Keep
// completed measurements until this block settles. Eviction clears the
// pixels even for an entry still referenced by an unfinished block.
type pictureProgress map[string]*pictureEntry

type pictureJob struct {
	ctx    context.Context
	source Pictures
	gen    uint64
	key    string
	req    *pictureRequest
	places [2]picturePlace
}

// maxPictureWorkers bounds general work, separate from inline and diagram jobs.
const maxPictureWorkers = 3

func newPictureCache(deliver func(tea.Msg)) *pictureCache {
	return &pictureCache{deliver: deliver, entries: map[string]*pictureEntry{}, mathText: map[string][]string{},
		visible: map[string]*pictureEntry{}, drawn: map[picturePlace]string{}, wanted: map[picturePlace]string{}}
}

// setSource starts over with a new picture source.
func (p *pictureCache) setSource(source Pictures) bool {
	if p.source == source {
		return false
	}
	p.close()
	p.source = source
	return true
}

// close retires the document generation and its position-based stand-ins.
func (p *pictureCache) close() {
	p.gen++
	p.version++
	clear(p.entries)
	p.bytes = 0
	clear(p.visible)
	clear(p.drawn)
	clear(p.mathText)
	if p.cancel != nil {
		p.cancel()
		p.cancel = nil
	}
	p.mu.Lock()
	p.quick.jobs, p.inline.jobs, p.diagrams.jobs = nil, nil, nil
	p.quick.pending, p.inline.pending, p.diagrams.pending = 0, 0, 0
	clear(p.wanted)
	p.mu.Unlock()
}

func (p *pictureCache) graphics() bool {
	return nativeGraphics(p.source)
}

func nativeGraphics(source Pictures) bool {
	if source == nil {
		return false
	}
	g := source.Graphics()
	return g.Protocol != tea.ImageNone && g.CellWidth > 0 && g.CellHeight > 0
}

// lookup returns what the view can show for r now, and starts drawing it
// when it is missing.
func (p *pictureCache) lookup(r pictureRequest) pictureResult {
	return p.measure(r, nil)
}

// A visible drawing can outlive its place in the reuse cache. It still
// supplies both its measurements and its pixels during an edit or reflow.
func (p *pictureCache) entry(key string) *pictureEntry {
	if e := p.entries[key]; e != nil {
		return e
	}
	return p.visible[key]
}

func (p *pictureCache) measure(r pictureRequest, progress *pictureProgress) pictureResult {
	// Without native graphics, math reads better as Unicode text than as
	// a cell preview.
	if r.kind == kindMath && !p.graphics() {
		return p.text(r)
	}
	if p.source == nil {
		return pictureResult{}
	}
	key := r.key()
	p.use++
	places := r.places()
	e := p.entry(key)
	if progress != nil {
		if old := (*progress)[key]; old != nil && !old.res.pending && (e == nil || e.res.pending) {
			return old.res
		}
		if *progress == nil && (e == nil || e.res.pending) {
			*progress = make(pictureProgress)
		}
	}
	if e == nil {
		q, limit := &p.quick, maxPictureWorkers
		if r.inlineFormula() {
			q, limit = &p.inline, 2
		} else if r.kind == kindMermaid {
			q, limit = &p.diagrams, 1
		}
		res := pictureResult{pending: true, waitKey: key}
		p.want(places, key)
		// Share the entry budget among the three queues. A full queue
		// retries on arrival, without displacing any in-flight result.
		if q.pending >= maxPictureEntries/3 {
			return p.standIn(r, places, res)
		}
		e = &pictureEntry{res: res, queue: q}
		p.entries[key] = e
		p.trim()
		q.pending++
		// Transfer one request from queue to delivery to the measured
		// drawing. A cache hit needs neither a copy nor an allocation.
		req := r
		p.start(q, limit, pictureJob{gen: p.gen, key: key, req: &req, places: places})
		if ctx, deliver, gen := p.ctx, p.deliver, p.gen; deliver != nil {
			e.patience = time.AfterFunc(drawPatience, func() {
				if ctx.Err() == nil {
					deliver(PictureMsg{owner: p, ctx: ctx, gen: gen, key: key, late: true})
				}
			})
		}
	} else if e.res.pending {
		p.want(places, key)
	}
	e.lastUse = p.use
	if progress != nil && *progress != nil {
		(*progress)[key] = e
	}
	if e.res.pending {
		return p.standIn(r, places, e.res)
	}
	// Only layout at the current position may change its stand-in, not
	// a late result from an earlier edit at the same byte offset.
	if e.res.picture != nil && places[0].offset != 0 {
		if len(p.drawn) > 4*maxPictureEntries {
			clear(p.drawn)
		}
		p.drawn[places[0]], p.drawn[places[1]] = key, key
	}
	return e.res
}

// want records the newest key asked for at each place.
func (p *pictureCache) want(places [2]picturePlace, key string) {
	if places[0].offset == 0 {
		return
	}
	p.mu.Lock()
	if len(p.wanted) > 4*maxPictureEntries {
		clear(p.wanted)
	}
	p.wanted[places[0]], p.wanted[places[1]] = key, key
	p.mu.Unlock()
}

// standIn returns the newest drawing of the same place while r draws, so
// an edit never swaps the drawing for a loading block. It must still fit.
func (p *pictureCache) standIn(r pictureRequest, places [2]picturePlace, pending pictureResult) pictureResult {
	for _, place := range places {
		if place.offset == 0 {
			continue
		}
		key, ok := p.drawn[place]
		if !ok {
			continue
		}
		e := p.entry(key)
		if e == nil || e.res.picture == nil || e.res.picture.Cols > r.maxCols || r.maxRows > 0 && e.res.picture.Rows > r.maxRows {
			continue
		}
		e.lastUse = p.use
		return pictureResult{picture: e.res.picture, reverse: e.res.reverse, baseline: e.res.baseline, stale: true, late: pending.late, waitKey: pending.waitKey}
	}
	return pending
}

// superseded reports a queued job whose place now wants another key.
// Called with mu held.
func (p *pictureCache) superseded(job pictureJob) bool {
	for _, place := range job.places {
		if want, ok := p.wanted[place]; place.offset != 0 && ok && want != job.key {
			return true
		}
	}
	return false
}

// written reports a drawing that stays its source without native graphics.
// It is mostly text, and half-block cells cannot show its letters. Crude
// still compiles it, to show an error. A photo shows in cells.
func (r pictureRequest) written(native bool) bool {
	return !native && (r.kind == kindMermaid || r.kind == kindTypst)
}

// text writes math as Unicode text.
func (p *pictureCache) text(r pictureRequest) pictureResult {
	key := r.key()
	if rows, ok := p.mathText[key]; ok {
		return pictureResult{text: rows}
	}
	if len(p.mathText) > maxPictureEntries {
		clear(p.mathText)
	}
	got := mathAsText(r)
	p.mathText[key] = got.text
	return got
}

// Keep a stack intact or use a linear expression. Wrapping a fraction
// bar separately from its operands changes the meaning of the formula.
func mathAsText(r pictureRequest) pictureResult {
	if r.display && r.maxRows > 0 {
		if rows, ok := mathtext.ToUnicode(r.source, true); ok && mathWidth(rows) <= r.maxCols {
			return pictureResult{text: rows}
		}
	}
	if rows, ok := mathtext.ToUnicode(r.source, false); ok {
		return pictureResult{text: rows}
	}
	return pictureResult{}
}

func mathWidth(rows []string) int {
	width := 0
	for _, line := range rows {
		width = max(width, rendering.VisibleWidth(line))
	}
	return width
}

// Retire only finished entries. As in the reader, keep one oversize result
// until it can be consumed; evicting it immediately would loop forever.
func (p *pictureCache) trim() {
	for len(p.entries) > maxPictureEntries || p.bytes > ui.DocumentPictureBudget {
		var oldest *pictureEntry
		var victim string
		for k, e := range p.entries {
			if !e.res.pending && (oldest == nil || e.lastUse < oldest.lastUse) {
				oldest, victim = e, k
			}
		}
		if oldest == nil || oldest.bytes == p.bytes {
			return
		}
		if p.visible[victim] == nil {
			oldest.picture, oldest.reverse = nil, nil
		}
		p.bytes -= oldest.bytes
		delete(p.entries, victim)
	}
}

func (p *pictureCache) start(q *pictureQueue, limit int, job pictureJob) {
	if p.cancel == nil {
		p.ctx, p.cancel = context.WithCancel(context.Background())
	}
	// A worker can outlive a theme change. Take the source and lifetime
	// from each job so a full set of retiring workers cannot strand it.
	job.ctx, job.source = p.ctx, p.source
	deliver := p.deliver
	p.mu.Lock()
	q.jobs = append(q.jobs, job)
	if q.workers >= limit {
		p.mu.Unlock()
		return
	}
	q.workers++
	p.mu.Unlock()
	go func() {
		for {
			p.mu.Lock()
			if len(q.jobs) == 0 {
				q.workers--
				p.mu.Unlock()
				return
			}
			// The newest request first: it is most likely on the screen.
			job := q.jobs[len(q.jobs)-1]
			q.jobs[len(q.jobs)-1] = pictureJob{}
			q.jobs = q.jobs[:len(q.jobs)-1]
			// Typing replaces a part's source at every keystroke. Draw only
			// the newest; the view keeps the last drawing meanwhile.
			skip := p.superseded(job)
			p.mu.Unlock()
			if skip {
				if deliver != nil {
					deliver(PictureMsg{owner: p, ctx: job.ctx, gen: job.gen, key: job.key, skipped: true})
				}
				continue
			}
			res := draw(job.ctx, job.source, *job.req)
			if job.ctx.Err() != nil {
				continue
			}
			if deliver == nil {
				continue
			}
			msg := PictureMsg{owner: p, ctx: job.ctx, gen: job.gen, key: job.key, req: job.req, res: res}
			if res.err != "" && job.req.editing {
				ctx := job.ctx
				time.AfterFunc(errorSettle, func() {
					if ctx.Err() == nil {
						deliver(msg)
					}
				})
				continue
			}
			deliver(msg)
		}
	}()
}

// drawPatience is how long a loading block holds the place of a drawing. A
// slower one shows its text, and its picture replaces the text when it comes.
const drawPatience = 3 * time.Second

// drawLimit ends a drawing that never answers, such as an image on a lost
// network drive. Its text shows then.
const drawLimit = time.Minute

// draw makes one picture on a worker.
func draw(ctx context.Context, source Pictures, r pictureRequest) (res pictureResult) {
	defer func() {
		if recover() != nil {
			logger.RecoveredPanic("document picture", "redacted")
			res = pictureResult{err: "The picture could not be drawn."}
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, drawLimit)
	defer cancel()
	var (
		pic *ui.Picture
		err error
	)
	switch r.kind {
	case kindHeading:
		if provider, ok := source.(interface{ HeadingCache() *HeadingCache }); ok {
			if cache := provider.HeadingCache(); cache != nil {
				return cache.heading(ctx, source.Graphics(), r)
			}
		}
		return drawHeading(ctx, source.Graphics(), r)
	case kindImage:
		pic, err = source.Image(ctx, r.source, r.maxCols, r.maxRows)
		if err != nil {
			// An image that cannot be shown keeps its description.
			return pictureResult{}
		}
	case kindMath:
		var base int
		pic, base, err = source.Math(ctx, r.source, r.display, r.maxCols, r.maxRows)
		res.baseline = base
	case kindMermaid:
		pic, err = source.Mermaid(ctx, r.source, r.maxCols, r.maxRows)
	case kindTypst:
		var base int
		pic, base, err = source.Typst(ctx, r.source, r.preamble, r.display, r.maxCols, r.maxRows)
		res.baseline = base
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return pictureResult{err: "The drawing took too long."}
	case err != nil:
		return pictureResult{err: firstLine(err.Error())}
	case pic == nil || r.written(nativeGraphics(source)):
		return pictureResult{}
	}
	res.picture = pic
	return res
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if s == "" {
		return "The picture could not be drawn."
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// apply stores a finished picture. It reports whether the view should lay
// out again.
func (p *pictureCache) apply(msg PictureMsg) bool {
	if msg.owner != p || msg.gen != p.gen {
		return false
	}
	e := p.entries[msg.key]
	if e == nil || !e.res.pending {
		return false
	}
	if msg.late {
		if e.res.late {
			return false
		}
		e.res.late = true
		p.version++
		return true
	}
	e.queue.pending--
	if e.patience != nil {
		e.patience.Stop()
	}
	if msg.skipped {
		// Lay out again: a part that still wants this key starts it anew
		// from its current place. A replaced key is not asked for again.
		delete(p.entries, msg.key)
		delete(p.visible, msg.key)
		p.version++
		return true
	}
	e.res = msg.res
	e.bytes = pictureBytes(msg.res)
	p.bytes += e.bytes
	p.use++
	e.lastUse = p.use
	e.picture, e.reverse = msg.res.picture, msg.res.reverse
	if e.picture != nil {
		key, req := msg.key, msg.req
		// Raster reloads do not own an editing position. The layout already
		// chose this drawing, including any stand-in from an earlier edit.
		req.head, req.tail, req.editing = 0, 0, false
		// A formula can be a short slice of a large, edited document.
		// Its reload must not keep the whole old revision alive.
		if req.kind == kindTypst {
			req.source = strings.Clone(req.source)
		}
		e.res.picture = ui.MeasuredPicture(e.picture.Cols, e.picture.Rows, func() *ui.Picture {
			return p.show(key, req, false)
		})
		if e.reverse != nil {
			e.res.reverse = ui.MeasuredPicture(e.reverse.Cols, e.reverse.Rows, func() *ui.Picture {
				return p.show(key, req, true)
			})
		}
	}
	p.trim()
	p.version++
	return true
}

// A visible drawing stays stable even when the rest of its paragraph
// displaces it from the reuse cache. A miss needs paint, not reflow.
func (p *pictureCache) show(key string, req *pictureRequest, reverse bool) *ui.Picture {
	e := p.visible[key]
	if e == nil {
		e = p.entries[key]
		if e == nil {
			p.lookup(*req)
			e = p.entries[key]
			if e == nil {
				return nil
			}
		}
		p.visible[key] = e
	}
	e.seen = true
	if reverse {
		return e.reverse
	}
	return e.picture
}

func (p *pictureCache) finishFrame() {
	for key, e := range p.visible {
		if !e.seen {
			delete(p.visible, key)
			if p.entries[key] == nil {
				e.picture, e.reverse = nil, nil
			}
		}
		e.seen = false
	}
}

// placements appends a placement for each native picture in pics.
func placements(out []tea.ImagePlacement, graphics ui.ImageGraphics, pics []*ui.Picture) []tea.ImagePlacement {
	for _, pic := range pics {
		if graphics.Native(pic) {
			placement := graphics.Placement(pic)
			placement.KeepUpload = true
			out = append(out, placement)
		}
	}
	return out
}
