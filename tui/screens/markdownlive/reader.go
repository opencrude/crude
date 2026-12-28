package markdownlive

import (
	"slices"
	"strings"
	"sync"
	"time"

	"crude/text/mdsyntax"
	"crude/tui/bidi"
	"crude/tui/cell"
	"crude/tui/imagepreview"
	"crude/tui/rendering"
	"crude/tui/ui"
)

// ReadPictures belongs to one shell picture generation. Renderers on the UI
// and history workers may share it. No mutable editor or per-message worker
// is needed to show the same blocks in a transcript.
type ReadPictures struct {
	source   Pictures
	headings string
	cache    *imagepreview.Cache[pictureResult]
	ready    func()
	mu       sync.Mutex
	visible  map[string]*visiblePicture
	repaint  bool
	asked    map[string]time.Time // when each unfinished drawing was first wanted
}

// NewReadPictures uses the shared bounded image worker and completion path.
func NewReadPictures(source Pictures, choice string, sized bool, ready func()) *ReadPictures {
	return &ReadPictures{source: source, headings: headingMode(choice, sized), ready: ready,
		cache: imagepreview.NewCache(ui.DocumentPictureBudget, pictureBytes)}
}

// Close cancels outstanding requests for an old shell generation.
func (p *ReadPictures) Close() {
	if p != nil {
		p.cache.Close()
		p.mu.Lock()
		p.visible, p.asked = nil, nil
		p.mu.Unlock()
	}
}

// ReadRun retains the source of a styled fragment, independent of wrapping.
type ReadRun struct {
	code   bool
	Text   string
	FG, BG cell.Color
	Attr   cell.Attrs
	Link   *cell.Link
	Image  string // original image source, including data URIs with no hyperlink
	Copy   rendering.CopyRange
}

// ReadRow is one immutable display row of a read-only Markdown block.
type ReadRow struct {
	Geometry *rendering.MarkdownGeometry
	Table    bool
	Runs     []ReadRun
	Line     *bidi.Line
	Media    *ReadMedia
}

// Reader projects a read-only document. Images, when set, owns every
// image lookup, including misses. A notebook can then allow only embedded
// data and its own attachments without granting access to chat files.
type Reader struct {
	Labels   ui.FileLabels
	Pictures *ReadPictures
	// Layout carries measurements across retries if the caller reparses
	// the document. Otherwise the parsed document owns them.
	Layout *ReadLayout
	Images func(destination string, cols int) (*ui.Picture, bool)
}

// ReadDocument is parsed Markdown that does not depend on width. Layout
// only reads the nodes, so one document can serve every width.
type ReadDocument struct {
	src    string
	blocks []*mdsyntax.Node
	layout ReadLayout
}

// Layout returns this document's measurement pass. The projection can retain
// it across parse-cache eviction while waiting for the last pictures.
func (d *ReadDocument) Layout() *ReadLayout { return &d.layout }

// ParseRead parses src once for later reads at any width.
func ParseRead(src string) *ReadDocument {
	if src == "" {
		return &ReadDocument{}
	}
	// All blocks are needed here. Parse them together to share the node arena.
	return &ReadDocument{src: src, blocks: mdsyntax.Parse(src, mdsyntax.Extended).Children}
}

// ReadRows projects Markdown with the editor's block, inline, table and wrap
// owners. Used records dependence on the terminal's picture/heading settings.
func (reader Reader) ReadRows(src string, width int) (out []ReadRow, used, pending bool) {
	if width < 1 || src == "" {
		return nil, false, false
	}
	return reader.Read(ParseRead(src), width)
}

// Read projects a parsed document at one width.
func (reader Reader) Read(doc *ReadDocument, width int) (out []ReadRow, used, pending bool) {
	if doc == nil || width < 1 || doc.src == "" {
		return nil, false, false
	}
	src := doc.src
	labels, pictures := reader.Labels, reader.Pictures
	pal := readPalette(labels.Tokens)
	c := layoutCtx{src: src, width: width, height: 32, pal: pal, reader: &labels, revealLo: -2, revealHi: -2, caretLo: -2, caretHi: -2}
	// A transcript reads many replies on each resize. Share the working
	// storage between them so that each paragraph does not grow it again.
	buf, _ := readBuffers.Get().(*readBuffer)
	if buf == nil {
		buf = &readBuffer{}
	}
	c.scratch, c.cells, c.runText = buf.items, buf.cells, buf.runText
	var rows []row
	defer func() {
		clear(rows)
		buf.items, buf.cells, buf.runText = nil, c.cells[:0], c.runText[:0]
		if c.scratch != nil && cap(c.scratch) <= 8192 {
			buf.items = c.scratch[:0]
		}
		if cap(buf.cells) > 1<<16 {
			buf.cells = nil
		}
		readBuffers.Put(buf)
	}()
	if pictures != nil {
		c.headings = pictures.headings
		c.graphics = nativeGraphics(pictures.source)
	}
	var measurements *readMeasurements
	c.pics = func(req pictureRequest) pictureResult {
		used = true
		if req.kind == kindImage && reader.Images != nil {
			pic, wait := reader.Images(req.source, req.maxCols)
			return pictureResult{picture: pic, pending: wait}
		}
		if measurements == nil && pictures != nil {
			layout := reader.Layout
			if layout == nil {
				layout = &doc.layout
			}
			measurements = layout.forRead(pictures, src, width)
		}
		return pictures.measure(req, measurements)
	}
	blocks := doc.blocks
	for i, n := range blocks {
		if n.Kind == mdsyntax.LinkDefinition {
			continue
		}
		if n.Kind == mdsyntax.Heading {
			used = true
		}
		if len(c.readRows) > 0 && n.Start > lineAfter(src, blocks[i-1].End) {
			c.readRows = append(c.readRows, ReadRow{})
		}
		c.block(n, nil, nil, style{fg: pal.fg}, &rows)
		if len(rows) != 0 {
			c.finishRead(nil, &rows, 0) // trailing container rows
		}
	}
	return c.readRows, used, c.pending
}

// A list or quote can contain thousands of paragraphs. As soon as one
// leaf is complete, publish its runs and reuse its cells. Gaps and other
// container rows before it have no copy source of their own.
func (c *layoutCtx) finishRead(n *mdsyntax.Node, rows *[]row, start int) {
	first := len(c.readRows) + start
	for i := range *rows {
		c.readRows = append(c.readRows, c.readRow(&(*rows)[i]))
	}
	if n != nil {
		mapReadSource(c.src, n, c.readBlock, c.readRows[first:])
		c.readBlock++
	}
	clear(*rows)
	*rows = (*rows)[:0]
	clear(c.cells)
	c.cells = c.cells[:0]
}

// FormulaRows renders one MIME formula, not a document. In particular,
// never parse the contents of a kernel's text/latex as Markdown. An empty
// result lets the MIME owner choose its text fallback.
func (p *ReadPictures) FormulaRows(source string, width int, typst bool, layout *ReadLayout) ([]ReadRow, bool) {
	if p == nil || !nativeGraphics(p.source) || width <= 0 {
		return nil, false
	}
	kind := kindMath
	if typst {
		kind = kindTypst
	}
	room := min(width, 255)
	got := p.measure(pictureRequest{kind: kind, source: source, display: true, maxCols: room, maxRows: 16},
		layout.forRead(p, source, width))
	if got.waiting() {
		got.picture = waitingPicture(kind, source, room, 16)
	}
	if got.picture == nil {
		return nil, got.pending
	}
	c := layoutCtx{width: width}
	var rows []row
	c.pictureRows(got.picture, nil, nil, got.pending, -1, &rows)
	out := make([]ReadRow, len(rows))
	for i := range rows {
		out[i] = c.readRow(&rows[i])
	}
	return out, got.pending
}

// readPalettes keeps the palettes of the last few token sets. A transcript
// reads every visible reply again on each resize, and the code style in a
// palette is expensive to build. Rebuild bumps Version on every change.
var readPalettes struct {
	sync.Mutex
	next    int
	entries [4]struct {
		tokens  *ui.TokenSet
		version uint64
		pal     palette
	}
}

// readPalette gives each read its own copy, because tokenColor fills the
// copy's ink map while history workers share the cached palette.
func readPalette(tokens *ui.TokenSet) *palette {
	if tokens == nil {
		return newPalette(nil, nil)
	}
	readPalettes.Lock()
	defer readPalettes.Unlock()
	for i := range readPalettes.entries {
		if e := &readPalettes.entries[i]; e.tokens == tokens && e.version == tokens.Version {
			p := e.pal
			return &p
		}
	}
	e := &readPalettes.entries[readPalettes.next]
	readPalettes.next = (readPalettes.next + 1) % len(readPalettes.entries)
	e.tokens, e.version, e.pal = tokens, tokens.Version, *newPalette(tokens.Theme(), tokens)
	e.pal.ink = nil
	p := e.pal
	return &p
}

// readBuffer is cleared working storage for ReadRows: inline items, row
// cells and run bytes. Nothing in a ReadRow refers to it.
type readBuffer struct {
	items   []item
	cells   []vcell
	runText []byte
}

var readBuffers sync.Pool

func (c *layoutCtx) readRow(r *row) ReadRow {
	var out ReadRow
	var parts []bidi.PlacedLine
	for _, seg := range r.segs {
		parts = append(parts, bidi.PlacedLine{Column: seg.col, Line: seg.line})
	}
	if len(parts) == 1 && parts[0].Column == 0 {
		out.Line = parts[0].Line
	} else if len(parts) > 0 {
		out.Line = bidi.JoinLines(c.width, parts)
	}
	if r.heading != nil {
		out.Media = &ReadMedia{heading: r.heading}
		out.Line = headingArrangement(r)
	}
	col := 0
	// One buffer per row: each run copies its bytes out once, so the
	// buffer does not grow again for each run.
	text := c.runText[:0]
	defer func() { c.runText = text[:0] }()
	var local [8]ReadRun
	runs := local[:0]
	var run ReadRun
	flush := func() {
		if len(text) != 0 {
			run.Text = string(text)
			runs = append(runs, run)
			text = text[:0]
		}
	}
	for _, g := range r.cells {
		w := int(g.width)
		if w == 0 {
			continue
		}
		if g.prefix != 0 {
			if out.Geometry == nil {
				out.Geometry = &rendering.MarkdownGeometry{}
			}
			out.Geometry.Prefixes = append(out.Geometry.Prefixes, rendering.MarkdownBoxPrefix{Start: col, End: col + abs(int(g.prefix)), RTL: g.prefix < 0})
		}
		value := g.text
		if g.pic != nil || g.loading {
			if out.Media == nil {
				out.Media = &ReadMedia{}
			}
			out.Media.parts = append(out.Media.parts, readPart{g.pic, int(g.picRow), r.visualCol(col), w, g.loading})
			value = strings.Repeat(" ", w)
		}
		if h := r.heading; h != nil {
			if h.size != 0 {
				left := r.visualCol(col)
				out.Media.columns = append(out.Media.columns, left)
				if h.lower {
					for i := 1; i < 2*w; i++ {
						out.Media.columns = append(out.Media.columns, left+i)
					}
				}
			}
			size := r.visualCol(col) + w
			if h.size != 0 || h.pic != nil {
				size = (r.unscaledCol(col) + w) * h.scale / 100
			}
			extra := max(0, size-r.visualCol(col)-w)
			if h.lower {
				value = strings.Repeat(" ", w)
			}
			value += strings.Repeat(" ", extra)
		}
		col += w
		bg := g.bg
		if bg.IsDefault() && r.filled {
			bg = r.fill
		}
		a, b := int(g.src), int(g.end)
		if g.offBaseline || g.loading || r.heading != nil && r.heading.lower || a < 0 || a == b && g.text != " " {
			a, b = -1, -1
		}
		linear := a >= 0 && b-a == len(value)
		if len(text) > 0 && !g.image && run.Image == "" && run.FG == g.fg && run.BG == bg && run.Attr == g.attr && run.Link.Target() == g.link && (a < 0 && run.Copy.Start < 0 || linear && run.Copy.End == a && run.Copy.End-run.Copy.Start == len(text)) {
			text = append(text, value...)
			run.Copy.End = b
			continue
		}
		flush()
		run = ReadRun{code: g.inlineCode, FG: g.fg, BG: bg, Attr: g.attr, Copy: rendering.CopyRange{Start: a, End: b}}
		if g.image {
			run.Image = g.link
		}
		if g.link != "" && !imagepreview.IsDataURI(g.link) {
			run.Link = cell.NewLink(g.link, "")
		}
		text = append(text, value...)
	}
	flush()
	if col < c.width && r.heading == nil {
		runs = append(runs, ReadRun{Text: strings.Repeat(" ", c.width-col), BG: r.fill, Copy: rendering.CopyRange{Start: -1}})
	}
	out.Runs = slices.Clone(runs)
	return out
}

// Consume source spans in document order. In a table wrapped cells can
// interleave and the first logical column can be the rightmost one.
func mapReadSource(src string, n *mdsyntax.Node, block int, rows []ReadRow) {
	var local [8]*ReadRun
	runs := local[:0]
	for i := range rows {
		rows[i].Table = n.Kind == mdsyntax.Table
		if media := rows[i].Media; media != nil {
			media.Block = block
		}
		for j := range rows[i].Runs {
			r := &rows[i].Runs[j]
			if r.Copy.Start >= 0 {
				runs = append(runs, r)
			} else {
				r.Copy = rendering.CopyRange{}
			}
		}
	}
	slices.SortStableFunc(runs, func(a, b *ReadRun) int { return a.Copy.Start - b.Copy.Start })
	source := &rendering.CopyText{Block: block, Code: n.Kind == mdsyntax.CodeBlock, Table: n.Kind == mdsyntax.Table, Separator: "\n\n"}
	var semantic strings.Builder
	// The copy text is the block's source without most of its markup.
	semantic.Grow(n.End - n.Start + 8)
	if n.Parent != nil && (n.Parent.Kind == mdsyntax.ListItem || n.Parent.Kind == mdsyntax.BlockQuote) {
		source.Separator = "\n"
	}
	prev := -1
	if n.Kind == mdsyntax.Paragraph && strings.Contains(src[n.Start:n.End], "\n: ") {
		source.Separator = "\n"
	}
	if len(runs) > 0 && n.Kind == mdsyntax.Paragraph && runs[0].Copy.Start > n.Start {
		for _, ch := range src[n.Start:runs[0].Copy.Start] {
			if strings.ContainsRune("\u200e\u200f\u061c", ch) {
				semantic.WriteRune(ch)
			}
		}
	}
	var prior rendering.CopyRange
	for _, run := range runs {
		a, b := run.Copy.Start, run.Copy.End
		if a < prev {
			run.Copy = prior
			continue
		}
		if prev >= 0 && a > prev {
			gap := src[prev:a]
			if source.Table && strings.Contains(gap, "\n") {
				semantic.WriteByte('\n')
			} else if source.Table && strings.Contains(gap, "|") {
				semantic.WriteByte('\t')
			} else {
				for i := range len(gap) {
					if gap[i] == '\n' {
						if i > 0 && gap[i-1] == '\r' {
							semantic.WriteByte('\r')
						}
						semantic.WriteByte('\n')
					}
				}
			}
		}
		start := semantic.Len()
		if n.Kind == mdsyntax.Paragraph && a > 0 && src[a-1] == '\n' && strings.HasPrefix(src[a:b], ": ") {
			a += 2
			run.Text = strings.TrimPrefix(run.Text, ": ")
		}
		semantic.WriteString(src[a:b])
		if run.code {
			source.MarkInlineCode(start, semantic.Len())
		}
		prev = b
		prior = rendering.CopyRange{Text: source, Start: start, End: semantic.Len()}
		run.Copy = prior
	}
	source.Value = semantic.String()
}

// A container's first phrase decides the marker side even when other items
// have a different direction. Inline code and URLs are not prose votes.
func proseWords(n *mdsyntax.Node) string {
	var b strings.Builder
	var visit func(*mdsyntax.Node)
	visit = func(n *mdsyntax.Node) {
		switch n.Kind {
		case mdsyntax.Text:
			b.WriteString(n.Literal)
		case mdsyntax.CodeSpan, mdsyntax.SoftBreak, mdsyntax.HardBreak:
			b.WriteByte(' ')
		default:
			for _, ch := range n.Children {
				visit(ch)
			}
		}
	}
	visit(n)
	return b.String()
}
func containerDirection(n *mdsyntax.Node, parent bidi.Direction) bidi.Direction {
	first := bidi.Auto
	for _, ch := range n.Children {
		if ch.Kind == mdsyntax.ListItem && len(ch.Children) > 0 {
			ch = ch.Children[0]
		}
		if ch.Kind != mdsyntax.Paragraph && ch.Kind != mdsyntax.Heading {
			continue
		}
		dir, words := bidi.ProseDirection(proseWords(ch), first)
		if words > 1 {
			return dir
		}
		if words > 0 && first == bidi.Auto {
			first = dir
		}
	}
	if first != bidi.Auto {
		return first
	}
	return parent
}
func (c *layoutCtx) markPrefix(cells []vcell) {
	if len(cells) == 0 {
		return
	}
	w := int8(cellsWidth(cells))
	if c.enclosing == bidi.RightToLeft {
		w = -w
	}
	cells[0].prefix = w
}
