package markdownview

import (
	"fmt"
	"hash/fnv"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"crude/internal/metrics"
	"crude/tui/chatprojection"
	"crude/tui/rendering"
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

// Request is one source revision to render at one size. Height matters only
// to an SVG drawing, which fits the preview.
type Request struct {
	Text     string
	Revision uint64
	Width    int
	Height   int
	Theme    *theme.Theme
	Links    rendering.MarkdownLinks
	Kind     Kind
	Pictures Pictures
}

func (r Request) same(o Request) bool {
	return r.Revision == o.Revision && r.Width == o.Width && r.Theme == o.Theme && r.Links == o.Links &&
		r.Kind == o.Kind && r.Pictures == o.Pictures && (r.Kind != SVG || r.Height == o.Height)
}

// RenderedMsg delivers a finished Document to the Screen that requested it.
type RenderedMsg struct {
	projector *Projector
	seq       uint64
	doc       *Document
}

// Projector renders Markdown documents off the UI goroutine. Rendering is
// block-wise: an edit renders only the blocks whose source changed, and the
// blocks that do need rendering render in parallel on all but one processor,
// which stays with the UI. At most one rendering runs; while it runs, only
// the newest request waits, so typing never queues stale work.
type Projector struct {
	deliver func(tea.Msg)

	mu      sync.Mutex
	seq     uint64
	running bool
	waiting *Request
	closed  atomic.Bool

	// Owned by the single running render.
	cache         map[string]renderedBlock
	cacheWidth    int
	cachePaths    *rendering.ProjectPaths
	cacheTheme    *theme.Theme
	cachePictures Pictures
	version       uint64
	// last is the last SVG drawing without an error, kept while the source
	// has one.
	last lastDrawing
}

type lastDrawing struct {
	Drawing
	width, height int
	pictures      Pictures
}

type renderedBlock struct {
	lines   []chatprojection.PaintLine
	plain   []string
	version uint64
}

// NewProjector returns a projector that hands finished documents to deliver,
// from a worker goroutine.
func NewProjector(deliver func(tea.Msg)) *Projector {
	return &Projector{deliver: deliver}
}

// Request starts rendering r, or makes it the next rendering.
func (p *Projector) Request(r Request) uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed.Load() {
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
	p.closed.Store(true)
	p.waiting = nil
	p.mu.Unlock()
}

func (p *Projector) run(r Request, seq uint64) {
	for {
		if r.Kind == SVG && p.last.Picture == nil && p.deliver != nil && strings.TrimSpace(r.Text) != "" {
			if fast, ok := r.Pictures.(interface {
				QuickDrawing([]byte, int, int) (Drawing, bool)
			}); ok {
				if quick, ready := fast.QuickDrawing([]byte(r.Text), r.Width, max(1, r.Height-1)); ready && !p.closed.Load() {
					doc := p.drawingDocument(r, r.Width, quick, nil, true)
					p.deliver(RenderedMsg{projector: p, seq: seq, doc: doc})
				}
			}
		}
		doc := p.render(r)
		p.mu.Lock()
		closed, next := p.closed.Load(), p.waiting
		p.waiting = nil
		if next == nil || closed {
			p.running = false
		}
		nextSeq := p.seq
		p.mu.Unlock()
		if !closed && doc != nil && p.deliver != nil {
			p.deliver(RenderedMsg{projector: p, seq: seq, doc: doc})
		}
		if next == nil || closed {
			return
		}
		r, seq = *next, nextSeq
	}
}

var markdownPreviewTime = metrics.NewLatency(metrics.Meta{Name: "render.markdown.preview", Group: metrics.GroupRender,
	Title: "Markdown preview", Help: "Time to build the rendered document on a background worker.", Warn: 150_000, Crit: 750_000})

// render builds one immutable document on a worker.
func (p *Projector) render(r Request) *Document {
	start := time.Now()
	defer markdownPreviewTime.Since(start)
	width := max(1, r.Width)
	if r.Kind == SVG {
		return p.renderDrawing(r, width)
	}
	if p.cache == nil || p.cachePaths != r.Links.Project || width != p.cacheWidth || r.Theme != p.cacheTheme || r.Pictures != p.cachePictures {
		p.cachePaths = r.Links.Project
		p.cache, p.cacheWidth, p.cacheTheme, p.cachePictures = make(map[string]renderedBlock), width, r.Theme, r.Pictures
	}
	parsed := rendering.MakeMdRenderer(width, r.Theme).ParseBlocks(r.Text, r.Links)
	blocks := make([]renderedBlock, len(parsed.Blocks))
	var missing []int
	for i, block := range parsed.Blocks {
		if cached, ok := p.cache[block.Key]; ok {
			blocks[i] = cached
		} else {
			missing = append(missing, i)
		}
	}
	if len(missing) > 0 {
		var next atomic.Int64
		var wg sync.WaitGroup
		workers := min(len(missing), max(1, runtime.GOMAXPROCS(0)-1))
		for range workers {
			wg.Go(func() {
				// Each worker owns its renderer and tokens; neither is
				// shared between goroutines.
				tokens := ui.NewTokenSet(r.Theme)
				labels := ui.FileLabels{Paths: r.Links.Project, Tokens: tokens}
				md := rendering.MakeProjectMarkdown(width, r.Theme, labels.LinkLabel)
				for !p.closed.Load() {
					k := int(next.Add(1)) - 1
					if k >= len(missing) {
						return
					}
					i := missing[k]
					blocks[i] = renderBlock(md, tokens, parsed.Blocks[i].Document, r.Pictures, width)
				}
			})
		}
		wg.Wait()
		if p.closed.Load() {
			return nil
		}
		for _, i := range missing {
			p.version++
			blocks[i].version = p.version
		}
	}
	// Keep only the blocks of this revision; an edit retires the old ones.
	cache := make(map[string]renderedBlock, len(parsed.Blocks))
	for i, block := range parsed.Blocks {
		cache[block.Key] = blocks[i]
	}
	p.cache = cache
	return assemble(parsed, blocks, r.Revision, width)
}

func renderBlock(md *rendering.MarkdownRenderer, tokens *ui.TokenSet, doc rendering.MarkdownDocument, pictures Pictures, width int) renderedBlock {
	var source chatprojection.PictureSource
	if pictures != nil {
		source = pictures
	}
	lines := chatprojection.MarkdownBlockContent(md, tokens, doc, source, width)
	plain := make([]string, len(lines))
	for i, line := range lines {
		plain[i] = line.PlainText()
	}
	return renderedBlock{lines: lines, plain: plain}
}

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
		Drawing: picture, Refining: refining, Blocks: []Block{{Line: 0, Row: 0}}, Lines: strings.Count(r.Text, "\n") + 1, Height: len(lines), Revision: r.Revision, Width: width}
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

func assemble(parsed rendering.MarkdownBlocks, blocks []renderedBlock, revision uint64, width int) *Document {
	doc := &Document{Rows: make([]chatprojection.MessageRow, 0, len(blocks)), Blocks: make([]Block, 0, len(blocks)),
		Lines: parsed.Lines, Revision: revision, Width: width}
	seen := make(map[uint64]int, len(blocks))
	separator := chatprojection.MarkdownBlockSeparator(width)
	for i, block := range blocks {
		if len(block.lines) == 0 {
			continue
		}
		row := chatprojection.MessageRow{ToggleLine: -1, Version: block.version}
		h := fnv.New64a()
		h.Write([]byte(parsed.Blocks[i].Key))
		sum := h.Sum64()
		// Equal blocks keep their identity across renderings, so the list
		// keeps their measurements and a selection inside them.
		row.ID = strconv.FormatUint(sum, 36) + "." + strconv.Itoa(seen[sum])
		seen[sum]++
		separated := len(doc.Rows) > 0
		if separated {
			row.Lines = make([]string, 0, len(block.plain)+1)
			row.Native = make([]chatprojection.PaintLine, 0, len(block.lines)+1)
			row.Lines = append(append(row.Lines, ""), block.plain...)
			row.Native = append(append(row.Native, separator), block.lines...)
		} else {
			row.Lines, row.Native = block.plain, block.lines
		}
		start := doc.Height
		if separated {
			start++
		}
		doc.Blocks = append(doc.Blocks, Block{Line: parsed.Blocks[i].Line, Row: start})
		doc.Rows = append(doc.Rows, row)
		doc.Height += len(row.Lines)
	}
	return doc
}
