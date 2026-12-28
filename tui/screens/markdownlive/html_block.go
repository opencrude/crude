package markdownlive

import (
	"slices"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/net/html"

	"crude/text/mdsyntax"
	"crude/tui/bidi"
	"crude/tui/cell"
)

// htmlBlock lays out an HTML block. Away from the caret it shows what the
// HTML shows. With the caret on one of its lines, each source line is a row
// at the margin that keeps its styles, and every tag shows as quiet markup,
// so each line can be reached and edited in place.
func (c *layoutCtx) htmlBlock(n *mdsyntax.Node, first, cont []vcell, out *[]row) {
	if c.typst || len(n.Lines) == 0 {
		c.rawLines(n.Lines, n.End, first, cont, style{fg: c.pal.muted}, false, out)
		return
	}
	before := len(*out)
	f := htmlFlow{c: c, out: out, first: first, cont: cont, base: style{fg: c.pal.fg}, lines: n.Lines,
		lastEnd: n.Start, active: c.revealed(n.Start, n.End)}
	f.run()
	if len(*out) == before && c.reader == nil {
		// A comment or a closing tag alone still needs a row to edit.
		c.rawLines(n.Lines, n.End, first, cont, style{fg: c.pal.muted}, false, out)
	}
}

// htmlFlow lays out the elements of an HTML block into rows, one
// paragraph at a time, or one source line at a time while it is active.
type htmlFlow struct {
	c           *layoutCtx
	out         *[]row
	first, cont []vcell
	base        style
	lines       []mdsyntax.Line
	active      bool
	// text is the block's lines joined by line endings; starts holds where
	// each line starts in text.
	text   string
	starts []int

	in      inliner
	ready   bool
	content bool // the paragraph shows something
	// line holds the elements open where the paragraph's content starts.
	// They decide its heading level, alignment and prefixes.
	line []htmlFrame
	// fresh is the start of a line, where white space shows nothing.
	fresh bool
	// space is pending white space in text, shown before the next word.
	space, spaceEnd int
	spaceSt         style
	plain           strings.Builder // the paragraph's words, for its direction
	lastEnd         int             // source offset after the last thing shown

	stack   []htmlFrame
	hidden  int
	margin  bool
	emitted bool
	preHead bool // a line ending right after <pre> belongs to the tag
}

// htmlFrame is an open element.
type htmlFrame struct {
	name   string
	st     style
	align  string
	level  int
	pre    bool
	count  int     // the next number of an ordered list
	mark   []vcell // a list item's bullet or number
	marked bool    // the bullet showed
	cells  int     // the cells of the table row so far
}

func (f *htmlFlow) run() {
	var b strings.Builder
	f.starts = make([]int, len(f.lines))
	for i, ln := range f.lines {
		if i > 0 {
			b.WriteByte('\n')
		}
		f.starts[i] = b.Len()
		b.WriteString(f.c.src[ln.Start:ln.End])
	}
	f.text = b.String()
	f.space = -1
	z := html.NewTokenizer(strings.NewReader(f.text))
	at := 0
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			break
		}
		size := len(z.Raw())
		switch tt {
		case html.TextToken:
			f.words(f.text[at:at+size], at)
		case html.StartTagToken, html.EndTagToken, html.SelfClosingTagToken:
			if t, ok := readHTMLTag(z, tt); ok {
				f.tag(t, at, at+size)
			}
		default:
			if f.active {
				f.source(at, at+size, style{fg: f.c.pal.muted})
			}
		}
		at += size
	}
	if f.active {
		f.lastEnd = f.lines[len(f.lines)-1].End
	}
	f.flush()
}

// abs converts an offset in text to a source offset.
func (f *htmlFlow) abs(k int) int {
	i := max(0, sort.Search(len(f.starts), func(i int) bool { return f.starts[i] > k })-1)
	ln := f.lines[i]
	return min(ln.Start+k-f.starts[i], ln.End)
}

func (f *htmlFlow) inliner() *inliner {
	if !f.ready {
		f.in = f.c.inline(nil, false)
		f.ready, f.fresh = true, true
	}
	return &f.in
}

// show records that the paragraph shows something. Its first content fixes
// the elements that frame it, and a list item's bullet shows only once.
func (f *htmlFlow) show() {
	f.inliner()
	if f.content {
		return
	}
	f.content = true
	f.line = append(f.line[:0], f.stack...)
	for i := range f.stack {
		f.stack[i].marked = true
	}
}

func (f *htmlFlow) style() style {
	if len(f.stack) == 0 {
		return f.base
	}
	return f.stack[len(f.stack)-1].st
}

func (f *htmlFlow) pre() bool {
	for i := range f.stack {
		if f.stack[i].pre {
			return true
		}
	}
	return false
}

func isHTMLSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\f'
}

// source shows [start, end) of the joined lines as written, one row for
// each line.
func (f *htmlFlow) source(start, end int, st style) {
	for start < end {
		if f.text[start] == '\n' {
			f.lineBreak(start)
			start++
			continue
		}
		stop := start + strings.IndexByte(f.text[start:end]+"\n", '\n')
		f.show()
		f.in.text(f.abs(start), f.abs(stop), st)
		f.plain.WriteString(f.text[start:stop])
		f.lastEnd = f.abs(stop)
		start = stop
	}
}

// lineBreak ends an active row at the line ending at offset k.
func (f *htmlFlow) lineBreak(k int) {
	f.lastEnd = f.abs(k)
	if !f.content {
		f.c.emptyRow(f.cont, f.lastEnd, f.out)
		f.first = f.cont
		f.ready, f.space = false, -1
		return
	}
	f.flush()
}

// words shows text that starts at offset at of the joined lines. White
// space collapses to one space, except in preformatted text and on active
// rows.
func (f *htmlFlow) words(raw string, at int) {
	st := f.style()
	if f.active {
		if f.hidden > 0 {
			st = style{fg: f.c.pal.muted}
		}
		f.source(at, at+len(raw), st)
		return
	}
	if f.hidden > 0 {
		return
	}
	in := f.inliner()
	if f.pre() {
		if f.preHead && strings.HasPrefix(raw, "\n") {
			raw, at = raw[1:], at+1
		}
		f.preHead = false
		for i := 0; i < len(raw); {
			if raw[i] == '\n' {
				f.show()
				in.brk(f.abs(at + i))
				f.lastEnd = f.abs(at + i)
				i++
				continue
			}
			j := i + strings.IndexByte(raw[i:]+"\n", '\n')
			f.word(raw[i:j], at+i, st)
			i = j
		}
		return
	}
	for i := 0; i < len(raw); {
		j := i
		if isHTMLSpace(raw[i]) {
			for j < len(raw) && isHTMLSpace(raw[j]) {
				j++
			}
			if !f.fresh && f.space < 0 {
				f.space, f.spaceEnd, f.spaceSt = at+i, at+j, st
			}
			i = j
			continue
		}
		for j < len(raw) && !isHTMLSpace(raw[j]) {
			j++
		}
		f.word(raw[i:j], at+i, st)
		i = j
	}
}

// pendingSpace shows the white space before a word.
func (f *htmlFlow) pendingSpace() {
	if f.space < 0 {
		return
	}
	a, b := f.abs(f.space), f.abs(f.spaceEnd)
	if f.c.src[a:b] == " " {
		f.in.text(a, b, f.spaceSt)
	} else {
		f.in.literal(" ", a, b, f.spaceSt)
	}
	f.plain.WriteByte(' ')
	f.space = -1
}

// word shows a run of text without line endings, with its character
// references decoded.
func (f *htmlFlow) word(w string, at int, st style) {
	in := f.inliner()
	f.pendingSpace()
	f.show()
	f.fresh = false
	f.lastEnd = f.abs(at + len(w))
	if script := htmlScript(func(yield func(string) bool) {
		for i := range f.stack {
			if !yield(f.stack[i].name) {
				return
			}
		}
	}); script != "" && !f.pre() {
		if text, ok := scriptText(html.UnescapeString(w), script); ok {
			in.literal(text, f.abs(at), f.abs(at+len(w)), st)
			f.plain.WriteString(text)
			return
		}
		if st.fg == f.c.pal.fg {
			st.fg = f.c.pal.muted
		}
	}
	for len(w) > 0 {
		k := strings.IndexByte(w, '&')
		if k < 0 {
			k = len(w)
		}
		if k > 0 {
			in.text(f.abs(at), f.abs(at+k), st)
			f.plain.WriteString(w[:k])
		}
		if k == len(w) {
			return
		}
		size := referenceSize(w[k:])
		if size == 0 {
			in.text(f.abs(at+k), f.abs(at+k+1), st)
			f.plain.WriteByte('&')
			size = 1
		} else {
			decoded := html.UnescapeString(w[k : k+size])
			in.literal(decoded, f.abs(at+k), f.abs(at+k+size), st)
			f.plain.WriteString(decoded)
		}
		w, at = w[k+size:], at+k+size
	}
}

// referenceSize is the length of the character reference at the start of
// s, such as &amp; or &#x27;, or 0 when s starts with a plain ampersand.
func referenceSize(s string) int {
	for i := 1; i < len(s) && i <= 32; i++ {
		switch b := s[i]; {
		case b == ';':
			if i == 1 {
				return 0
			}
			return i + 1
		case b == '#' && i == 1, b >= '0' && b <= '9', b >= 'a' && b <= 'z', b >= 'A' && b <= 'Z':
		default:
			return 0
		}
	}
	return 0
}

// tag applies a tag at [start, end) of the joined lines.
func (f *htmlFlow) tag(t htmlTag, start, end int) {
	kind, known := htmlElements[t.name]
	markup := style{fg: f.c.pal.muted}
	if f.hidden > 0 || kind == htmlHidden {
		switch {
		case kind != htmlHidden || t.void:
		case t.end:
			f.hidden = max(0, f.hidden-1)
		default:
			f.hidden++
		}
		if f.active {
			f.source(start, end, markup)
		}
		return
	}
	if !known {
		// GitHub drops an unknown element and keeps its text.
		if f.active {
			f.source(start, end, markup)
		}
		return
	}
	if f.active {
		f.activeTag(t, start, end)
		return
	}
	switch {
	case t.name == "br":
		in := f.inliner()
		f.show()
		f.space = -1
		in.brk(f.abs(start))
		f.fresh, f.lastEnd = true, f.abs(end)
		return
	case t.name == "img":
		f.image(t, start, end)
		return
	case t.name == "hr":
		f.flush()
		f.rule(f.abs(start), f.abs(end))
		f.margin = true
		return
	case t.name == "input" && t.attr("type") == "checkbox":
		f.checkbox(t, start, end)
		return
	case t.void:
		return
	}
	if kind == htmlBlock {
		f.flush()
		if htmlMargin[t.name] {
			f.margin = true
		}
	}
	if t.end {
		f.pop(t.name)
		return
	}
	f.push(t)
}

// activeTag applies a tag on active rows: its markup shows where it is,
// inside the element that it opens.
func (f *htmlFlow) activeTag(t htmlTag, start, end int) {
	c := f.c
	markup := style{fg: c.pal.muted, bg: f.style().bg}
	switch {
	case t.name == "img":
		a, b := f.abs(start), f.abs(end)
		if c.active(a, b-1) && c.caretLo == c.caretHi {
			f.source(start, end, markup)
			return
		}
		f.image(t, start, end)
		return
	case t.end:
		f.pop(t.name)
		markup.bg = f.style().bg
	case !t.void:
		f.push(t)
		markup.bg = f.style().bg
	}
	f.source(start, end, markup)
}

// push opens an element.
func (f *htmlFlow) push(t htmlTag) {
	pal := f.c.pal
	fr := htmlFrame{name: t.name, st: htmlStyle(t, f.style(), pal), align: strings.ToLower(t.attr("align"))}
	switch t.name {
	case "center":
		fr.align = "center"
	case "h1", "h2", "h3", "h4", "h5", "h6":
		fr.level = int(t.name[1] - '0')
		fr.st.fg, fr.st.attr = pal.headingColor(fr.level), fr.st.attr|cell.AttrBold
	case "pre":
		fr.pre, fr.st.bg = true, pal.codeBg
		f.preHead = true
	case "blockquote":
		fr.st.attr |= cell.AttrItalic
	case "ol":
		fr.count = 1
		if n, err := strconv.Atoi(t.attr("start")); err == nil {
			fr.count = n
		}
	case "li":
		depth, list := 0, -1
		for i := range f.stack {
			if f.stack[i].name == "ul" || f.stack[i].name == "ol" {
				depth, list = depth+1, i
			}
		}
		if list >= 0 && f.stack[list].name == "ol" {
			fr.mark = decor(nil, strconv.Itoa(f.stack[list].count)+". ", style{fg: pal.muted, attr: cell.AttrBold})
			f.stack[list].count++
		} else {
			fr.mark = decor(nil, pal.glyphs.bullets[max(0, depth-1)%3]+" ", style{fg: pal.accent})
		}
	case "summary":
		fr.st.attr |= cell.AttrBold
		if !f.active {
			f.inliner().add(decor(nil, pal.glyphs.disclosure+" ", style{fg: pal.accent}))
		}
	case "td", "th":
		for i := len(f.stack) - 1; i >= 0; i-- {
			if f.stack[i].name != "tr" {
				continue
			}
			if f.stack[i].cells > 0 && !f.active {
				f.space = -1
				f.inliner().add(decor(nil, " "+pal.glyphs.tableV+" ", style{fg: pal.border}))
			}
			f.stack[i].cells++
			break
		}
	}
	f.stack = append(f.stack, fr)
	if t.name == "summary" && !f.active {
		f.show()
	}
}

// pop closes the innermost element named name and those inside it. A
// stray end tag changes nothing.
func (f *htmlFlow) pop(name string) {
	for i, fr := range slices.Backward(f.stack) {
		if fr.name == name {
			f.stack = f.stack[:i]
			return
		}
	}
}

// image shows an img element where the paragraph is.
func (f *htmlFlow) image(t htmlTag, start, end int) {
	in := f.inliner()
	f.pendingSpace()
	f.show()
	first, _ := f.prefixes(f.stack)
	in.htmlImage(t, f.abs(start), f.abs(end), f.style(), f.c.width-cellsWidth(first))
	f.fresh, f.lastEnd = false, f.abs(end)
	f.plain.WriteString(t.attr("alt"))
}

// checkbox shows a task box.
func (f *htmlFlow) checkbox(t htmlTag, start, end int) {
	in := f.inliner()
	f.pendingSpace()
	f.show()
	pal := f.c.pal
	glyph, color := pal.glyphs.taskOpen, pal.muted
	if _, ok := t.attrs["checked"]; ok {
		glyph, color = pal.glyphs.taskDone, pal.success
	}
	in.literal(glyph, f.abs(start), f.abs(end), style{fg: color})
	f.fresh, f.lastEnd = false, f.abs(end)
}

// prefixes are the container prefixes of a paragraph in frames: the bars
// of quotes and the bullets of list items.
func (f *htmlFlow) prefixes(frames []htmlFrame) (first, cont []vcell) {
	c, pal := f.c, f.c.pal
	first = append([]vcell(nil), f.first...)
	cont = append([]vcell(nil), f.cont...)
	for i := range frames {
		fr := &frames[i]
		switch fr.name {
		case "blockquote":
			bar := decor(nil, pal.glyphs.quote+" ", style{fg: pal.border})
			if c.reader != nil {
				c.markPrefix(bar)
			}
			first = append(first, bar...)
			cont = append(cont, bar...)
		case "li":
			w := cellsWidth(fr.mark)
			if fr.marked {
				first = pad(first, w, cell.NoColor)
			} else {
				m := append([]vcell(nil), fr.mark...)
				if c.reader != nil {
					c.markPrefix(m)
				}
				first = append(first, m...)
			}
			cont = pad(cont, w, cell.NoColor)
		case "dd":
			first, cont = pad(first, 2, cell.NoColor), pad(cont, 2, cell.NoColor)
		}
	}
	return c.fitPrefix(first), c.fitPrefix(cont)
}

// flush lays out the paragraph so far.
func (f *htmlFlow) flush() {
	if !f.ready {
		return
	}
	f.ready, f.space = false, -1
	in := &f.in
	plain := f.plain.String()
	f.plain.Reset()
	if !f.content {
		in.release()
		return
	}
	f.content = false
	c, pal := f.c, f.c.pal
	if f.emitted && f.margin && !f.active {
		c.emptyRow(f.cont, f.lastEnd, f.out)
	}
	first, cont := f.prefixes(f.line)
	dir := bidi.LeftToRight
	if bidi.NeedsLayout(plain) {
		if d, _ := bidi.ProseDirection(plain, bidi.Auto); d == bidi.RightToLeft {
			dir = d
		}
	}
	spec := wrapSpec{width: c.width, first: first, cont: cont, end: int32(c.rel(f.lastEnd)), dir: dir}
	level, align, pre := 0, "", false
	for _, fr := range slices.Backward(f.line) {
		if level == 0 {
			level = fr.level
		}
		if align == "" {
			align = fr.align
		}
		pre = pre || fr.pre
	}
	var rows []row
	if level > 0 {
		heading := ""
		if !f.active {
			heading = align
		}
		rows = c.headingRows(in.items, spec, level, pal.headingColor(level), heading, f.active)
		in.release()
	} else {
		rows = in.wrap(spec)
	}
	if pre {
		for i := range rows {
			rows[i].fill, rows[i].filled = pal.codeBg, true
		}
	}
	if !f.active {
		// A line being edited starts at the margin, where its markup
		// wraps and reads as written.
		alignRows(rows, cellsWidth(cont), align, c.width)
	}
	*f.out = append(*f.out, rows...)
	if level > 0 && level <= 2 && !f.active {
		glyph, color := pal.glyphs.h1, pal.accent
		if level == 2 {
			glyph, color = pal.glyphs.h2, pal.border
		}
		r := row{cells: append([]vcell(nil), cont...), end: -1}
		r.cells = decor(r.cells, strings.Repeat(glyph, max(1, c.width-cellsWidth(cont))), style{fg: color})
		finishRow(&r)
		r.stops = false
		*f.out = append(*f.out, r)
	}
	f.first = f.cont
	f.emitted, f.margin = true, false
}

// rule shows a horizontal rule of source [start, end).
func (f *htmlFlow) rule(start, end int) {
	c := f.c
	if f.emitted {
		c.emptyRow(f.cont, start, f.out)
	}
	first, _ := f.prefixes(f.stack)
	r := row{cells: first, lineEnd: true, end: int32(c.rel(end))}
	line := decor(nil, strings.Repeat(c.pal.glyphs.rule, max(1, c.width-cellsWidth(first))), style{fg: c.pal.border})
	line[0].src, line[0].end = int32(c.rel(start)), int32(c.rel(end))
	r.cells = append(r.cells, line...)
	finishRow(&r)
	*f.out = append(*f.out, r)
	f.first = f.cont
	f.emitted = true
}

// alignRows centers or right-aligns rows after a prefix of prefix columns
// in width columns. Rows with right-to-left text keep their own order.
func alignRows(rows []row, prefix int, align string, width int) {
	if align != "center" && align != "right" {
		return
	}
	for i := range rows {
		r := &rows[i]
		// A drawn heading was placed before its glyphs were drawn.
		if len(r.segs) > 0 || r.rtl || r.heading != nil {
			continue
		}
		room := width
		used := cellsWidth(r.cells)
		for k := len(r.cells) - 1; k >= 0 && r.cells[k].pic == nil && r.cells[k].text == " "; k-- {
			used -= int(r.cells[k].width)
		}
		gap := room - used
		if align == "center" {
			gap /= 2
		}
		if gap <= 0 {
			continue
		}
		at, col := 0, 0
		for at < len(r.cells) && col < prefix {
			col += int(r.cells[at].width)
			at++
		}
		cells := make([]vcell, 0, len(r.cells)+gap)
		cells = append(cells, r.cells[:at]...)
		cells = pad(cells, gap, cell.NoColor)
		r.cells = append(cells, r.cells[at:]...)
		if r.endCol >= col {
			r.endCol += gap
		}
	}
}
