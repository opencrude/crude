package markdownlive

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"sync"

	tea "charm.land/bubbletea/v2"

	"crude/tui/mathtext"
	"crude/tui/ui"
)

// pictureKind is what a picture shows.
type pictureKind uint8

const (
	kindImage pictureKind = iota
	kindMath
	kindMermaid
	kindTypst
)

// pictureRequest asks for one picture, fitted to at most maxCols × maxRows
// cells. source is an image's destination, TeX, Mermaid or Typst source,
// and preamble the Typst rules that come before a Typst part.
type pictureRequest struct {
	kind             pictureKind
	source           string
	preamble         string
	display          bool
	maxCols, maxRows int
}

func (r pictureRequest) key() string {
	var b strings.Builder
	b.Grow(len(r.preamble) + len(r.source) + 32)
	b.WriteByte(byte('0' + r.kind))
	if r.display {
		b.WriteByte('d')
	}
	if r.preamble != "" {
		b.WriteString(strconv.Itoa(len(r.preamble)))
		b.WriteByte(':')
		b.WriteString(r.preamble)
	}
	b.WriteString(strconv.Itoa(r.maxCols))
	b.WriteByte('x')
	b.WriteString(strconv.Itoa(r.maxRows))
	b.WriteByte('|')
	b.WriteString(r.source)
	return b.String()
}

// pictureResult is what the view knows of a picture now. Exactly one of
// picture, text, err and pending is set, or none when there is nothing to
// show, such as an image a terminal without graphics cannot draw.
type pictureResult struct {
	picture *ui.Picture
	// baseline is the row of an inline formula that lines up with the
	// text beside it.
	baseline int
	// text is math written as Unicode text where the terminal shows no
	// pictures.
	text    []string
	err     string
	pending bool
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
	// queue holds jobs that wait for a worker; workers counts the running
	// workers.
	mu      sync.Mutex
	queue   []pictureJob
	workers int
	// version counts the pictures that arrived, so layouts that waited
	// for one lay out again.
	version uint64
	// mathText caches the Unicode text of formulas.
	mathText map[string][]string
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
}

// maxPictureWorkers bounds the pictures drawn at once.
const maxPictureWorkers = 3

func newPictureCache(deliver func(tea.Msg)) *pictureCache {
	return &pictureCache{deliver: deliver, entries: map[string]*pictureEntry{}, mathText: map[string][]string{}}
}

// setSource starts over with a new picture source.
func (p *pictureCache) setSource(source Pictures) bool {
	if p.source == source {
		return false
	}
	p.close()
	p.source = source
	p.version++
	clear(p.entries)
	return true
}

// close stops all work.
func (p *pictureCache) close() {
	p.gen++
	if p.cancel != nil {
		p.cancel()
		p.cancel = nil
	}
	p.mu.Lock()
	p.queue = nil
	p.mu.Unlock()
}

func (p *pictureCache) graphics() bool {
	if p.source == nil {
		return false
	}
	g := p.source.Graphics()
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
	if e := p.entries[key]; e != nil {
		e.lastUse = p.use
		return e.res
	}
	res := pictureResult{pending: true}
	p.entries[key] = &pictureEntry{res: res, lastUse: p.use}
	p.trim()
	p.start(pictureJob{gen: p.gen, key: key, req: r})
	return res
}

// text writes math as Unicode text.
func (p *pictureCache) text(r pictureRequest) pictureResult {
	key := r.key()
	if rows, ok := p.mathText[key]; ok {
		if rows == nil {
			return pictureResult{err: "unreadable"}
		}
		return pictureResult{text: rows}
	}
	if len(p.mathText) > maxPictureEntries {
		clear(p.mathText)
	}
	rows, ok := mathtext.ToUnicode(r.source, r.display)
	if !ok || len(rows) == 0 {
		p.mathText[key] = nil
		return pictureResult{err: "unreadable"}
	}
	p.mathText[key] = rows
	return pictureResult{text: rows}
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
	p.queue = slices.DeleteFunc(p.queue, func(j pictureJob) bool { return p.entries[j.key] == nil })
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
	p.mu.Lock()
	p.queue = append(p.queue, job)
	if p.workers >= maxPictureWorkers {
		p.mu.Unlock()
		return
	}
	p.workers++
	p.mu.Unlock()
	go func() {
		for {
			p.mu.Lock()
			if len(p.queue) == 0 {
				p.workers--
				p.mu.Unlock()
				return
			}
			// The newest request first: it is most likely on the screen.
			job := p.queue[len(p.queue)-1]
			p.queue[len(p.queue)-1] = pictureJob{}
			p.queue = p.queue[:len(p.queue)-1]
			p.mu.Unlock()
			res := draw(job.ctx, job.source, job.req)
			if job.ctx.Err() != nil {
				continue
			}
			if deliver != nil {
				deliver(PictureMsg{owner: p, gen: job.gen, key: job.key, res: res})
			}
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
	if e == nil {
		return false
	}
	e.res = msg.res
	p.version++
	return true
}

// placements appends a placement for each native picture in pics.
func placements(out []tea.ImagePlacement, graphics ui.ImageGraphics, pics []*ui.Picture) []tea.ImagePlacement {
	for _, pic := range pics {
		if graphics.Native(pic) {
			out = append(out, graphics.Placement(pic))
		}
	}
	return out
}
