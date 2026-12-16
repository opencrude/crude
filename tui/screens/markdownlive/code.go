package markdownlive

import (
	"strings"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"

	"crude/text/mdsyntax"
	"crude/tui/cell"
	"crude/tui/rendering"
)

// maxHighlight is the largest code block that gets syntax colors.
const maxHighlight = 256 << 10

// codeLang is the first word of a fence's info string, in lower case.
func codeLang(src string, n *mdsyntax.Node) string {
	if n.Info.Len() == 0 {
		return ""
	}
	info := strings.TrimSpace(src[n.Info.Start:n.Info.End])
	if i := strings.IndexAny(info, " \t{"); i >= 0 {
		info = info[:i]
	}
	return strings.ToLower(info)
}

func isMermaid(lang string) bool { return lang == "mermaid" }

func isMath(lang string) bool {
	return lang == "math" || lang == "latex" || lang == "tex" || lang == "katex"
}

// code lays out a code block on a tinted band. A fenced block shows its
// language instead of its fences, unless the caret is inside. A Mermaid or
// math block shows its drawing instead of its source, and both while the
// caret is inside.
func (c *layoutCtx) code(n *mdsyntax.Node, first, cont []vcell, out *[]row) {
	pal := c.pal
	lang := codeLang(c.src, n)
	active := c.active(n.Start, n.End)
	drawn := n.Fenced && (isMermaid(lang) || isMath(lang))
	if drawn && !active {
		if c.drawing(n, lang, first, cont, out) {
			return
		}
	}
	band := style{fg: pal.fg, bg: pal.codeBg}
	markup := style{fg: pal.muted, bg: pal.codeBg}
	inset := pad(nil, 1, pal.codeBg)
	f := append(append([]vcell(nil), first...), inset...)
	k := append(append([]vcell(nil), cont...), inset...)
	var rows []row
	add := func(rs []row) {
		for i := range rs {
			rs[i].fill, rs[i].filled = pal.codeBg, true
		}
		rows = append(rows, rs...)
	}
	prefix := func() []vcell {
		if len(rows) == 0 {
			return f
		}
		return k
	}
	if n.Fenced {
		fenceEnd := lineEnd(c.src, n.Marker.Start)
		if active || c.revealed(n.Start, fenceEnd) {
			in := inliner{c: c}
			in.text(n.Marker.Start, fenceEnd, markup)
			add(wrap(in.items, wrapSpec{width: c.width, first: prefix(), cont: k, end: int32(c.rel(fenceEnd))}))
		} else {
			label := lang
			if pal.glyphs.code != "" {
				label = pal.glyphs.code + " " + lang
			}
			r := row{cells: append([]vcell(nil), prefix()...), lineEnd: true, end: int32(c.rel(fenceEnd))}
			r.cells = decor(r.cells, strings.TrimSpace(label), style{fg: pal.muted, bg: pal.codeBg, attr: cell.AttrItalic})
			if len(r.cells) > len(f) {
				r.cells[len(f)].src, r.cells[len(f)].end = int32(c.rel(n.Marker.Start)), int32(c.rel(fenceEnd))
			}
			finishRow(&r)
			add([]row{r})
		}
	}
	colors := highlight(pal, lexerFor(lang), c.src, n.Lines)
	for i, ln := range n.Lines {
		in := inliner{c: c}
		in.add(pad(nil, ln.Pad, pal.codeBg))
		if colors == nil {
			in.text(ln.Start, ln.End, band)
		} else {
			for _, run := range colors[i] {
				in.text(ln.Start+run.start, ln.Start+run.end, style{fg: run.fg, bg: pal.codeBg})
			}
		}
		add(wrap(in.items, wrapSpec{width: c.width, first: prefix(), cont: k, end: int32(c.rel(ln.End))}))
	}
	if n.Fenced && len(n.Lines) == 0 && n.Closer.Len() == 0 && !active {
		// An empty block that is not closed still gets a row to type in.
		r := row{cells: append([]vcell(nil), k...), lineEnd: true, end: int32(c.rel(n.End))}
		finishRow(&r)
		add([]row{r})
	}
	if n.Fenced && n.Closer.Len() > 0 {
		if active || c.revealed(n.Closer.Start, n.Closer.End) {
			in := inliner{c: c}
			in.text(lineStart(c.src, n.Closer.Start), n.Closer.End, markup)
			add(wrap(in.items, wrapSpec{width: c.width, first: prefix(), cont: k, end: int32(c.rel(n.Closer.End))}))
		} else if len(rows) > 0 {
			// A blank band row stands in for the closing fence, so the block
			// keeps its height when the caret enters it and the text below
			// does not move under the pointer.
			r := row{cells: append([]vcell(nil), k...), end: -1}
			finishRow(&r)
			r.stops = false
			add([]row{r})
		}
	}
	if !n.Fenced && len(rows) == 0 {
		c.emptyRow(first, n.End, out)
		return
	}
	*out = append(*out, rows...)
	if drawn && active {
		c.drawing(n, lang, cont, cont, out)
	}
}

// lineStart returns the start of the line that holds offset.
func lineStart(src string, offset int) int {
	return strings.LastIndexByte(src[:min(offset, len(src))], '\n') + 1
}

// mathBlock lays out display math between $$ lines: its drawing, or its
// source and its drawing while the caret is inside.
func (c *layoutCtx) mathBlock(n *mdsyntax.Node, first, cont []vcell, out *[]row) {
	active := c.active(n.Start, n.End)
	if !active && c.drawing(n, "math", first, cont, out) {
		return
	}
	c.rawSpan(n.Start, n.End, first, cont, style{fg: c.pal.accent}, false, out)
	if active {
		c.drawing(n, "math", cont, cont, out)
	}
}

// codeExpr lays out a Typst code block. A rule, such as #set or #let, has
// no picture of its own and shows as quiet source; other code shows what it
// draws, or its source and its drawing while the caret is inside.
func (c *layoutCtx) codeExpr(n *mdsyntax.Node, first, cont []vcell, out *[]row) {
	if mdsyntax.IsRule(c.src, n) {
		c.rawSpan(n.Start, n.End, first, cont, style{fg: c.pal.muted}, false, out)
		return
	}
	c.mathBlock(n, first, cont, out)
}

// codeText joins a block's lines.
func codeText(src string, lines []mdsyntax.Line) string {
	var b strings.Builder
	for i, ln := range lines {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(src[ln.Start:ln.End])
	}
	return b.String()
}

// drawing lays out the picture of a Mermaid or math block. It returns false
// when there is nothing to show yet and the source should show instead.
func (c *layoutCtx) drawing(n *mdsyntax.Node, lang string, first, cont []vcell, out *[]row) bool {
	pal := c.pal
	text := codeText(c.src, n.Lines)
	if strings.TrimSpace(text) == "" {
		return false
	}
	room := max(8, c.width-cellsWidth(cont))
	req := pictureRequest{kind: kindMermaid, source: text, maxCols: room, maxRows: max(6, c.height*3/4)}
	switch {
	case c.typst && (n.Kind == mdsyntax.MathBlock || n.Kind == mdsyntax.CodeExpr):
		// A Typst block draws from its whole source, dollar signs and
		// hash included.
		req = pictureRequest{kind: kindTypst, source: c.src[n.Start:n.End], preamble: c.preamble, display: true, maxCols: room, maxRows: max(3, c.height*3/4)}
	case isMath(lang):
		req = pictureRequest{kind: kindMath, source: text, display: true, maxCols: room, maxRows: max(3, c.height/2)}
	}
	got := c.picture(req)
	switch {
	case got.picture != nil:
		c.pictureRows(got.picture, first, cont, true, n.Start, out)
		return true
	case got.text != nil:
		st := style{fg: pal.accent}
		for i, line := range got.text {
			prefix := cont
			if i == 0 {
				prefix = first
			}
			stop := -1
			if i == 0 {
				stop = n.Start
			}
			room := c.width - cellsWidth(cont)
			left := max(0, (room-rendering.PlainWidth(line))/2)
			c.noteRow(strings.Repeat(" ", left)+line, prefix, cont, st, stop, out)
		}
		return true
	case got.err != "":
		c.noteRow(got.err, first, cont, style{fg: pal.danger}, n.Start, out)
		return false
	case got.pending:
		what := "Drawing the diagram…"
		switch {
		case req.kind == kindMath || n.Kind == mdsyntax.MathBlock:
			what = "Drawing the formula…"
		case req.kind == kindTypst:
			what = "Drawing…"
		}
		if pal.glyphs.diagram != "" && req.kind == kindMermaid {
			what = pal.glyphs.diagram + "  " + what
		}
		c.noteRow(what, first, cont, style{fg: pal.muted, attr: cell.AttrItalic}, n.Start, out)
		return true
	}
	return false
}

// colorRun colors bytes [start, end) of a code line.
type colorRun struct {
	start, end int
	fg         cell.Color
}

// lexerFor returns the lexer of a fence's language, or nil.
func lexerFor(lang string) chroma.Lexer {
	if lang == "" {
		return nil
	}
	lexer := lexers.Get(lang)
	if lexer == nil {
		lexer = rendering.MatchLexer("file." + lang)
	}
	if lexer == nil || lexer.Config().Name == "fallback" {
		return nil
	}
	return lexer
}

// highlight colors each line of a code block, or returns nil without a
// lexer.
func highlight(pal *palette, lexer chroma.Lexer, src string, lines []mdsyntax.Line) [][]colorRun {
	if lexer == nil || len(lines) == 0 || lines[len(lines)-1].End-lines[0].Start > maxHighlight {
		return nil
	}
	text := codeText(src, lines)
	it, err := chroma.Coalesce(lexer).Tokenise(&chroma.TokeniseOptions{State: "root", EnsureLF: false}, text)
	if err != nil {
		return nil
	}
	out := make([][]colorRun, len(lines))
	line, col := 0, 0
	for token := it(); token != chroma.EOF; token = it() {
		fg := pal.tokenColor(token.Type)
		for part := range strings.SplitAfterSeq(token.Value, "\n") {
			if line >= len(out) {
				break
			}
			body := strings.TrimSuffix(part, "\n")
			if body != "" {
				end := min(col+len(body), lines[line].End-lines[line].Start)
				if end > col {
					out[line] = append(out[line], colorRun{start: col, end: end, fg: fg})
				}
			}
			col += len(body)
			if strings.HasSuffix(part, "\n") {
				line++
				col = 0
			}
		}
	}
	// Bytes the lexer skipped keep the text color.
	for i := range out {
		width := lines[i].End - lines[i].Start
		var filled []colorRun
		at := 0
		for _, r := range out[i] {
			if r.start > at {
				filled = append(filled, colorRun{start: at, end: r.start, fg: pal.fg})
			}
			filled = append(filled, r)
			at = r.end
		}
		if at < width {
			filled = append(filled, colorRun{start: at, end: width, fg: pal.fg})
		}
		out[i] = filled
	}
	return out
}
