package notebookview

import (
	"slices"
	"strings"

	"crude/text/nbformat"
	"crude/text/textsearch"
	"crude/tui/cell"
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
	source              []textsearch.Match
	outputs             int
}

func (m *cellMatches) len() int { return len(m.source) + m.outputs }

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
	if m := f.cells[c]; m != nil && m.srcVer == meta.srcVer && m.outVer == meta.outVer && m.gen == f.gen && m.collapsed == collapsed {
		return m
	}
	m := &cellMatches{srcVer: meta.srcVer, outVer: meta.outVer, gen: f.gen, collapsed: collapsed}
	if f.query.Text != "" && f.matcher != nil {
		m.source = f.matcher.FindAll(c.Source(), 0)
		if c.Type == nbformat.CellCode && !collapsed {
			for _, o := range c.Outputs {
				m.outputs += len(f.matcher.FindAll(shownText(o), 0))
			}
		}
	}
	f.cells[c] = m
	return m
}

// shownText is the text that an output shows (renderOutput): what is hidden,
// or shows as a picture, cannot be found.
func shownText(o *nbformat.Output) string {
	switch o.Type {
	case nbformat.OutputStream:
		return cutLines(rendering.StripAnsi(nbformat.ResolveCarriageReturns(o.Text)), true)
	case nbformat.OutputError:
		head := o.EName
		if o.EValue != "" {
			head += ": " + o.EValue
		}
		return head + "\n" + cutLines(rendering.StripAnsi(strings.Join(o.Traceback, "\n")), false)
	}
	for _, mime := range o.MIMETypes() {
		if mime == scene3d.PlotlyMIME || slices.Contains(attachmentImages, mime) {
			return ""
		}
	}
	for _, mime := range []string{mimeMarkdown, mimePlain} {
		if text, ok := o.DataText(mime); ok {
			return cutLines(rendering.StripAnsi(text), false)
		}
	}
	return ""
}

// cutLines keeps the lines that ansiRows shows.
func cutLines(text string, tail bool) string {
	text = strings.TrimSuffix(text, "\n")
	if strings.Count(text, "\n") < maxOutputLines {
		return text
	}
	lines := strings.Split(text, "\n")
	if tail {
		return strings.Join(lines[len(lines)-maxOutputLines:], "\n")
	}
	return strings.Join(lines[:maxOutputLines], "\n")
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
	if s.find.at.n >= len(m.source) {
		return
	}
	key := c.Key()
	delete(s.inputHidden, key)
	if s.mode == editMode && s.editKey == key {
		s.editor.doc.SetCursorOffset(m.source[s.find.at.n].Start)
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
		if len(m.source) == 0 || !all && key != f.at.key {
			continue
		}
		hits := m.source
		if !all {
			if f.at.n >= len(hits) { // an output: go on to the next source
				s.nextSource()
				return 0
			}
			hits = hits[f.at.n : f.at.n+1]
		}
		source := c.Source()
		var b strings.Builder
		end := 0
		for _, hit := range hits {
			b.WriteString(source[end:hit.Start])
			b.WriteString(f.matcher.Expand(source, hit, f.query.Replace))
			end = hit.End
		}
		after := b.Len() // in the new text, behind the last replacement
		b.WriteString(source[end:])
		s.setSource(c, b.String())
		replaced += len(hits)
		if !all {
			// Replacement text that matches is not replaced again.
			next := s.matchesOf(c).source
			f.at.n = len(next)
			if i := slices.IndexFunc(next, func(hit textsearch.Match) bool { return hit.Start >= after }); i >= 0 {
				f.at.n = i
			}
			break
		}
	}
	s.edited()
	s.syncFind()
	if !all && f.count > 0 {
		if c, _ := s.cellByKey(f.at.key); c != nil && f.at.n >= len(s.matchesOf(c).source) {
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
				if index-before < len(m.source) {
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
	if c.Key() == f.at.key && f.at.n < len(s.matchesOf(c).source) {
		current = f.at.n
	}
	doc.Search().CurrentIdx = current
}

// rowMark is a match on a row of rendered text, in columns of the row.
type rowMark struct{ row, start, end int }

// marks finds the matches on the rows of rendered text: Markdown, or the
// outputs of a code cell. A match that wraps to the next row has no mark.
func (r *cellRender) marks(f *notebookFind) []rowMark {
	if !f.open || f.matcher == nil || f.query.Text == "" {
		return nil
	}
	if r.foundGen == f.gen {
		return r.found
	}
	r.found, r.foundGen = nil, f.gen
	first := r.srcRows
	switch { // rows that say something about the outputs
	case r.key.collapsed:
		return nil
	case r.key.stale:
		first++
	}
	for row := first; row < len(r.rows); row++ {
		pr := r.rows[row]
		if pr.scene != nil || row == r.inputRow {
			continue
		}
		plain := pr.line.PlainText()
		for _, hit := range f.matcher.FindAll(plain, 0) {
			start := pr.x + rendering.VisibleWidth(plain[:hit.Start])
			r.found = append(r.found, rowMark{row: row, start: start, end: max(start+1, pr.x+rendering.VisibleWidth(plain[:hit.End]))})
		}
	}
	return r.found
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
		n -= len(s.matchesOf(c).source)
	}
	return max(-1, min(n, len(r.marks(f))-1))
}

// matchRow is the row of the current match in its rendered cell.
func (s *Screen) matchRow(c *nbformat.Cell, r *cellRender) int {
	if i := s.currentMark(c, r); i >= 0 {
		return r.found[i].row
	}
	m := s.matchesOf(c)
	if r.srcRows == 0 || s.find.at.n >= len(m.source) || r.key.inputHidden {
		return 0
	}
	doc := s.sourceFor(c).doc
	doc.InlineRows(s.srcWidth(), s.body.H)
	return min(r.srcRows-1, doc.InlineRowAt(m.source[s.find.at.n].Start))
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
	for i, mark := range marks {
		y := vc.y + mark.row
		if y < 0 || y >= s.body.H {
			continue
		}
		fill := s.tokens.FindMatchFill(i == current)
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
