package notebookview

import (
	"slices"
	"sort"
	"strings"

	"crude/text/nbformat"
	"crude/text/textsearch"
	"crude/tui/bidi"
	"crude/tui/cell"
	"crude/tui/chatprojection"
	"crude/tui/editor"
	"crude/tui/rendering"
	"crude/tui/scene3d"
	"crude/tui/surface"
	"crude/tui/ui"
)

// The Find window searches the whole notebook: the source of each cell, then
// the text of its outputs. A match is counted in the text, so cells that no
// layout has rendered yet count too. The editor of a cell marks its own
// matches; rows of rendered text are marked where the text shows
// (cellRender.marks).

// notebookFind is the open search.
type notebookFind struct {
	open    bool
	query   ui.FindQuery
	matcher *textsearch.Matcher
	err     string
	gen     uint64 // counts queries; cached matches belong to one
	cells   map[*nbformat.Cell]*cellMatches
	count   int
	at      matchPlace
	index   int  // of at in the notebook, or -1
	reveal  bool // bring at into view at the next layout
}

// matchPlace is match n of a cell: of its source first, then of its outputs.
type matchPlace struct {
	key string
	n   int
}

// cellMatches is what one cell has for a query.
type cellMatches struct {
	srcVer, outVer, gen uint64
	collapsed           bool
	source              textsearch.Index
	outputs             int
	width               int // width of a wrapped output window
	pending             bool
	mediaGen            uint64
}

func (m *cellMatches) len() int { return m.source.Len() + m.outputs }

var _ ui.FindReplacer = (*Screen)(nil)

// FindTitle names the notebook in the Find window.
func (s *Screen) FindTitle() string {
	if i := strings.LastIndexAny(s.path, `/\`); i >= 0 {
		return s.path[i+1:]
	}
	if s.path == "" {
		return "Notebook"
	}
	return s.path
}

// FindQuery is the last search of this notebook.
func (s *Screen) FindQuery() ui.FindQuery { return s.find.query }

// SelectedText starts a search with the text that is selected in the cell.
func (s *Screen) SelectedText() string {
	if s.mode == editMode && s.editor.doc.HasSelection() {
		return s.editor.doc.SelectedText()
	}
	return ""
}

// SetFind searches for q from the selected cell on. It moves the view, not
// the selected cell.
func (s *Screen) SetFind(q ui.FindQuery) {
	f := &s.find
	same := f.open && f.query.Text == q.Text && f.query.CaseSensitive == q.CaseSensitive && f.query.WholeWord == q.WholeWord && f.query.Regex == q.Regex
	f.query = q
	if same {
		return
	}
	f.open, f.err = true, ""
	f.gen++
	f.cells = map[*nbformat.Cell]*cellMatches{}
	matcher, err := textsearch.Compile(q.Text, textsearch.Options{CaseSensitive: q.CaseSensitive, WholeWord: q.WholeWord, Regex: q.Regex})
	if err != nil {
		f.err = err.Error()
	}
	f.matcher, f.at, f.index = matcher, matchPlace{key: s.selected}, -1
	s.syncFind()
	f.reveal = f.count > 0
	s.dirty = true
}

// CloseFind removes the marks. The text of the search stays for the next one.
func (s *Screen) CloseFind() {
	if !s.find.open {
		return
	}
	s.find = notebookFind{query: s.find.query, gen: s.find.gen, index: -1}
	for _, m := range s.meta {
		if m.render != nil {
			m.render.found = nil
		}
	}
	for _, v := range s.sources {
		v.doc.SetSearchOpen(false)
	}
	s.dirty = true
}

// FindState counts the matches of the notebook as it is now.
func (s *Screen) FindState() ui.FindState {
	s.syncFind()
	return ui.FindState{Count: s.find.count, Current: s.find.index, Error: s.find.err}
}

// syncFind searches the cells that changed and finds the place of the current
// match again. A place that is gone moves on to the next match.
func (s *Screen) syncFind() {
	f := &s.find
	if !f.open {
		return
	}
	f.count, f.index = 0, -1
	if s.nb == nil {
		return
	}
	first, next, reached := matchPlace{}, matchPlace{}, false
	nextIndex := -1
	for _, c := range s.nb.Cells {
		m, key := s.matchesOf(c), c.Key()
		reached = reached || key == f.at.key
		if m.len() == 0 {
			continue
		}
		if f.count == 0 {
			first = matchPlace{key: key}
		}
		switch {
		case key == f.at.key && f.at.n < m.len():
			f.index = f.count + f.at.n
		case reached && key != f.at.key && nextIndex < 0:
			next, nextIndex = matchPlace{key: key}, f.count
		}
		f.count += m.len()
	}
	switch {
	case f.index >= 0 || f.count == 0:
	case nextIndex >= 0:
		f.at, f.index = next, nextIndex
	default:
		f.at, f.index = first, 0
	}
}

// matchesOf returns the matches of c, from the last search when neither the
// cell nor the query changed.
func (s *Screen) matchesOf(c *nbformat.Cell) *cellMatches {
	f, meta := &s.find, s.metaFor(c)
	collapsed := s.collapsed[c.Key()]
	width := max(1, s.contentW)
	m := f.cells[c]
	if m == nil || m.srcVer != meta.srcVer || m.gen != f.gen {
		m = &cellMatches{srcVer: meta.srcVer, gen: f.gen, collapsed: true}
		f.cells[c] = m
		if f.query.Text != "" && f.matcher != nil {
			m.source = f.matcher.Index(c.Source())
		}
	}
	if f.query.Text == "" || f.matcher == nil || c.Type != nbformat.CellCode || collapsed || len(c.Outputs) == 0 {
		m.outputs, m.collapsed = 0, true
		return m
	}
	// Use the very rows that own highlighting once layout has selected
	// the representation. A completed media job replaces this render.
	if r := meta.render; r != nil && r.valid(s.keyFor(c, meta), s.mediaGen) {
		if r.countGen != f.gen {
			r.countGen, r.count = f.gen, r.searchRows(f.matcher, false)
		}
		m.outputs, m.width = r.count, width
		return m
	}
	if m.outVer == meta.outVer && !m.collapsed && (m.width == 0 || m.width == width) && (!m.pending || m.mediaGen == s.mediaGen) {
		return m
	}
	m.outVer, m.collapsed, m.outputs, m.width = meta.outVer, false, 0, 0
	m.pending, m.mediaGen = false, s.mediaGen
	for _, o := range c.Outputs {
		m.countOutput(s, o, width)
	}
	return m
}

// Search only the text the output shows, without rendering offscreen cells.
func (m *cellMatches) countOutput(s *Screen, o *nbformat.Output, width int) {
	matcher := s.find.matcher
	count := func(text string, tail bool) {
		text, _ = outputWindow(text, tail)
		if strings.Contains(text, "\t") {
			text = strings.Join(outputLines(text), "\n")
		}
		text = rendering.StripAnsi(text)
		// Each row after the first consumes at least one source byte.
		// Measure only long outputs that actually contain a match.
		if len(text) >= maxOutputRows {
			if len(matcher.FindAll(text, 1)) == 0 {
				return
			}
			m.width = width
			text = wrappedWindow(text, width, tail)
		}
		for range matcher.Spans(text) {
			m.outputs++
		}
	}
	switch o.Type {
	case nbformat.OutputStream:
		count(nbformat.ResolveCarriageReturns(o.Text), true)
		return
	case nbformat.OutputError:
		count(errorTitle(o.EName, o.EValue), false)
		if len(o.Traceback) > 0 {
			count(strings.Join(o.Traceback, "\n"), false)
		}
		return
	}
	for _, mime := range o.MIMETypes() {
		if mime == scene3d.PlotlyMIME || s.pictures != nil && slices.Contains(attachmentImages, mime) {
			return
		}
	}
	if text, ok := o.DataText(mimeMarkdown); ok {
		// Markdown uses the document reader, not the ANSI output window.
		for range matcher.Spans(rendering.StripAnsi(text)) {
			m.outputs++
		}
		return
	}
	plain, hasPlain := o.DataText(mimePlain)
	if html, ok := o.DataText(mimeHTML); ok {
		pics := cellMedia{s: s, textOnly: true}
		rows, pending, use := pics.htmlBundleRows(html, width, hasPlain)
		m.width, m.pending = width, m.pending || pending
		if use {
			preview := cellRender{rows: rows, inputRow: -1}
			m.outputs += preview.searchRows(matcher, false)
			return
		}
	}
	if text, _, ok := o.Data.JSONPreview(mimeJSON, maxOutputLines); ok {
		count(text, false)
	} else if hasPlain {
		count(plain, false)
	}
}

// wrappedWindow selects the source range of ReflowReaderWindow. Use the same
// wrap ranges without building paint spans or inserting soft line breaks.
func wrappedWindow(text string, width int, tail bool) string {
	lines := strings.Split(text, "\n")
	remaining, offset := maxOutputRows, 0
	for i := range lines {
		line := lines[i]
		if tail {
			line = lines[len(lines)-1-i]
		}
		ranges, _ := rendering.WordWrapWindow(line, width, remaining, tail)
		remaining -= len(ranges)
		if remaining == 0 {
			if tail {
				return text[len(text)-offset-len(line)+ranges[0].Start:]
			}
			return text[:offset+ranges[len(ranges)-1].End]
		}
		offset += len(line) + 1
	}
	return text
}

// StepFind goes to the next or previous match, selects its cell and wraps at
// the ends of the notebook.
func (s *Screen) StepFind(forward bool) {
	s.syncFind()
	f := &s.find
	if f.count == 0 {
		return
	}
	step := 1
	if !forward {
		step = -1
	}
	s.goToMatch((f.index + step + f.count) % f.count)
}

// goToMatch makes match index of the notebook the current one.
func (s *Screen) goToMatch(index int) {
	f := &s.find
	before := 0
	for _, c := range s.nb.Cells {
		m := s.matchesOf(c)
		if index >= before+m.len() {
			before += m.len()
			continue
		}
		key := c.Key()
		f.at, f.index = matchPlace{key: key, n: index - before}, index
		if s.mode == editMode && s.editKey != key {
			s.leaveEdit()
		}
		s.selected = key
		s.showSource(c, m)
		f.reveal, s.dirty = true, true
		return
	}
}

// showSource opens a hidden source that has the current match, and puts the
// caret of the open editor on it.
func (s *Screen) showSource(c *nbformat.Cell, m *cellMatches) {
	if s.find.at.n >= m.source.Len() {
		return
	}
	key := c.Key()
	delete(s.inputHidden, key)
	if s.mode == editMode && s.editKey == key {
		s.editor.doc.SetCursorOffset(m.source.At(s.find.at.n).Start)
	}
}

// ReplaceFind replaces the current match, or every match, in the sources of
// the cells. Outputs belong to the kernel and stay. The notebook takes it as
// one change.
func (s *Screen) ReplaceFind(all bool) int {
	s.syncFind()
	f := &s.find
	if f.count == 0 || s.nb == nil {
		return 0
	}
	replaced := 0
	for _, c := range s.nb.Cells {
		key, m := c.Key(), s.matchesOf(c)
		if m.source.Len() == 0 || !all && key != f.at.key {
			continue
		}
		first, count := 0, m.source.Len()
		if !all {
			if f.at.n >= count { // an output: go on to the next source
				s.nextSource()
				return 0
			}
			first, count = f.at.n, 1
		}
		source := c.Source()
		var b strings.Builder
		end := 0
		for i := first; i < first+count; i++ {
			hit := m.source.At(i)
			b.WriteString(source[end:hit.Start])
			b.WriteString(f.matcher.Expand(source, hit, f.query.Replace))
			end = hit.End
		}
		after := b.Len() // in the new text, behind the last replacement
		b.WriteString(source[end:])
		s.setSource(c, b.String())
		replaced += count
		if !all {
			// Replacement text that matches is not replaced again.
			next := s.matchesOf(c).source
			f.at.n = sort.Search(next.Len(), func(i int) bool { return next.At(i).Start >= after })
			break
		}
	}
	s.edited()
	s.syncFind()
	if !all && f.count > 0 {
		if c, _ := s.cellByKey(f.at.key); c != nil && f.at.n >= s.matchesOf(c).source.Len() {
			s.nextSource()
		} else {
			s.goToMatch(f.index)
		}
	}
	return replaced
}

// nextSource goes on from a match in an output to the next match in a source,
// which Replace can change.
func (s *Screen) nextSource() {
	f := &s.find
	for i := 1; i <= f.count; i++ {
		index, before := (f.index+i)%f.count, 0
		for _, c := range s.nb.Cells {
			m := s.matchesOf(c)
			if index < before+m.len() {
				if index-before < m.source.Len() {
					s.goToMatch(index)
					return
				}
				break
			}
			before += m.len()
		}
	}
}

// setSource gives a cell new text from outside its editor. The owner calls
// edited when it has set every cell.
func (s *Screen) setSource(c *nbformat.Cell, text string) {
	if s.mode == editMode && s.editKey == c.Key() {
		s.closeCompletion()
		s.editor.doc.ReplaceDocument(text)
		s.editor.source = text
		s.completeSeq++
	}
	c.SetSource(text)
	s.metaFor(c).srcVer++
}

// syncSourceFind gives the editor of a cell the search, with the current match
// when the cell has it.
func (s *Screen) syncSourceFind(c *nbformat.Cell, doc *editor.Editor) {
	f := &s.find
	if !f.open || f.err != "" {
		doc.SetSearchOpen(false)
		return
	}
	doc.ConfigureSearch(f.query.Text, "", editor.SearchOptions{CaseSensitive: f.query.CaseSensitive, WholeWord: f.query.WholeWord, Regex: f.query.Regex})
	current := -1
	if c.Key() == f.at.key && f.at.n < s.matchesOf(c).source.Len() {
		current = f.at.n
	}
	doc.Search().CurrentIdx = current
}

// A single match can have several painted segments after wrapping.
type rowMark struct{ row, start, end, match int }

// copyRange returns the semantic source covered by this row. Rows without
// source positions can still be searched as individual lines.
func (r paintRow) copyRange() rendering.CopyRange {
	spans := r.line.Spans
	if len(spans) == 0 {
		return rendering.CopyRange{}
	}
	first, last := spans[0].Copy, spans[len(spans)-1].Copy
	if first.Text != last.Text || !first.Valid() || !last.Valid() || last.End < first.Start {
		return rendering.CopyRange{}
	}
	first.End = last.End
	return first
}

// marks projects each hit onto the same source ranges as drag selection.
// A soft wrap must neither split the query nor count a second match.
func (r *cellRender) marks(f *notebookFind) []rowMark {
	if !f.open || f.matcher == nil || f.query.Text == "" || r.key.collapsed {
		return nil
	}
	if r.foundGen == f.gen {
		return r.found
	}
	r.found, r.foundGen = nil, f.gen
	r.countGen, r.count = f.gen, r.searchRows(f.matcher, true)
	return r.found
}

// Counting an offscreen match needs no display columns or highlight storage.
func (r *cellRender) searchRows(matcher *textsearch.Matcher, mark bool) int {
	ordinal := 0
	var scratch [2]bidi.ColumnRange
	for row := r.srcRows; row < len(r.rows); {
		pr := r.rows[row]
		if pr.scene != nil || pr.note || row == r.inputRow {
			row++
			continue
		}
		block := pr.copyRange()
		if block.Text == nil {
			plain := pr.line.PlainText()
			for hit := range matcher.Spans(plain) {
				if !mark {
					ordinal++
					continue
				}
				start := pr.x + rendering.VisibleWidth(plain[:hit.Start])
				end := pr.x + rendering.VisibleWidth(plain[:hit.End])
				r.found = append(r.found, rowMark{row, start, max(start+1, end), ordinal})
				ordinal++
			}
			row++
			continue
		}
		next := row + 1
		for ; next < len(r.rows); next++ {
			part := r.rows[next].copyRange()
			if part.Text != block.Text || part.Start < block.End {
				break
			}
			block.End = part.End
		}
		for hit := range matcher.Spans(block.Text.Value[block.Start:block.End]) {
			if !mark {
				ordinal++
				continue
			}
			selection := rendering.CopyRange{Text: block.Text, Start: block.Start + hit.Start, End: block.Start + hit.End}
			for row < next && r.rows[row].copyRange().End <= selection.Start {
				row++
			}
			for i := row; i < next && r.rows[i].copyRange().Start < selection.End; i++ {
				line := r.rows[i]
				for _, span := range chatprojection.SourceSelectionRanges(scratch[:0], line.line, selection) {
					r.found = append(r.found, rowMark{i, line.x + span.Start, line.x + span.End, ordinal})
				}
			}
			ordinal++
		}
		row = next
	}
	return ordinal
}

// currentMark is the index of the current match in the marks of a cell, or -1.
// Rendered text can have fewer matches than its source, which has the markup
// too: the last mark then stands for the rest.
func (s *Screen) currentMark(c *nbformat.Cell, r *cellRender) int {
	f := &s.find
	if !f.open || c.Key() != f.at.key || f.index < 0 {
		return -1
	}
	n := f.at.n
	if r.srcRows > 0 { // the editor marks the source
		n -= s.matchesOf(c).source.Len()
	}
	marks := r.marks(f)
	if n < 0 || len(marks) == 0 {
		return -1
	}
	return min(n, marks[len(marks)-1].match)
}

// matchRow is the row of the current match in its rendered cell.
func (s *Screen) matchRow(c *nbformat.Cell, r *cellRender) int {
	if i := s.currentMark(c, r); i >= 0 {
		return r.found[sort.Search(len(r.found), func(j int) bool { return r.found[j].match >= i })].row
	}
	m := s.matchesOf(c)
	if r.srcRows == 0 || s.find.at.n >= m.source.Len() || r.key.inputHidden {
		return 0
	}
	doc := s.sourceFor(c).doc
	doc.InlineRows(s.srcWidth(), s.body.H)
	return min(r.srcRows-1, doc.InlineRowAt(m.source.At(s.find.at.n).Start))
}

// revealMatch scrolls the current match into the middle part of the body when
// it is not in view.
func (s *Screen) revealMatch() {
	if !s.find.reveal {
		return
	}
	s.find.reveal = false
	c, i := s.cellByKey(s.find.at.key)
	if c == nil || s.find.index < 0 {
		return
	}
	row := s.matchRow(c, s.renderCell(c))
	total := s.measureBoxes()
	off, line := s.offset(total), s.boxes[i].top+row
	if line < off+1 || line >= off+s.body.H-1 {
		s.setOffset(max(0, min(line-s.body.H/3, total-s.body.H)))
	}
}

// paintMarks fills the matches of a cell that are in view.
func (s *Screen) paintMarks(buf *surface.CellBuffer, ox, oy int, c *nbformat.Cell, vc visibleCell) {
	marks := vc.render.marks(&s.find)
	if len(marks) == 0 {
		return
	}
	current := s.currentMark(c, vc.render)
	first := sort.Search(len(marks), func(i int) bool { return vc.y+marks[i].row >= 0 })
	for _, mark := range marks[first:] {
		y := vc.y + mark.row
		if y >= s.body.H {
			break
		}
		fill := s.tokens.FindMatchFill(mark.match == current)
		ink := cell.ContrastInk(fill)
		for col := mark.start; col < min(mark.end, s.contentW); col++ {
			x := ox + s.contentX + col
			under := buf.Get(x, oy+s.body.Y+y)
			under.FG, under.BG = ink, fill
			under.Attr &^= cell.AttrDim | cell.AttrReverse
			buf.Set(x, oy+s.body.Y+y, under)
		}
	}
}
