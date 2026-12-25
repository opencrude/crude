package markdownlive

import (
	"strconv"
	"strings"

	"github.com/alecthomas/chroma/v2"

	"crude/text/mdsyntax"
	"crude/tui/bidi"
	"crude/tui/cell"
	"crude/tui/ui"
)

// layoutCtx lays out one top-level block. Offsets in the rows it makes are
// relative to base, so a block that moves keeps its layout.
type layoutCtx struct {
	grid       bool // stable, styled cells have no literal delimiters
	readRows   []ReadRow
	readBlock  int
	enclosing  bidi.Direction
	reader     *ui.FileLabels // read-only messages, with automatic file references
	scratch    []item
	runText    []byte  // run bytes that readRow reuses between rows
	cells      []vcell // a reader's row cells, released after each leaf is read
	paragraphs []listParagraph
	graphics   bool
	headings   string
	src        string
	base       int
	width      int
	// height is the view's height; it bounds the size of pictures.
	height int
	pal    *palette
	// revealLo and revealHi bound the source lines that the caret and the
	// selection touch: their markup shows as source.
	revealLo, revealHi int
	// caretLo and caretHi are the selection, or the caret twice.
	caretLo, caretHi int
	// Tracks whether this layout actually consulted the caret. For ordinary
	// text and lists the caret and selection change paint only.
	caretDependent bool
	exactCaret     bool // some objects depend on the precise offset, not just its line
	// pics finds a picture. pending is set when one is still being drawn.
	pics    func(pictureRequest) pictureResult
	pending bool
	waiting []string // unfinished keys in this live block only
	// typst marks a Typst document, whose equations and code draw with
	// the Typst compiler after the rules in preamble.
	typst    bool
	preamble string
	// numbering continues the figure and equation numbers before the block.
	numbering string
	// source marks source code, colored by lexer. line is the number of
	// the block's first line and gutter the width of the line numbers, or
	// 0 for none.
	source       bool
	lexer        chroma.Lexer
	line, gutter int
}

func (c *layoutCtx) rel(abs int) int { return abs - c.base }

// revealed reports whether source [a, b] touches a line the caret is on.
func (c *layoutCtx) revealed(a, b int) bool {
	if c.grid {
		return false
	}
	c.caretDependent = true
	return a <= c.revealHi && c.revealLo <= b
}

// active reports whether the caret or the selection is inside [a, b].
func (c *layoutCtx) active(a, b int) bool {
	if c.grid {
		return false
	}
	c.exactCaret = true
	c.caretDependent = true
	return c.caretLo <= b && a <= c.caretHi
}

func (c *layoutCtx) picture(r pictureRequest) pictureResult {
	if c.pics == nil {
		return pictureResult{}
	}
	// Inline math has a natural size independent of paragraph wrapping.
	// Use one fit across pane widths (vcell.width is a byte). Only a
	// formula that really overflows needs the narrower fit. Display math
	// depends on the full line width for centering and equation tags.
	room := r.maxCols
	if r.inlineFormula() && (c.graphics || r.kind == kindTypst) {
		r.maxCols = 255
	}
	got := c.pics(r)
	if r.maxCols > room && got.picture != nil && got.picture.Cols > room {
		r.maxCols = room
		got = c.pics(r)
	}
	if got.pending || got.stale {
		c.pending = true
		if c.reader == nil {
			c.waiting = append(c.waiting, got.waitKey)
		}
	}
	return got
}

// at places a request at node n, so that an edit in or above n can show
// n's last drawing until the new one is ready.
func (c *layoutCtx) at(r pictureRequest, n *mdsyntax.Node) pictureRequest {
	if n != nil && c.reader == nil {
		r.head, r.tail = n.Start+1, len(c.src)-n.End+1
	}
	return r
}

// block lays out one block with the container prefixes first and cont.
func (c *layoutCtx) block(n *mdsyntax.Node, first, cont []vcell, st style, out *[]row) {
	// Keep the innermost markers and room for the text. Repeated quote
	// bars must never push a nested block outside a narrow pane.
	if c.reader != nil {
		switch n.Kind {
		case mdsyntax.BlockQuote, mdsyntax.List:
			old := c.enclosing
			c.enclosing = containerDirection(n, old)
			defer func() { c.enclosing = old }()
		default:
			defer c.finishRead(n, out, len(*out))
		}
	}
	first, cont = c.fitPrefix(first), c.fitPrefix(cont)
	if n.Kind != mdsyntax.List && n.Kind != mdsyntax.Paragraph {
		c.paragraphs = nil
	}
	switch n.Kind {
	case mdsyntax.Paragraph:
		if c.paragraphs != nil {
			c.paragraphs = append(c.paragraphs, listParagraph{n, first, cont, st})
		}
		c.paragraph(n, first, cont, st, out)
	case mdsyntax.Heading:
		c.heading(n, first, cont, out)
	case mdsyntax.ThematicBreak:
		c.rule(n, first, out)
	case mdsyntax.CodeBlock:
		if c.source {
			c.sourceLines(n, out)
			return
		}
		c.code(n, first, cont, out)
	case mdsyntax.MathBlock:
		c.mathBlock(n, first, cont, out)
	case mdsyntax.CodeExpr:
		c.codeExpr(n, first, cont, out)
	case mdsyntax.HTMLBlock:
		c.rawLines(n.Lines, n.End, first, cont, style{fg: c.pal.muted}, false, out)
	case mdsyntax.FrontMatter:
		c.rawSpan(n.Start, n.End, first, cont, style{fg: c.pal.muted, bg: c.pal.codeBg}, true, out)
	case mdsyntax.LinkDefinition:
		c.rawSpan(n.Start, n.End, first, cont, style{fg: c.pal.muted}, false, out)
	case mdsyntax.BlockQuote:
		c.quote(n, first, cont, st, out)
	case mdsyntax.List:
		c.list(n, first, cont, st, out)
	case mdsyntax.Table:
		c.table(n, first, cont, out)
	default:
		c.rawSpan(n.Start, n.End, first, cont, style{fg: c.pal.muted}, false, out)
	}
}

func (c *layoutCtx) fitPrefix(prefix []vcell) []vcell {
	limit := min(c.width/3, 24)
	if cellsWidth(prefix) <= limit {
		return prefix
	}
	if limit < 2 {
		return nil
	}
	out := decor(nil, "… ", style{fg: c.pal.muted})
	left := limit - cellsWidth(out)
	start := len(prefix)
	for start > 0 && int(prefix[start-1].width) <= left {
		start--
		left -= int(prefix[start].width)
	}
	return append(out, prefix[start:]...)
}

// blocks lays out sibling blocks, with a row for each blank source line
// between them.
func (c *layoutCtx) blocks(list []*mdsyntax.Node, first, cont []vcell, st style, out *[]row) {
	for i, n := range list {
		if i > 0 {
			c.gaps(lineAfter(c.src, list[i-1].End), n.Start, cont, out)
			first = cont
		}
		c.block(n, first, cont, st, out)
	}
}

// lineAfter returns the start of the line after the one that holds offset.
func lineAfter(src string, offset int) int {
	if i := strings.IndexByte(src[min(offset, len(src)):], '\n'); i >= 0 {
		return offset + i + 1
	}
	return len(src) + 1
}

// gaps adds a row for each source line from the line at start that ends
// before to. Such a row's caret stop is at its line's end, after any
// container markup.
func (c *layoutCtx) gaps(start, to int, cont []vcell, out *[]row) {
	for ls := start; ls <= len(c.src) && ls < to; {
		le := len(c.src)
		if i := strings.IndexByte(c.src[ls:], '\n'); i >= 0 {
			le = ls + i
		}
		if le >= to {
			return
		}
		c.emptyRow(cont, le, out)
		ls = le + 1
	}
}

// emptyRow adds a row that shows only a prefix and has its caret stop at
// end.
func (c *layoutCtx) emptyRow(prefix []vcell, end int, out *[]row) {
	// Match the prefix of the paragraph the first keystroke will create.
	prefix = c.fitPrefix(prefix)
	r := row{cells: append([]vcell(nil), prefix...), lineEnd: true, end: int32(c.rel(end))}
	finishRow(&r)
	*out = append(*out, r)
}

// direction is a block's paragraph direction.
func (c *layoutCtx) direction(lines []mdsyntax.Line, start, end int) bidi.Direction {
	text := ""
	if len(lines) > 0 {
		// NeedsLayout looks at each character alone, so most paragraphs
		// are settled line by line without joining them.
		need := false
		for _, ln := range lines {
			if bidi.NeedsLayout(c.src[ln.Start:ln.End]) {
				need = true
				break
			}
		}
		if !need {
			return bidi.LeftToRight
		}
		var b strings.Builder
		for _, ln := range lines {
			b.WriteString(c.src[ln.Start:ln.End])
			b.WriteByte(' ')
		}
		text = b.String()
	} else {
		text = c.src[start:end]
	}
	if !bidi.NeedsLayout(text) {
		return bidi.LeftToRight
	}
	dir, _ := bidi.ProseDirection(text, bidi.Auto)
	if dir == bidi.RightToLeft {
		return dir
	}
	return bidi.LeftToRight
}

// paragraph lays out wrapped text.
func (c *layoutCtx) paragraph(n *mdsyntax.Node, first, cont []vcell, st style, out *[]row) {
	if !c.typst && len(n.Children) == 1 {
		if ch := n.Children[0]; ch.Kind == mdsyntax.InlineMath && ch.Level == 2 {
			c.mathBlock(ch, first, cont, out)
			return
		}
	}
	pics := c.paragraphPictures(n, min(255, c.width-cellsWidth(cont)))
	active := (pics != nil || c.typst) && c.active(n.Start, n.End)
	if pics != nil && !active {
		c.pictureLine(pics, first, cont, out)
		if c.reader != nil {
			for _, ch := range n.Children {
				if ch.Kind == mdsyntax.Image && ch.Link != nil && ch.Content.End > ch.Content.Start {
					in := c.inline(ch.Lines, false)
					in.text(ch.Content.Start, ch.Content.End, style{fg: c.pal.muted, link: ch.Link.Destination})
					*out = append(*out, in.wrap(wrapSpec{width: c.width, first: cont, cont: cont})...)
				}
			}
		}
		return
	}
	in := c.inline(n.Lines, active || !c.typst)
	start := n.Start
	if len(n.Lines) > 0 {
		start = n.Lines[0].Start
	}
	in.nodes(n.Children, st, start)
	if len(n.Children) > 0 && lastEnd(n) < n.End && c.revealed(lastEnd(n), n.End) {
		in.source(n.Children[len(n.Children)-1].End, n.End, style{fg: c.pal.muted})
	}
	*out = append(*out, in.wrap(wrapSpec{width: c.width, first: first, cont: cont, end: int32(c.rel(n.End)), dir: c.direction(n.Lines, n.Start, n.End)})...)
	if pics != nil {
		// While the caret is in the paragraph its source shows above the
		// images.
		for i := range pics {
			pics[i].start = -1
		}
		c.pictureLine(pics, cont, cont, out)
	}
}

// heading lays out a heading in its level's color, with a line under the
// two biggest levels.
func (c *layoutCtx) heading(n *mdsyntax.Node, first, cont []vcell, out *[]row) {
	pal := c.pal
	st := style{fg: pal.headingColor(n.Level), attr: cell.AttrBold}
	shown := c.revealed(n.Start, n.End)
	in := c.inline(n.Lines, shown)
	end := n.Content.End
	if !n.Setext && shown {
		// The # markers are outside the heading's line spans.
		in.text(n.Start, n.Content.Start, style{fg: pal.muted})
	}
	contentStart := n.Content.Start
	if len(n.Lines) > 0 {
		contentStart = n.Lines[0].Start
	}
	in.nodes(n.Children, st, contentStart)
	if shown {
		if n.Setext {
			// The underline is its own source line.
			in.brk(lineEnd(c.src, n.Content.End))
			ls := lineAfter(c.src, n.Content.End)
			in.lines = append(in.lines, mdsyntax.Line{Start: ls, End: n.End})
			in.markup(ls, n.End)
		} else if n.Content.End < n.End {
			in.text(max(lastEnd(n), n.Content.End), n.End, style{fg: pal.muted})
		}
		end = n.End
	}
	if len(n.Children) == 0 && !shown {
		end = n.Content.Start
		if end < n.Start || end > n.End {
			end = n.End
		}
	}
	spec := wrapSpec{width: c.width, first: first, cont: cont, end: int32(c.rel(end)), dir: c.direction(n.Lines, n.Start, n.End)}
	*out = append(*out, c.headingRows(in.items, spec, n.Level, st.fg)...)
	in.release()
	if n.Level <= 2 && (!n.Setext || !shown) {
		glyph, color := pal.glyphs.h1, pal.accent
		if n.Level == 2 {
			glyph, color = pal.glyphs.h2, pal.border
		}
		r := row{cells: append([]vcell(nil), cont...), end: -1}
		r.cells = decor(r.cells, strings.Repeat(glyph, max(1, c.width-cellsWidth(cont))), style{fg: color})
		finishRow(&r)
		r.stops = false
		*out = append(*out, r)
	}
}

// lineEnd returns the end of the line that holds offset.
func lineEnd(src string, offset int) int {
	if i := strings.IndexByte(src[min(offset, len(src)):], '\n'); i >= 0 {
		return offset + i
	}
	return len(src)
}

// rule lays out a thematic break as a line across the view.
func (c *layoutCtx) rule(n *mdsyntax.Node, first []vcell, out *[]row) {
	r := row{cells: append([]vcell(nil), first...), lineEnd: true, end: int32(c.rel(n.End))}
	if c.revealed(n.Start, n.End) {
		r.cells = textCells(r.cells, c.src[n.Start:n.End], c.rel(n.Start), style{fg: c.pal.muted}, 0)
	} else {
		rule := decor(nil, strings.Repeat(c.pal.glyphs.rule, max(1, c.width-cellsWidth(first))), style{fg: c.pal.border})
		rule[0].src, rule[0].end = int32(c.rel(n.Start)), int32(c.rel(n.End))
		r.cells = append(r.cells, rule...)
	}
	finishRow(&r)
	*out = append(*out, r)
}

// rawLines lays out source lines as they are, in one style.
func (c *layoutCtx) rawLines(lines []mdsyntax.Line, end int, first, cont []vcell, st style, fill bool, out *[]row) {
	if len(lines) == 0 {
		c.emptyRow(first, end, out)
		return
	}
	in := c.inline(nil, false)
	for i, ln := range lines {
		if i > 0 {
			in.brk(lines[i-1].End)
		}
		in.text(ln.Start, ln.End, st)
	}
	rows := in.wrap(wrapSpec{width: c.width, first: first, cont: cont, end: int32(c.rel(lines[len(lines)-1].End))})
	if fill {
		for i := range rows {
			rows[i].fill, rows[i].filled = st.bg, true
		}
	}
	*out = append(*out, rows...)
}

// rawSpan lays out the source lines of [start, end) as they are.
func (c *layoutCtx) rawSpan(start, end int, first, cont []vcell, st style, fill bool, out *[]row) {
	var lines []mdsyntax.Line
	for ls := start; ls <= end; {
		le := lineEnd(c.src, ls)
		lines = append(lines, mdsyntax.Line{Start: ls, End: min(le, end)})
		if le >= end {
			break
		}
		ls = le + 1
	}
	c.rawLines(lines, end, first, cont, st, fill, out)
}

// quote lays out a block quote with a bar before each row. A GitHub alert
// gets its icon, its name and its color.
func (c *layoutCtx) quote(n *mdsyntax.Node, first, cont []vcell, st style, out *[]row) {
	pal := c.pal
	barColor := pal.border
	kind, ok := alertOf(n)
	if ok {
		barColor = alerts[kind].color(pal)
	}
	bar := decor(nil, pal.glyphs.quote+" ", style{fg: barColor})
	if c.reader != nil {
		c.markPrefix(bar)
	}
	f := append(append([]vcell(nil), first...), bar...)
	k := append(append([]vcell(nil), cont...), bar...)
	if len(n.Children) == 0 {
		c.emptyRow(f, n.End, out)
		return
	}
	inner := st
	if !ok {
		inner.attr |= cell.AttrItalic
	}
	if ok && !c.revealed(n.Children[0].Start, alertEnd(n)) {
		a := alerts[kind]
		title := row{cells: append([]vcell(nil), f...), end: -1}
		label := a.label
		if pal.glyphs.alertIcons {
			label = a.icon + "  " + label
		}
		title.cells = decor(title.cells, label, style{fg: barColor, attr: cell.AttrBold})
		// The alert's marker is the title row's stop, so the caret can
		// reach it and show it.
		title.cells[len(f)].src, title.cells[len(f)].end = int32(c.rel(n.Children[0].Start)), int32(c.rel(alertEnd(n)))
		title.lineEnd, title.end = true, int32(c.rel(alertEnd(n)))
		finishRow(&title)
		*out = append(*out, title)
		p := n.Children[0]
		rest := alertRest(p)
		if len(rest) > 0 {
			in := c.inline(p.Lines, c.active(p.Start, p.End))
			in.nodes(rest, inner, rest[0].Start)
			*out = append(*out, in.wrap(wrapSpec{width: c.width, first: k, cont: k, end: int32(c.rel(p.End)), dir: c.direction(p.Lines, p.Start, p.End)})...)
		}
		if len(n.Children) > 1 {
			c.gaps(lineAfter(c.src, p.End), n.Children[1].Start, k, out)
			c.blocks(n.Children[1:], k, k, inner, out)
		}
		return
	}
	c.blocks(n.Children, f, k, inner, out)
}

// alertOf returns the kind of a GitHub alert: a quote whose first line is
// [!NOTE], [!TIP], [!IMPORTANT], [!WARNING] or [!CAUTION].
func alertOf(n *mdsyntax.Node) (string, bool) {
	if len(n.Children) == 0 || n.Children[0].Kind != mdsyntax.Paragraph {
		return "", false
	}
	p := n.Children[0]
	if len(p.Children) == 0 {
		return "", false
	}
	text := ""
	for _, ch := range p.Children {
		if ch.Kind == mdsyntax.SoftBreak || ch.Kind == mdsyntax.HardBreak {
			break
		}
		if ch.Kind != mdsyntax.Text {
			return "", false
		}
		text += ch.Literal
	}
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, "[!") || !strings.HasSuffix(text, "]") {
		return "", false
	}
	kind := strings.ToUpper(text[2 : len(text)-1])
	_, ok := alerts[kind]
	return kind, ok
}

// alertEnd is where an alert's first line, its marker, ends.
func alertEnd(n *mdsyntax.Node) int {
	p := n.Children[0]
	if len(p.Lines) > 0 {
		return p.Lines[0].End
	}
	return p.End
}

// alertRest returns the inline nodes after an alert's marker line.
func alertRest(p *mdsyntax.Node) []*mdsyntax.Node {
	for i, ch := range p.Children {
		if ch.Kind == mdsyntax.SoftBreak || ch.Kind == mdsyntax.HardBreak {
			return p.Children[i+1:]
		}
	}
	return nil
}

// listDepth counts the lists around a list.
func listDepth(n *mdsyntax.Node) int {
	d := 0
	for p := n.Parent; p != nil; p = p.Parent {
		if p.Kind == mdsyntax.List {
			d++
		}
	}
	return d
}

// list lays out list items with their bullets, numbers or task boxes.
func (c *layoutCtx) list(n *mdsyntax.Node, first, cont []vcell, st style, out *[]row) {
	pal := c.pal
	depth := listDepth(n)
	for i, item := range n.Children {
		if i > 0 {
			c.gaps(lineAfter(c.src, n.Children[i-1].End), item.Start, cont, out)
			first = cont
		}
		var mark []vcell
		hang := 0
		switch {
		case n.Delimiter == '/':
			// A Typst term list has no bullet: the term leads and the
			// description hangs under it.
			hang = 2
		case n.Delimiter == '+':
			// A Typst numbered list counts its items, whatever their
			// markers.
			mark = decor(nil, strconv.Itoa(item.Number)+". ", style{fg: pal.muted, attr: cell.AttrBold})
		case item.Task != 0:
			glyph, color := pal.glyphs.taskOpen, pal.muted
			if item.Task == 2 {
				glyph, color = pal.glyphs.taskDone, pal.success
			}
			mark = decor(nil, glyph, style{fg: color})
			for j := range mark {
				mark[j].task, mark[j].end = true, int32(c.rel(item.TaskBox.Start))
			}
			mark = decor(mark, " ", style{})
		case n.Ordered:
			mark = decor(nil, c.src[item.Marker.Start:item.Marker.End]+" ", style{fg: pal.muted, attr: cell.AttrBold})
		default:
			mark = decor(nil, pal.glyphs.bullets[depth%3]+" ", style{fg: pal.accent})
		}
		f := append(append([]vcell(nil), first...), mark...)
		k := pad(append([]vcell(nil), cont...), cellsWidth(mark)+hang, cell.NoColor)
		if c.reader != nil {
			c.markPrefix(f[len(first):])
			c.markPrefix(k[len(cont):])
		}
		inner := st
		if item.Task == 2 {
			inner.fg, inner.attr = pal.muted, inner.attr|cell.AttrStrikethrough
		}
		if len(item.Children) == 0 {
			c.emptyRow(f, item.End, out)
			continue
		}
		// Inserting an empty item before a sublist can make that list its
		// first child. The parent still has a separate line and caret stop.
		if end := lineEnd(c.src, item.Marker.Start); item.Children[0].Start > end {
			c.emptyRow(f, end, out)
			c.gaps(end+1, item.Children[0].Start, k, out)
			f = k
		}
		c.blocks(item.Children, f, k, inner, out)
	}
}

// pictureRows lays out a picture or its centered placeholder. stop
// is the caret stop of its first row, or -1.
func (c *layoutCtx) pictureRows(p *ui.Picture, first, cont []vcell, loading bool, stop int, out *[]row) {
	room := c.width - cellsWidth(cont)
	left := max(0, (room-p.Cols)/2)
	for k := range p.Rows {
		prefix := cont
		if k == 0 {
			prefix = first
		}
		r := row{cells: append([]vcell(nil), prefix...), end: -1}
		r.cells = pad(r.cells, left+cellsWidth(cont)-cellsWidth(prefix), cell.NoColor)
		pc := vcell{width: uint8(min(p.Cols, 255)), pic: p, picRow: int16(k), loading: loading, src: -1, end: -1}
		if k == 0 && stop >= 0 {
			pc.src, pc.end = int32(c.rel(stop)), int32(c.rel(stop))
		}
		r.cells = append(r.cells, pc)
		if stop >= 0 {
			r.hit = int32(c.rel(stop)) + 1
		}
		finishRow(&r)
		*out = append(*out, r)
	}
}

// noteRow lays out a line of text that is not in the source, such as an
// error message.
func (c *layoutCtx) noteRow(text string, first, cont []vcell, st style, stop int, out *[]row) {
	in := c.inline(nil, false)
	in.add(decor(nil, text, st))
	rows := in.wrap(wrapSpec{width: c.width, first: first, cont: cont, end: -1})
	for i := range rows {
		rows[i].lineEnd, rows[i].end = false, -1
		if stop >= 0 {
			rows[i].hit = int32(c.rel(stop)) + 1
		}
		finishRow(&rows[i])
		rows[i].stops = false
	}
	if stop >= 0 && len(rows) > 0 && len(rows[0].cells) > len(first) {
		rows[0].cells[len(first)].src, rows[0].cells[len(first)].end = int32(c.rel(stop)), int32(c.rel(stop))
		finishRow(&rows[0])
	}
	*out = append(*out, rows...)
}
