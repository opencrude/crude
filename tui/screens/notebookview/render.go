package notebookview

import (
	"strings"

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
)

// paintRow is one painted row of a cell. x is a column of the content area.
type paintRow struct {
	line  chatprojection.PaintLine
	x     int
	bg    ui.SemanticColor
	bgSet bool
	note  bool // control or status text, not part of the output
	// scene is set on the rows that an embedded 3D figure covers.
	scene    *figureRow
	sceneRow int
}

// renderKey is what a cell's rows depend on.
type renderKey struct {
	srcVer, outVer   uint64
	editorRev        uint64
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
	// inputRow is the row of the stdin prompt; -1 when there is none.
	inputRow int
	// pending reports a picture or a 3D figure that is still prepared.
	pending  bool
	mediaGen uint64
	// found are the matches of query foundGen on the rendered rows (marks).
	found    []rowMark
	foundGen uint64
}

// valid reports that r shows the cell as key describes it.
func (r *cellRender) valid(key renderKey, mediaGen uint64) bool {
	return r != nil && r.key == key && (!r.pending || r.mediaGen == mediaGen)
}

// outRender is the rows of one output.
type outRender struct {
	ver              uint64
	width, sceneRows int
	themeGen, picGen uint64
	mediaGen         uint64
	rows             []paintRow
	pending          bool
	progress         mediaProgress
}

// srcRender is the source rows of a cell.
type srcRender struct {
	progress  mediaProgress
	editorRev uint64
	editing   bool
	srcVer    uint64
	width     int
	themeGen  uint64
	typ       nbformat.CellType
	markdown  bool
	numbers   bool
	hidden    bool
	rows      []paintRow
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
		clear(s.find.cells)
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
			delete(s.find.cells, c)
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
		key.editorRev = s.editor.doc.Revision()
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
	r := &cellRender{key: key, inputRow: -1, mediaGen: s.mediaGen}
	if c.Type == nbformat.CellMarkdown && !key.editing && !key.inputHidden {
		r.rows = append(r.rows, s.sourceRows(c, m, true, key)...)
		r.pending = m.src.pending
	} else {
		src := s.sourceRows(c, m, false, key)
		r.srcRows = len(src)
		r.rows = append(r.rows, src...)
	}
	if c.Type == nbformat.CellCode {
		s.renderOutputs(c, m, r)
	}
	m.render = r
	return r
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
		rows = append(rows, paintRow{line: textLine(line, ui.ColorMuted), note: true})
	}
	return rows
}

func (s *Screen) renderOutputs(c *nbformat.Cell, m *cellMeta, r *cellRender) {
	w := s.contentW
	if r.key.stale {
		r.rows = append(r.rows, noteRows("These outputs are from an older version of the cell.", w)...)
	}
	if len(c.Outputs) > 0 && r.key.collapsed {
		label := "1 output is hidden. " + s.showHint("O")
		if n := len(c.Outputs); n != 1 {
			label = itoa(n) + " outputs are hidden. " + s.showHint("O")
		}
		r.rows = append(r.rows, noteRows(label, w)...)
	} else {
		outs := make(map[*nbformat.Output]*outRender, len(c.Outputs))
		for _, o := range c.Outputs {
			or := s.renderOutput(o, m.outs[o], r.key.sceneRows)
			outs[o] = or
			r.pending = r.pending || or.pending
			r.rows = append(r.rows, or.rows...)
		}
		m.outs = outs
	}
	if r.key.inputSet {
		label := strings.Join(strings.Fields(r.key.input), " ")
		if label == "" {
			label = "Kernel input"
		}
		r.rows = append(r.rows, paintRow{line: textLine(rendering.TruncateVisual(label, w, "…"), ui.ColorAccent)})
		r.inputRow = len(r.rows)
		for range s.inputRows() {
			r.rows = append(r.rows, paintRow{line: blankLine()})
		}
	}
}

// renderOutput returns the rows of one output, from the cache when nothing
// changed.
func (s *Screen) renderOutput(o *nbformat.Output, old *outRender, sceneRows int) *outRender {
	ver := s.outVer[o]
	same := old != nil && old.ver == ver && old.width == s.contentW && old.sceneRows == sceneRows &&
		old.themeGen == s.themeGen && old.picGen == s.picGen
	if same && (!old.pending || old.mediaGen == s.mediaGen) {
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
		// An exception can contain thousands of diagnostics. Give the
		// traceback its own window so the message cannot displace it.
		head, hidden := outputWindow(errorTitle(o.EName, o.EValue), false)
		text := outputLines(head)
		lines := make([]chatprojection.PaintLine, len(text))
		for i, line := range text {
			lines[i] = textLine(line, ui.ColorError)
			lines[i].Spans[0].Attr = cell.AttrBold
		}
		r.rows = wrapOutput(lines, w, false, hidden)
		if len(o.Traceback) > 0 {
			r.rows = append(r.rows, s.ansiRows(strings.Join(o.Traceback, "\n"), w, false)...)
		}
	case nbformat.OutputDisplayData, nbformat.OutputExecuteResult:
		pics := cellMedia{s: s}
		if same {
			pics.mediaProgress = old.progress
		}
		r.rows, r.pending = pics.bundleRows(o, w, sceneRows)
		if r.pending {
			r.progress = pics.mediaProgress
		}
	default:
		r.rows = noteRows("This output has a type that Crude cannot show.", w)
	}
	return r
}

func errorTitle(name, value string) string {
	if value == "" {
		return nbformat.StripANSI(name)
	}
	return nbformat.StripANSI(name + ": " + value)
}

// ansiRows wraps text that may hold ANSI colors. tail keeps the end of a
// long text; otherwise the start.
func (s *Screen) ansiRows(text string, width int, tail bool) []paintRow {
	text, hidden := outputWindow(text, tail)
	return s.outputRows(text, width, tail, hidden)
}

// outputWindow selects physical lines before making a slice per line.
func outputWindow(text string, tail bool) (string, int) {
	text = strings.TrimSuffix(text, "\n")
	hidden := strings.Count(text, "\n") + 1 - maxOutputLines
	if hidden <= 0 {
		return text, 0
	}
	rest := text
	for range maxOutputLines {
		if tail {
			rest = rest[:strings.LastIndexByte(rest, '\n')]
		} else {
			_, rest, _ = strings.Cut(rest, "\n")
		}
	}
	if tail {
		return text[len(rest)+1:], hidden
	}
	return text[:len(text)-len(rest)-1], hidden
}

func outputLines(text string) []string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if strings.IndexByte(line, '\t') >= 0 {
			lines[i] = expandTabs(line)
		}
	}
	return lines
}

func (s *Screen) outputRows(text string, width int, tail bool, hidden int) []paintRow {
	return wrapOutput(chatprojection.BridgeAnsiLines(outputLines(text), s.tokens), width, tail, hidden)
}

func wrapOutput(lines []chatprojection.PaintLine, width int, tail bool, hidden int) []paintRow {
	pls, cut := chatprojection.ReflowReaderWindow(sourcedLines(lines), max(1, width), maxOutputRows, tail)
	rows := make([]paintRow, 0, len(pls)+1)
	note := ""
	switch {
	case hidden > 0 && tail:
		note = count(hidden, "earlier line") + " " + isAre(hidden) + " hidden."
	case hidden > 0:
		note = count(hidden, "more line") + " " + isAre(hidden) + " hidden."
	case cut:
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

// sourcedLines gives each run of text its place in the output, so that a copy
// of wrapped rows has the line breaks of the output and no others.
func sourcedLines(lines []chatprojection.PaintLine) []chatprojection.PaintLine {
	source := &rendering.CopyText{}
	var text strings.Builder
	for i := range lines {
		if i > 0 {
			text.WriteByte('\n')
		}
		for j := range lines[i].Spans {
			span := &lines[i].Spans[j]
			start := text.Len()
			text.WriteString(span.Text)
			span.Copy = rendering.CopyRange{Text: source, Start: start, End: text.Len()}
		}
	}
	source.Value = text.String()
	return lines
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
func (s *Screen) sourceRows(c *nbformat.Cell, m *cellMeta, markdown bool, key renderKey) []paintRow {
	w := s.srcWidth()
	if markdown {
		w = max(1, s.contentW)
	}
	numbers := !markdown && s.lineNumbers && c.Type == nbformat.CellCode
	hidden := !markdown && s.inputHiddenFor(c)
	sr := m.src
	same := sr != nil && sr.srcVer == m.srcVer && sr.width == w && sr.themeGen == s.themeGen &&
		sr.editing == key.editing && sr.editorRev == key.editorRev && sr.typ == c.Type && sr.markdown == markdown && sr.numbers == numbers && sr.hidden == hidden
	if same && (!sr.pending || sr.mediaGen == s.mediaGen) {
		return sr.rows
	}
	var rows []paintRow
	pending := false
	var progress mediaProgress
	src := c.Source()
	switch {
	case hidden:
		rows = s.hiddenInputRows(src, w)
	case markdown:
		if strings.TrimSpace(src) == "" {
			hint := "Empty Markdown cell. Press Enter to edit it."
			if s.phone {
				hint = "Empty Markdown cell. Tap twice to edit it."
			}
			rows = noteRows(hint, w)
		} else {
			pics := &cellMedia{s: s, cell: c}
			if same {
				pics.mediaProgress = sr.progress
			}
			rows = s.markdownRows(src, w, pics)
			pending = pics.pending
			if pending {
				progress = pics.mediaProgress
			}
		}
	default:
		view := s.sourceFor(c)
		n := view.doc.InlineRows(w, s.body.H)
		if key.editing {
			n = key.editRows
		}
		rows = make([]paintRow, n)
		for i := range rows {
			rows[i].bg, rows[i].bgSet = ui.ColorSubPaneBg, true
		}
	}
	m.src = &srcRender{progress: progress, editing: key.editing, editorRev: key.editorRev, srcVer: m.srcVer, width: w, themeGen: s.themeGen, typ: c.Type, markdown: markdown,
		numbers: numbers, hidden: hidden, rows: rows, pending: pending, mediaGen: s.mediaGen}
	return rows
}

func truncate(text string, width int) string {
	return rendering.TruncateVisual(text, max(1, width), "…")
}
