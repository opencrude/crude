package notebookview

import (
	"strings"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"

	"crude/text/nbformat"
	"crude/tui/cell"
	"crude/tui/chatprojection"
	"crude/tui/rendering"
	"crude/tui/ui"
)

// Output limits. Longer outputs show their end (streams) or start (other
// outputs) and a line that counts the hidden lines.
const (
	maxOutputLines = 500
	maxOutputRows  = 1000
	// maxHighlight is the largest cell source that gets syntax colors.
	maxHighlight = 256 << 10
)

// paintRow is one painted row of a cell. x is a column of the content area.
type paintRow struct {
	line  chatprojection.PaintLine
	x     int
	bg    ui.SemanticColor
	bgSet bool
	// scene is set on the rows that an embedded 3D figure covers.
	scene    *sceneSlotView
	sceneRow int
}

// renderKey is what a cell's rows depend on.
type renderKey struct {
	srcVer, outVer   uint64
	width            int
	editRows         int
	sceneRows        int
	themeGen, picGen uint64
	typ              nbformat.CellType
	editing          bool
	collapsed        bool
	stale            bool
	input            string // the stdin prompt shown under the cell
	inputSet         bool
	numbers          bool // code lines show their numbers
	inputHidden      bool // the source shows as one line
}

// cellRender is the rows of one cell at one width.
type cellRender struct {
	key  renderKey
	rows []paintRow
	// srcRows is the number of source rows from row 0. They sit in a box.
	srcRows int
	// outLabel is the first row of an execute_result output, which gets
	// the "Out [n]:" label; -1 when there is none.
	outLabel int
	outCount *int
	// inputRow is the row of the stdin prompt; -1 when there is none.
	inputRow int
	// pending reports a picture or a 3D figure that is still prepared.
	pending  bool
	mediaGen uint64
	slots    []*sceneSlotView
}

// live reports that every embedded 3D figure of the cell is open.
func (r *cellRender) live() bool {
	for _, slot := range r.slots {
		if slot.closed {
			return false
		}
	}
	return true
}

// valid reports that r shows the cell as key describes it.
func (r *cellRender) valid(key renderKey, mediaGen uint64) bool {
	return r != nil && r.key == key && (!r.pending || r.mediaGen == mediaGen) && r.live()
}

// outRender is the rows of one output.
type outRender struct {
	ver              uint64
	width, sceneRows int
	themeGen, picGen uint64
	mediaGen         uint64
	rows             []paintRow
	pending          bool
	result           bool
	slot             *sceneSlotView
}

// live reports that the output's embedded 3D figure, if any, is open.
func (r *outRender) live() bool { return r.slot == nil || !r.slot.closed }

// srcRender is the source rows of a cell.
type srcRender struct {
	srcVer   uint64
	width    int
	themeGen uint64
	typ      nbformat.CellType
	markdown bool
	numbers  bool
	hidden   bool
	rows     []paintRow
	// pending reports a picture that a worker still draws; mediaGen is the
	// count of finished pictures when the rows were made.
	pending  bool
	mediaGen uint64
}

// cellMeta is the screen's cache for one cell.
type cellMeta struct {
	srcVer, outVer uint64
	render         *cellRender
	src            *srcRender
	outs           map[*nbformat.Output]*outRender
	// est is the estimated height for estKey.
	est    int
	estKey renderKey
	estOK  bool
}

func (s *Screen) metaFor(c *nbformat.Cell) *cellMeta {
	m := s.meta[c]
	if m == nil {
		m = &cellMeta{}
		s.meta[c] = m
	}
	return m
}

// invalidateRenders drops every cached row, for a new theme or new
// pictures.
func (s *Screen) invalidateRenders() {
	for _, m := range s.meta {
		m.render, m.src, m.outs, m.estOK = nil, nil, nil, false
	}
	s.dirty = true
}

// pruneMeta forgets the caches of cells and outputs that left the notebook.
func (s *Screen) pruneMeta() {
	if s.nb == nil {
		clear(s.meta)
		clear(s.outVer)
		return
	}
	if len(s.meta) <= 2*len(s.nb.Cells)+32 && len(s.outVer) < 4096 {
		return
	}
	live := make(map[*nbformat.Cell]bool, len(s.nb.Cells))
	outs := make(map[*nbformat.Output]bool)
	for _, c := range s.nb.Cells {
		live[c] = true
		for _, o := range c.Outputs {
			outs[o] = true
		}
	}
	for c := range s.meta {
		if !live[c] {
			delete(s.meta, c)
		}
	}
	for o := range s.outVer {
		if !outs[o] {
			delete(s.outVer, o)
		}
	}
}

// keyFor returns the render key of a cell for the current geometry.
func (s *Screen) keyFor(c *nbformat.Cell, m *cellMeta) renderKey {
	key := renderKey{srcVer: m.srcVer, outVer: m.outVer, width: s.contentW, sceneRows: s.sceneRows(),
		themeGen: s.themeGen, picGen: s.picGen, typ: c.Type}
	ckey := c.Key()
	if s.mode == editMode && ckey == s.editKey {
		key.editing = true
		key.editRows = s.editorRows()
	} else {
		key.inputHidden = s.inputHidden[ckey]
	}
	key.numbers = s.lineNumbers && c.Type == nbformat.CellCode
	if c.Type == nbformat.CellCode {
		key.collapsed = s.collapsed[ckey]
		key.stale = s.stale[ckey] && len(c.Outputs) > 0
		if s.input != nil && s.input.cellKey == ckey {
			key.input, key.inputSet = s.input.prompt, true
		}
	}
	return key
}

// sceneRows is the height of an embedded 3D figure.
func (s *Screen) sceneRows() int { return max(6, min(20, s.body.H-2)) }

// srcWidth is the width of source text inside its box.
func (s *Screen) srcWidth() int { return max(1, s.contentW-2) }

// renderCell returns the rows of c, from the cache when nothing changed.
func (s *Screen) renderCell(c *nbformat.Cell) *cellRender {
	m := s.metaFor(c)
	key := s.keyFor(c, m)
	if r := m.render; r.valid(key, s.mediaGen) {
		return r
	}
	r := &cellRender{key: key, outLabel: -1, inputRow: -1, mediaGen: s.mediaGen}
	if c.Type == nbformat.CellMarkdown && !key.editing && !key.inputHidden {
		r.rows = append(r.rows, s.sourceRows(c, m, true)...)
		r.pending = m.src.pending
	} else {
		src := s.sourceRows(c, m, false)
		if key.editing {
			src = fitRows(src, key.editRows)
		}
		r.srcRows = len(src)
		r.rows = append(r.rows, src...)
	}
	if c.Type == nbformat.CellCode {
		s.renderOutputs(c, m, r)
	}
	m.render = r
	return r
}

// fitRows pads or cuts source rows to n rows.
func fitRows(rows []paintRow, n int) []paintRow {
	if len(rows) > n {
		return rows[:n]
	}
	for len(rows) < n {
		rows = append(rows, paintRow{line: blankLine(), x: 1, bg: ui.ColorSubPaneBg, bgSet: true})
	}
	return rows
}

func blankLine() chatprojection.PaintLine {
	return chatprojection.PaintLine{Spans: []chatprojection.RowSpan{{Text: "", Role: ui.ColorFg}}}
}

// textLine is a row of one text run.
func textLine(text string, role ui.SemanticColor) chatprojection.PaintLine {
	return chatprojection.PaintLine{Spans: []chatprojection.RowSpan{{Text: text, Role: role}}}
}

// noteRows wraps a muted note.
func noteRows(text string, width int) []paintRow {
	var rows []paintRow
	for _, line := range rendering.WrapText(text, max(1, width)) {
		rows = append(rows, paintRow{line: textLine(line, ui.ColorMuted)})
	}
	return rows
}

func (s *Screen) renderOutputs(c *nbformat.Cell, m *cellMeta, r *cellRender) {
	w := s.contentW
	if r.key.stale {
		r.rows = append(r.rows, noteRows("These outputs are from an older version of the cell.", w)...)
	}
	if len(c.Outputs) > 0 && r.key.collapsed {
		label := "1 output is hidden. Press O to show it."
		if n := len(c.Outputs); n != 1 {
			label = itoa(n) + " outputs are hidden. Press O to show them."
		}
		r.rows = append(r.rows, noteRows(label, w)...)
	} else {
		outs := make(map[*nbformat.Output]*outRender, len(c.Outputs))
		for _, o := range c.Outputs {
			or := s.renderOutput(o, m.outs[o], r.key.sceneRows)
			outs[o] = or
			if or.result && r.outLabel < 0 {
				r.outLabel = len(r.rows)
				r.outCount = o.ExecutionCount
			}
			r.pending = r.pending || or.pending
			if or.slot != nil {
				r.slots = append(r.slots, or.slot)
			}
			r.rows = append(r.rows, or.rows...)
		}
		m.outs = outs
	}
	if r.key.inputSet {
		r.inputRow = len(r.rows)
		r.rows = append(r.rows, paintRow{line: blankLine()})
	}
}

// renderOutput returns the rows of one output, from the cache when nothing
// changed.
func (s *Screen) renderOutput(o *nbformat.Output, old *outRender, sceneRows int) *outRender {
	ver := s.outVer[o]
	if old != nil && old.ver == ver && old.width == s.contentW && old.sceneRows == sceneRows &&
		old.themeGen == s.themeGen && old.picGen == s.picGen && (!old.pending || old.mediaGen == s.mediaGen) && old.live() {
		return old
	}
	r := &outRender{ver: ver, width: s.contentW, sceneRows: sceneRows, themeGen: s.themeGen, picGen: s.picGen,
		mediaGen: s.mediaGen}
	w := s.contentW
	switch o.Type {
	case nbformat.OutputStream:
		text := nbformat.ResolveCarriageReturns(o.Text)
		r.rows = s.ansiRows(text, w, true)
		if o.Name == "stderr" {
			for i := range r.rows {
				r.rows[i].bg, r.rows[i].bgSet = ui.ColorDiffDeletionBg, true
			}
		}
	case nbformat.OutputError:
		head := o.EName
		if o.EValue != "" {
			head += ": " + o.EValue
		}
		for _, line := range rendering.WrapText(head, max(1, w)) {
			r.rows = append(r.rows, paintRow{line: chatprojection.PaintLine{Spans: []chatprojection.RowSpan{
				{Text: line, Role: ui.ColorError, Attr: cell.AttrBold}}}})
		}
		if len(o.Traceback) > 0 {
			r.rows = append(r.rows, s.ansiRows(strings.Join(o.Traceback, "\n"), w, false)...)
		}
	case nbformat.OutputDisplayData, nbformat.OutputExecuteResult:
		r.result = o.Type == nbformat.OutputExecuteResult
		s.lastSlot = nil
		r.rows, r.pending = s.bundleRows(o, w, sceneRows)
		r.slot, s.lastSlot = s.lastSlot, nil
	default:
		r.rows = noteRows("This output has a type that Crude cannot show.", w)
	}
	return r
}

// ansiRows wraps text that may hold ANSI colors. tail keeps the end of a
// long text; otherwise the start.
func (s *Screen) ansiRows(text string, width int, tail bool) []paintRow {
	text = strings.TrimSuffix(text, "\n")
	lines := strings.Split(text, "\n")
	hidden := 0
	if len(lines) > maxOutputLines {
		hidden = len(lines) - maxOutputLines
		if tail {
			lines = lines[hidden:]
		} else {
			lines = lines[:maxOutputLines]
		}
	}
	for i, line := range lines {
		if strings.IndexByte(line, '\t') >= 0 {
			lines[i] = expandTabs(line)
		}
	}
	pls := chatprojection.ReflowReaderRows(chatprojection.BridgeAnsiLines(lines, s.tokens), max(1, width))
	if len(pls) > maxOutputRows {
		cut := len(pls) - maxOutputRows
		if tail {
			pls = pls[cut:]
		} else {
			pls = pls[:maxOutputRows]
		}
		if hidden == 0 {
			hidden = -cut
		}
	}
	rows := make([]paintRow, 0, len(pls)+1)
	note := ""
	switch {
	case hidden > 0 && tail:
		note = count(hidden, "earlier line") + " " + isAre(hidden) + " hidden."
	case hidden > 0:
		note = count(hidden, "more line") + " " + isAre(hidden) + " hidden."
	case hidden < 0:
		note = "Some rows of this output are hidden."
	}
	if note != "" && tail {
		rows = append(rows, noteRows(note, width)...)
	}
	for _, pl := range pls {
		rows = append(rows, paintRow{line: pl})
	}
	if note != "" && !tail {
		rows = append(rows, noteRows(note, width)...)
	}
	return rows
}

func isAre(n int) string {
	if n == 1 {
		return "is"
	}
	return "are"
}

// count writes n and the noun in the right number.
func count(n int, noun string) string {
	if n != 1 {
		noun += "s"
	}
	return itoa(n) + " " + noun
}

// expandTabs replaces tabs with spaces to the next multiple of 8 columns.
func expandTabs(line string) string {
	var b strings.Builder
	col := 0
	inEscape := false
	for _, r := range line {
		switch {
		case inEscape:
			b.WriteRune(r)
			if r >= '@' && r <= '~' && r != '[' {
				inEscape = false
			}
			continue
		case r == 0x1b:
			inEscape = true
			b.WriteRune(r)
			continue
		case r == '\t':
			n := 8 - col%8
			b.WriteString(strings.Repeat(" ", n))
			col += n
			continue
		}
		b.WriteRune(r)
		col++
	}
	return b.String()
}

// sourceRows returns the source rows of a cell: rendered Markdown, or the
// source text in its box.
func (s *Screen) sourceRows(c *nbformat.Cell, m *cellMeta, markdown bool) []paintRow {
	w := s.srcWidth()
	if markdown {
		w = max(1, s.contentW)
	}
	numbers := !markdown && s.lineNumbers && c.Type == nbformat.CellCode
	hidden := !markdown && s.inputHiddenFor(c)
	if sr := m.src; sr != nil && sr.srcVer == m.srcVer && sr.width == w && sr.themeGen == s.themeGen &&
		sr.typ == c.Type && sr.markdown == markdown && sr.numbers == numbers && sr.hidden == hidden &&
		(!sr.pending || sr.mediaGen == s.mediaGen) {
		return sr.rows
	}
	var rows []paintRow
	pending := false
	src := c.Source()
	switch {
	case hidden:
		rows = s.hiddenInputRows(src, w)
	case markdown:
		if strings.TrimSpace(src) == "" {
			rows = noteRows("Empty Markdown cell. Press Enter to edit it.", w)
		} else {
			pics := &notebookPictures{s: s, cell: c}
			rows = s.markdownRows(src, w, pics)
			pending = pics.pending
		}
	default:
		rows = s.codeRows(src, c.Type, w, numbers)
	}
	m.src = &srcRender{srcVer: m.srcVer, width: w, themeGen: s.themeGen, typ: c.Type, markdown: markdown,
		numbers: numbers, hidden: hidden, rows: rows, pending: pending, mediaGen: s.mediaGen}
	return rows
}

// markdown returns the Markdown renderer for width.
func (s *Screen) markdown(width int) *rendering.MarkdownRenderer {
	if s.md == nil || s.mdWidth != width {
		s.md, s.mdWidth = rendering.MakeMdRenderer(width, s.th), width
	}
	return s.md
}

// codeRows wraps source text in its box, with syntax colors for code and
// Markdown cells. numbers puts the line number before each source line.
func (s *Screen) codeRows(src string, typ nbformat.CellType, width int, numbers bool) []paintRow {
	lines := strings.Split(src, "\n")
	var spans [][]chatprojection.RowSpan
	if len(src) <= maxHighlight {
		switch typ {
		case nbformat.CellCode:
			spans = s.highlight(s.lexer(), src, len(lines))
		case nbformat.CellMarkdown:
			spans = s.highlight(lexers.Get("markdown"), src, len(lines))
		}
	}
	numW := 0
	if numbers {
		numW = numberWidth(len(lines))
	}
	textW := max(1, width-numW)
	rows := make([]paintRow, 0, len(lines))
	for i, line := range lines {
		if strings.IndexByte(line, '\t') >= 0 {
			line = strings.ReplaceAll(line, "\t", "    ")
		}
		var lineSpans []chatprojection.RowSpan
		if spans != nil && i < len(spans) && spansText(spans[i]) == line {
			lineSpans = spans[i]
		} else {
			role := ui.ColorFg
			if typ == nbformat.CellRaw {
				role = ui.ColorMuted
			}
			lineSpans = []chatprojection.RowSpan{{Text: line, Role: role}}
		}
		parts := rendering.WrapCode(line, textW)
		for k, part := range splitSpans(lineSpans, parts) {
			if numW > 0 {
				part = append([]chatprojection.RowSpan{{Text: lineNumber(i+1, k == 0, numW), Role: ui.ColorMuted}}, part...)
			}
			rows = append(rows, paintRow{line: chatprojection.PaintLine{Spans: part}, x: 1,
				bg: ui.ColorSubPaneBg, bgSet: true})
		}
	}
	return rows
}

func spansText(spans []chatprojection.RowSpan) string {
	if len(spans) == 1 {
		return spans[0].Text
	}
	var b strings.Builder
	for _, sp := range spans {
		b.WriteString(sp.Text)
	}
	return b.String()
}

// splitSpans cuts a line's spans into the rows that WrapCode made of its
// text.
func splitSpans(spans []chatprojection.RowSpan, parts []string) [][]chatprojection.RowSpan {
	if len(parts) <= 1 {
		if len(spans) == 0 {
			spans = []chatprojection.RowSpan{{Text: "", Role: ui.ColorFg}}
		}
		return [][]chatprojection.RowSpan{spans}
	}
	out := make([][]chatprojection.RowSpan, 0, len(parts))
	si, off := 0, 0
	for _, part := range parts {
		need := len(part)
		var row []chatprojection.RowSpan
		for need > 0 && si < len(spans) {
			sp := spans[si]
			rest := len(sp.Text) - off
			take := min(rest, need)
			piece := sp
			piece.Text = sp.Text[off : off+take]
			row = append(row, piece)
			need -= take
			off += take
			if off >= len(sp.Text) {
				si, off = si+1, 0
			}
		}
		if len(row) == 0 {
			row = []chatprojection.RowSpan{{Text: "", Role: ui.ColorFg}}
		}
		out = append(out, row)
	}
	return out
}

// lexer returns the lexer of the notebook's language.
func (s *Screen) lexer() chroma.Lexer {
	language := s.kernel.language
	if language == "" && s.nb != nil {
		language = s.nb.Language()
	}
	if language == "" {
		language = "python"
	}
	if s.lexerName != language || s.lex == nil {
		s.lexerName = language
		s.lex = lexers.Get(language)
		if s.lex == nil {
			s.lex = lexers.Fallback
		}
	}
	return s.lex
}

// highlight colors src line by line.
func (s *Screen) highlight(lexer chroma.Lexer, src string, n int) [][]chatprojection.RowSpan {
	if lexer == nil {
		return nil
	}
	iterator, err := chroma.Coalesce(lexer).Tokenise(nil, src)
	if err != nil {
		return nil
	}
	style := s.chromaStyle()
	out := make([][]chatprojection.RowSpan, n)
	line := 0
	for token := iterator(); token != chroma.EOF; token = iterator() {
		template, ok := s.tokenStyle[token.Type]
		if !ok {
			template = chatprojection.RowSpan{Role: ui.ColorFg}
			if entry := style.Get(token.Type); entry.Colour.IsSet() {
				template.FGColor = rendering.LipglossColorToCell(entry.Colour.String())
				template.FGSet = !template.FGColor.IsDefault()
			}
			s.tokenStyle[token.Type] = template
		}
		for value := token.Value; ; {
			part, rest, broke := strings.Cut(value, "\n")
			if part != "" && line < n {
				span := template
				span.Text = strings.ReplaceAll(part, "\t", "    ")
				out[line] = append(out[line], span)
			}
			if !broke {
				break
			}
			line++
			value = rest
		}
	}
	return out
}

// chromaStyle returns the syntax colors of the theme.
func (s *Screen) chromaStyle() *chroma.Style {
	if s.style == nil || s.styleGen != s.themeGen {
		s.style, s.styleGen = rendering.SourceStyle(s.th), s.themeGen
		s.tokenStyle = map[chroma.TokenType]chatprojection.RowSpan{}
	}
	return s.style
}
