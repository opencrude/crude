package markdownlive

import (
	"strings"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"

	"crude/text/mdsyntax"
	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/ui"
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

// Passive previews have no active range. Once editing, even the first
// byte of the opening fence is a reachable stop.
func (c *layoutCtx) editingDrawing(n *mdsyntax.Node) bool {
	return c.active(n.Start, n.End)
}

// code lays out a code block on a tinted band. The opening rule names
// the language until its source line is active. A Mermaid or
// math block shows its drawing instead of its source, and both while the
// caret is inside.
func (c *layoutCtx) code(n *mdsyntax.Node, first, cont []vcell, out *[]row) {
	pal := c.pal
	lang := codeLang(c.src, n)
	drawn := !c.typst && n.Fenced && (isMermaid(lang) || isMath(lang) || lang == "typst")
	active := drawn && c.editingDrawing(n)
	if drawn && !active {
		if c.drawing(n, lang, first, cont, out) {
			return
		}
	}
	lexer := lexerFor(lang)
	band := style{fg: pal.fg, bg: pal.codeBg}
	markup := style{fg: pal.muted, bg: pal.codeBg}
	// The fill is the block. Only a terminal without colors needs its lines.
	side := " "
	if pal.tokens.Lines() {
		side = "│"
	}
	inset := decor(nil, side, style{fg: pal.codeBorder, bg: pal.codeRim()})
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
		if c.revealed(n.Start, fenceEnd) {
			in := c.inline(nil, false)
			in.text(n.Marker.Start, fenceEnd, markup)
			add(in.wrap(wrapSpec{width: c.width, first: prefix(), cont: k, end: int32(c.rel(fenceEnd))}))
		} else {
			r := row{cells: append([]vcell(nil), prefix()...), lineEnd: true, end: int32(c.rel(fenceEnd))}
			pal.codeCorner(r.cells, 0)
			r.cells = pal.codeHeader(r.cells, c.width, lang, lexer)
			if c.reader == nil && len(r.cells) > len(f) {
				r.cells[len(f)].src, r.cells[len(f)].end = int32(c.rel(n.Marker.Start)), int32(c.rel(fenceEnd))
			}
			finishRow(&r)
			add([]row{r})
		}
	}
	colors := highlight(pal, lexer, c.src, n.Lines)
	for i, ln := range n.Lines {
		in := c.inline(nil, false)
		in.add(pad(nil, ln.Pad, pal.codeBg))
		if colors == nil {
			in.text(ln.Start, ln.End, band)
		} else {
			for _, run := range colors[i] {
				in.text(ln.Start+run.start, ln.Start+run.end, style{fg: run.fg, bg: pal.codeBg})
			}
		}
		add(in.wrap(wrapSpec{width: c.width, first: prefix(), cont: k, end: int32(c.rel(ln.End))}))
	}
	if n.Fenced && len(n.Lines) == 0 && n.Closer.Len() == 0 && !active {
		// An empty block that is not closed still gets a row to type in.
		r := row{cells: append([]vcell(nil), k...), lineEnd: true, end: int32(c.rel(n.End))}
		finishRow(&r)
		add([]row{r})
	}
	if n.Fenced && n.Closer.Len() > 0 {
		if c.revealed(n.Closer.Start, n.Closer.End) {
			in := c.inline(nil, false)
			in.text(lineStart(c.src, n.Closer.Start), n.Closer.End, markup)
			add(in.wrap(wrapSpec{width: c.width, first: prefix(), cont: k, end: int32(c.rel(n.Closer.End))}))
		} else if len(rows) > 0 {
			// Keep the same height when editing the closing fence.
			r := row{cells: append([]vcell(nil), k...), end: -1, hit: int32(c.rel(n.Closer.Start)) + 1}
			pal.codeCorner(r.cells, 6)
			r.cells = decor(r.cells, strings.Repeat(pal.codeRule(), max(0, c.width-cellsWidth(k))), style{fg: pal.codeBorder, bg: pal.codeRim()})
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

// codeRule is what fills the first and the last row of a block.
func (p *palette) codeRule() string {
	if p.tokens.Lines() {
		return "─"
	}
	return " "
}

// codeRim is the fill behind the lines of a block. A line stands in the middle
// of its cell, so the fill of the code starts beside it.
func (p *palette) codeRim() cell.Color {
	if p.tokens.Lines() {
		return p.tokens.Color(ui.ColorBg)
	}
	return p.codeBg
}

// codeCorner joins the side line of a block, the last of cells, to the line above
// or below the code. at is the corner in palette.corners.
func (p *palette) codeCorner(cells []vcell, at int) {
	if p.tokens.Lines() {
		cells[len(cells)-1].text = p.glyphs.corners[at]
	}
}

// codeHeader uses the syntax lexer's filename pattern for the same icon
// as a file of that language. The rule and label are never copyable code.
func (p *palette) codeHeader(cells []vcell, width int, lang string, lexer chroma.Lexer) []vcell {
	room := max(0, width-cellsWidth(cells))
	rule := style{fg: p.codeBorder, bg: p.codeRim()}
	if lang != "" && room >= 4 {
		name := "file." + lang
		if lexer != nil {
			for _, pattern := range lexer.Config().Filenames {
				if ext, ok := strings.CutPrefix(pattern, "*."); ok && !strings.ContainsAny(ext, "*?[") {
					name = "file." + ext
					break
				}
			}
		}
		label := lang
		if icon, _ := p.tokens.FileIcon(name); icon != "" && rendering.VisibleWidth(icon)+rendering.VisibleWidth(lang)+4 <= room {
			label = ui.IconText(icon, lang)
		}
		label = rendering.TruncateVisual(label, room-3, "…")
		if p.tokens.Lines() {
			cells = decor(cells, "─ ", rule)
		}
		cells = decor(cells, label+" ", style{fg: p.muted, bg: p.codeRim()})
		room = max(0, width-cellsWidth(cells))
	}
	return decor(cells, strings.Repeat(p.codeRule(), room), rule)
}

// lineStart returns the start of the line that holds offset.
func lineStart(src string, offset int) int {
	return strings.LastIndexByte(src[:min(offset, len(src))], '\n') + 1
}

// mathBlock lays out display math between $$ lines: its drawing, or its
// source and its drawing while the caret is inside.
func (c *layoutCtx) mathBlock(n *mdsyntax.Node, first, cont []vcell, out *[]row) {
	active := c.editingDrawing(n)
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
	if n.Kind == mdsyntax.InlineMath {
		text = n.Literal
	}
	if strings.TrimSpace(text) == "" {
		return false
	}
	room := min(255, max(1, c.width-max(cellsWidth(first), cellsWidth(cont))))
	req := pictureRequest{kind: kindMermaid, source: text, maxCols: room, maxRows: max(6, c.height*3/4)}
	switch {
	case c.typst && (n.Kind == mdsyntax.MathBlock || n.Kind == mdsyntax.CodeExpr):
		// A Typst block draws from its whole source, dollar signs and
		// hash included.
		req = pictureRequest{kind: kindTypst, source: c.src[n.Start:n.End], preamble: c.preamble + c.numbering, display: true, maxCols: room, maxRows: max(3, c.height*3/4)}
	case lang == "typst":
		req = pictureRequest{kind: kindTypst, source: text, display: true, maxCols: room, maxRows: max(3, c.height*3/4)}
	case isMath(lang):
		req = pictureRequest{kind: kindMath, source: text, display: true, maxCols: room, maxRows: max(3, c.height/2)}
	}
	active := c.editingDrawing(n)
	req = c.at(req, n)
	req.editing = active
	if c.reader != nil && (n.Fenced || n.Kind == mdsyntax.MathBlock) {
		// An appended line can still change this block until its closing fence.
		req.head = n.Start + 1
		req.editing = n.Closer.Len() == 0
	}
	got := c.picture(req)
	stop := n.Start
	if len(n.Lines) > 0 {
		stop = n.Lines[0].Start
	}
	start := len(*out)
	if c.reader == nil && req.kind == kindMermaid && !active && (got.waiting() && c.graphics || got.picture != nil) {
		c.noteRow("Mermaid · Edit source", first, cont, style{fg: pal.accent2, attr: cell.AttrBold}, stop, out)
		first = cont
	}
	switch {
	case got.picture != nil:
		c.pictureRows(got.picture, first, cont, false, stop, out)
	case got.text != nil:
		left := max(0, (room-mathWidth(got.text))/2)
		for _, line := range got.text {
			prefix := pad(append([]vcell(nil), first...), left, cell.NoColor)
			c.noteRow(line, prefix, cont, style{fg: pal.accent}, stop, out)
			first = cont
		}
	case got.err != "":
		c.noteRow(got.err, first, cont, style{fg: pal.danger}, stop, out)
		return false
	case got.late, got.pending && req.written(c.graphics):
		return false
	case got.pending:
		// A flow directive usually resolves to editable source with no
		// picture. Keep that source in place while the compiler checks it;
		// a shadowed name or a show rule can still return a real drawing.
		if c.typst && n.Kind == mdsyntax.CodeExpr && len(n.Lines) == 1 {
			switch c.src[n.Info.Start:n.Info.End] {
			case "v", "h", "colbreak", "pagebreak":
				return false
			}
		}
		c.pictureRows(waitingPicture(req.kind, text, room, req.maxRows), first, cont, true, stop, out)
	default:
		return false
	}
	// All pointer rows enter the source, but only one keyboard stop enters
	// a collapsed drawing. The expanded source already owns its own stops.
	if !active {
		start++
	}
	for i := start; i < len(*out); i++ {
		(*out)[i].stops = false
	}
	return true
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
