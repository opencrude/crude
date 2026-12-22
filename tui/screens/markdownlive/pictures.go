package markdownlive

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"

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
	var b strings.Builder
	b.Grow(64)
	b.WriteByte(byte('0' + r.kind))
	if r.kind == kindHeading {
		b.WriteByte(byte(r.scale))
		for _, color := range []cell.Color{r.ink, r.paper, r.cursor} {
			b.WriteByte(color.R)
			b.WriteByte(color.G)
			b.WriteByte(color.B)
		}
	}
	if r.display {
		b.WriteByte('d')
	}
	if r.preamble != "" {
		b.WriteByte(':')
		b.WriteString(imagepreview.TextKey(r.preamble))
	}
	var digits [24]byte
	b.Write(strconv.AppendInt(digits[:0], int64(r.maxCols), 10))
	b.WriteByte('x')
	b.Write(strconv.AppendInt(digits[:0], int64(r.maxRows), 10))
	b.WriteByte('|')
	b.WriteString(imagepreview.TextKey(r.source))
	return b.String()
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
	waitKey string // the actual cache key, including any narrower refit
	// stale marks the last drawing of the same place, shown while the
	// changed source draws. It is never a loading animation.
	stale bool
}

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
	gen   uint64
	key   string
	res   pictureResult
	// skipped is a job that a newer request at its place replaced before
	// it started.
	skipped bool
}

// maxPictureEntries bounds the pictures a view keeps.
const maxPictureEntries = 512

// pictureCache keeps the pictures of one view and draws missing ones on a
// few workers. It is used on the UI goroutine only; workers hand results
// back through deliver.
type pictureCache struct {
	source  Pictures
	deliver func(tea.Msg)
	gen     uint64
	entries map[string]*pictureEntry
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
}

type pictureEntry struct {
	res     pictureResult
	lastUse uint64
}

type pictureJob struct {
	ctx    context.Context
	source Pictures
	gen    uint64
	key    string
	req    pictureRequest
	places [2]picturePlace
}

// maxPictureWorkers bounds general work, separate from inline and diagram jobs.
const maxPictureWorkers = 3

func newPictureCache(deliver func(tea.Msg)) *pictureCache {
	return &pictureCache{deliver: deliver, entries: map[string]*pictureEntry{}, mathText: map[string][]string{},
		drawn: map[picturePlace]string{}, wanted: map[picturePlace]string{}}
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
	clear(p.drawn)
	clear(p.mathText)
	if p.cancel != nil {
		p.cancel()
		p.cancel = nil
	}
	p.mu.Lock()
	p.quick.jobs, p.inline.jobs, p.diagrams.jobs = nil, nil, nil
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
	// Without native graphics, math reads better as Unicode text than as
	// a cell preview. Images and diagrams still draw as cell previews.
	if r.kind == kindMath && !p.graphics() {
		return p.text(r)
	}
	if p.source == nil {
		return pictureResult{}
	}
	key := r.key()
	p.use++
	places := r.places()
	if e := p.entries[key]; e != nil {
		e.lastUse = p.use
		if !e.res.pending {
			// A drawing can appear at several positions. Only a lookup at
			// the current position may change its stand-in, not a late
			// result from an earlier edit at the same byte offset.
			if e.res.picture != nil && places[0].offset != 0 {
				if len(p.drawn) > 4*maxPictureEntries {
					clear(p.drawn)
				}
				p.drawn[places[0]], p.drawn[places[1]] = key, key
			}
			return e.res
		}
		p.want(places, key)
		return p.standIn(r, places, e.res)
	}
	res := pictureResult{pending: true, waitKey: key}
	p.entries[key] = &pictureEntry{res: res, lastUse: p.use}
	p.trim()
	p.want(places, key)
	p.start(pictureJob{gen: p.gen, key: key, req: r, places: places})
	return p.standIn(r, places, res)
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
		e := p.entries[key]
		if e == nil || e.res.picture == nil || e.res.picture.Cols > r.maxCols || r.maxRows > 0 && e.res.picture.Rows > r.maxRows {
			continue
		}
		e.lastUse = p.use
		return pictureResult{picture: e.res.picture, reverse: e.res.reverse, baseline: e.res.baseline, stale: true, waitKey: pending.waitKey}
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

// trim drops the least recently used entries past the limit.
func (p *pictureCache) trim() {
	if len(p.entries) <= maxPictureEntries {
		return
	}
	cut := p.use - uint64(maxPictureEntries/2)
	for k, e := range p.entries {
		if e.lastUse < cut {
			delete(p.entries, k)
		}
	}
	p.mu.Lock()
	for _, q := range []*pictureQueue{&p.quick, &p.inline, &p.diagrams} {
		q.jobs = slices.DeleteFunc(q.jobs, func(j pictureJob) bool { return p.entries[j.key] == nil })
	}
	p.mu.Unlock()
}

func (p *pictureCache) start(job pictureJob) {
	if p.cancel == nil {
		p.ctx, p.cancel = context.WithCancel(context.Background())
	}
	// A worker can outlive a theme change. Take the source and lifetime
	// from each job so a full set of retiring workers cannot strand it.
	job.ctx, job.source = p.ctx, p.source
	deliver := p.deliver
	q, limit := &p.quick, maxPictureWorkers
	if job.req.inlineFormula() {
		q, limit = &p.inline, 2
	} else if job.req.kind == kindMermaid {
		q, limit = &p.diagrams, 1
	}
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
					deliver(PictureMsg{owner: p, gen: job.gen, key: job.key, skipped: true})
				}
				continue
			}
			res := draw(job.ctx, job.source, job.req)
			if job.ctx.Err() != nil {
				continue
			}
			if deliver == nil {
				continue
			}
			msg := PictureMsg{owner: p, gen: job.gen, key: job.key, res: res}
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

// draw makes one picture on a worker.
func draw(ctx context.Context, source Pictures, r pictureRequest) (res pictureResult) {
	defer func() {
		if recover() != nil {
			res = pictureResult{err: "The picture could not be drawn."}
		}
	}()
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
	case err != nil:
		return pictureResult{err: firstLine(err.Error())}
	case pic == nil:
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
	if msg.skipped {
		// Lay out again: a part that still wants this key starts it anew
		// from its current place. A replaced key is not asked for again.
		delete(p.entries, msg.key)
		p.version++
		return true
	}
	e.res = msg.res
	p.version++
	return true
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
