package editor

import (
	"math"
	"slices"
	"sort"
	"time"

	"crude/text/textsearch"
	"crude/workspace/document"
)

// SearchOptions controls how a query is matched. Defaults are case-
// insensitive, substring (not whole word), and literal (not regex).
type SearchOptions struct {
	CaseSensitive bool
	WholeWord     bool
	Regex         bool
}

// SearchMatch is a single hit within the buffer. Start and End are
// line/col positions; the match is the half-open range [Start, End).
type SearchMatch struct {
	Start, End Position
	Matched    string
}

// SearchState holds the live find/replace UI state for one tab. The
// editor widget reads MatchCount and CurrentIdx to render highlights and
// the floating popup reads Query, Replace, Options, and CurrentIdx to
// show its UI.
type SearchState struct {
	// UI text
	Query   string
	Replace string
	Options SearchOptions

	// PreviewMatches holds only marks supplied by Find in Files. Document
	// Find uses compact, ordered source spans, not preview coordinates.
	PreviewMatches []SearchMatch
	spans          textsearch.Index
	source         string
	lines          []int
	columns        [][2]int
	CurrentIdx     int
	LastCompute    time.Time

	// True when the search UI is open (Ctrl+F or Ctrl+H pressed).
	// The editor render path checks this to draw highlights.
	Open    bool
	Error   string
	Status  string
	matcher *textsearch.Matcher
}

// ShownMatches gives a view that paints the text itself, such as the
// Markdown live preview, the matches of the open search
// (textsource.Searched).
func (e *Editor) ShownMatches() func(start, end int) (found, current bool) {
	s := e.Search()
	if s == nil || !s.Open || s.spans.Len() == 0 {
		return nil
	}
	return func(start, end int) (found, current bool) {
		i := sort.Search(s.MatchCount(), func(i int) bool { return s.spans.At(i).End > start })
		found = i < s.MatchCount() && s.spans.At(i).Start < end
		return found, found && i == s.CurrentIdx
	}
}

// NewSearchState returns a fresh search state.
func NewSearchState() *SearchState {
	return &SearchState{
		CurrentIdx: -1,
	}
}

// MatchCount returns the exact number of hits in this document or preview.
func (s *SearchState) MatchCount() int {
	if s.matcher == nil {
		return len(s.PreviewMatches)
	}
	return s.spans.Len()
}

// HasMatches reports whether the last search found anything.
func (s *SearchState) HasMatches() bool {
	return s.MatchCount() > 0
}

// CurrentMatch returns the match under the cursor, or false if none.
func (s *SearchState) CurrentMatch() (SearchMatch, bool) {
	if s.CurrentIdx < 0 || s.CurrentIdx >= s.MatchCount() {
		return SearchMatch{}, false
	}
	return s.matchAt(s.CurrentIdx), true
}

func (s *SearchState) matchAt(i int) SearchMatch {
	if s.matcher == nil {
		return s.PreviewMatches[i]
	}
	hit := s.spans.At(i)
	return SearchMatch{
		Start: s.position(i, 0, hit.Start), End: s.position(i, 1, hit.End),
		Matched: s.source[hit.Start:hit.End],
	}
}

func (s *SearchState) position(i, endpoint, offset int) Position {
	line := sort.Search(len(s.lines), func(j int) bool { return s.lines[j] > offset }) - 1
	return Position{Line: line, Col: s.column(i, endpoint, offset-s.lines[line])}
}

func (s *SearchState) column(i, endpoint, col int) int {
	if s.columns != nil {
		col += s.columns[i][endpoint]
	}
	return col
}

// Next advances the cursor to the next match (wrapping around).
func (s *SearchState) Next() {
	s.Status = ""
	if s.MatchCount() == 0 {
		s.CurrentIdx = -1
		return
	}
	s.CurrentIdx = (s.CurrentIdx + 1) % s.MatchCount()
}

// Prev moves the cursor to the previous match (wrapping around).
func (s *SearchState) Prev() {
	s.Status = ""
	if s.MatchCount() == 0 {
		s.CurrentIdx = -1
		return
	}
	s.CurrentIdx--
	if s.CurrentIdx < 0 {
		s.CurrentIdx = s.MatchCount() - 1
	}
}

// Reset clears matches and resets the cursor. Called when the query
// changes or the buffer mutates.
func (s *SearchState) Reset() {
	s.PreviewMatches = nil
	s.spans = textsearch.Index{}
	s.source, s.lines, s.columns = "", nil, nil
	s.CurrentIdx = -1
	s.matcher = nil
	s.Status = ""
}

// computeMatches indexes the original UTF-8 bytes for navigation and replacement.
func (s *SearchState) computeMatches(buf *PieceTable) {
	s.Reset()
	s.Error = ""
	if s.Query == "" {
		return
	}

	matcher, err := textsearch.Compile(s.Query, textsearch.Options{CaseSensitive: s.Options.CaseSensitive, WholeWord: s.Options.WholeWord, Regex: s.Options.Regex})
	s.matcher = matcher
	if err != nil {
		s.Error = err.Error()
		return
	}
	buf.ensureCache()
	text := string(buf.cachedBytes)
	s.spans = matcher.Index(text)
	if s.spans.Len() > 0 {
		s.source, s.lines = text, buf.lineOffsets
		s.projectColumns(buf)
	}
}

// projectColumns only stores corrections where byte columns cannot represent
// the display geometry. Walk ordered endpoints once, including when several
// hits fall inside one grapheme. Tab changes reuse the same storage.
func (s *SearchState) projectColumns(buf *PieceTable) {
	position := buf.orderedPositions()
	for i := range s.spans.Len() {
		hit := s.spans.At(i)
		start, end := position(hit.Start), position(hit.End)
		delta := [2]int{start.Col - (hit.Start - s.lines[start.Line]), end.Col - (hit.End - s.lines[end.Line])}
		if s.columns == nil {
			if delta == [2]int{} {
				continue
			}
			s.columns = make([][2]int, s.spans.Len())
		}
		s.columns[i] = delta
	}
}

func (e *Editor) reprojectSearch(old, width int) {
	s := e.search
	if s == nil || !s.Open || !s.HasMatches() {
		return
	}
	if s.matcher == nil {
		// Project previews supply only display positions, not byte offsets.
		for i := range s.PreviewMatches {
			m := &s.PreviewMatches[i]
			m.Start.Col = reprojectColumn(e.LineText(m.Start.Line), m.Start.Col, old, width)
			m.End.Col = reprojectColumn(e.LineText(m.End.Line), m.End.Col, old, width)
		}
		return
	}
	if e.searchRevision != e.Revision() {
		return // The next search read rebuilds stale matches at the new width.
	}
	s.projectColumns(e.buf)
}

// Search returns the editor's SearchState. Callers can read Query,
// Options, MatchCount, CurrentIdx, etc. and call SetQuery/SetOptions to
// trigger a recompute.
func (e *Editor) Search() *SearchState {
	e.ensureSearchCurrent()
	return e.search
}

// SetQuery updates the search query and recomputes matches against the
// current buffer contents. The cursor is moved to the first match if
// there is one. Returns the new match count.
func (e *Editor) SetQuery(q string) int {
	if e.search == nil {
		e.search = NewSearchState()
	}
	e.search.Query = q
	e.search.Open = true
	e.recomputeMatches()
	return e.search.MatchCount()
}

// SetOptions updates match options and recomputes matches. The
// CurrentIdx is preserved as long as the new match list is at least
// that long.
func (e *Editor) SetOptions(opts SearchOptions) {
	if e.search == nil {
		e.search = NewSearchState()
	}
	e.search.Options = opts
	e.recomputeMatches()
}

// SetReplace updates the replacement string. Does not affect matches.
func (e *Editor) SetReplace(r string) {
	if e.search == nil {
		e.search = NewSearchState()
	}
	if e.search.Replace != r {
		e.search.Replace, e.search.Status = r, ""
	}
}

// ConfigureSearch publishes one query/options generation. Replacement edits do
// not re-scan or reset navigation. Opening selects the hit at/after the caret;
// typing never moves the document's insertion point or destroys its selection.
func (e *Editor) ConfigureSearch(query, replacement string, options SearchOptions) {
	if e.search == nil {
		e.search = NewSearchState()
	}
	changed := e.search.Query != query || e.search.Options != options || !e.search.Open
	e.SetReplace(replacement)
	e.search.Query, e.search.Options, e.search.Open = query, options, true
	if changed || e.searchRevision != e.Revision() {
		e.recomputeMatches()
		if changed && e.search.MatchCount() > 0 {
			s := e.search
			i := sort.Search(s.MatchCount(), func(i int) bool {
				return !positionBefore(s.position(i, 1, s.spans.At(i).End), e.cursor)
			})
			s.CurrentIdx = i % s.MatchCount()
		}
	}
}

// SetSearchOpen toggles whether the search UI is visible. When
// closed, highlights are not drawn.
func (e *Editor) SetSearchOpen(open bool) {
	if e.search == nil {
		e.search = NewSearchState()
	}
	if open {
		e.ConfigureSearch(e.search.Query, e.search.Replace, e.search.Options)
		return
	}
	e.search.Open = false
	e.search.Reset()
}

// NextMatch jumps the editor cursor to the next match (and scrolls
// it into view). Wraps around. Returns the match count and whether
// we found one.
func (e *Editor) NextMatch() (int, bool) {
	e.ensureSearchCurrent()
	if e.search == nil || !e.search.HasMatches() {
		return 0, false
	}
	e.search.Next()
	if m, ok := e.search.CurrentMatch(); ok {
		e.SetCursorPosition(m.Start.Line, m.Start.Col)
		e.ScrollToCursor()
		return e.search.MatchCount(), true
	}
	return 0, false
}

// PrevMatch jumps the editor cursor to the previous match.
func (e *Editor) PrevMatch() (int, bool) {
	e.ensureSearchCurrent()
	if e.search == nil || !e.search.HasMatches() {
		return 0, false
	}
	e.search.Prev()
	if m, ok := e.search.CurrentMatch(); ok {
		e.SetCursorPosition(m.Start.Line, m.Start.Col)
		e.ScrollToCursor()
		return e.search.MatchCount(), true
	}
	return 0, false
}

// ReplaceCurrent replaces the match under the cursor with the
// replace string and re-runs the search. The cursor stays near the
// replacement. Returns the new match count.
func (e *Editor) ReplaceCurrent() int {
	if e.readOnly || e.DeferDocumentEdit(func() { e.ReplaceCurrent() }) {
		return 0
	}
	e.ensureSearchCurrent()
	if e.search == nil || e.search.CurrentIdx < 0 || e.search.CurrentIdx >= e.search.spans.Len() {
		return 0
	}
	edits := e.searchEdits(e.search.CurrentIdx, 1)
	if len(edits) == 0 {
		return -1
	}
	e.beginUndoGroup()
	defer e.endUndoGroup()
	if err := e.spliceRecordedBatch(edits, e.cursor); err != nil {
		return -1
	}
	edit := edits[0]
	after := edit.Start + len(edit.Text)
	e.cursor = e.buf.positionAtOffset(after)
	e.notifyContentChanged()
	e.markDocumentWidthAll()
	e.invalidateEditorCaches()

	// Advance past the replaced source, not back to match zero. In particular,
	// replacement text that itself matches must not trap repeated Replace.
	e.recomputeMatches()
	if e.search.MatchCount() > 0 {
		s := e.search
		i := sort.Search(s.MatchCount(), func(i int) bool {
			start := s.spans.At(i).Start
			return start >= after && (edit.Start != edit.End || start > after)
		})
		s.CurrentIdx = i % s.MatchCount()
	}
	if m, ok := e.search.CurrentMatch(); ok {
		e.SetCursorPosition(m.Start.Line, m.Start.Col)
		e.ScrollToCursor()
	}
	return e.search.MatchCount()
}

// ReplaceAll replaces every match in the buffer. Returns the number
// of replacements actually made.
func (e *Editor) ReplaceAll() int {
	if e.readOnly || e.DeferDocumentEdit(func() { e.ReplaceAll() }) {
		return 0
	}
	e.ensureSearchCurrent()
	if e.search == nil || e.search.spans.Len() == 0 {
		return 0
	}
	count := e.search.spans.Len()
	edits := e.searchEdits(0, count)
	if len(edits) == 0 {
		return 0
	}
	e.beginUndoGroup()
	defer e.endUndoGroup()
	if err := e.spliceRecordedBatch(edits, e.cursor); err != nil {
		return 0
	}
	e.notifyContentChanged()
	e.markDocumentWidthAll()
	e.invalidateEditorCaches()
	e.clampCursorToLine()
	e.recomputeMatches()
	return count
}

// recomputeMatches refreshes an open search only. Reading the retained
// query or painting a preview after Close must not recreate its matches.
func (e *Editor) recomputeMatches() {
	if e.search == nil || !e.search.Open {
		return
	}
	prevIdx := e.search.CurrentIdx
	e.search.computeMatches(e.buf)
	e.searchRevision = e.Revision()
	e.search.LastCompute = time.Now()
	// Try to preserve the cursor position. If the new list is
	// shorter, clamp.
	if prevIdx >= e.search.MatchCount() {
		prevIdx = e.search.MatchCount() - 1
	}
	if prevIdx < 0 && e.search.MatchCount() > 0 {
		prevIdx = 0
	}
	e.search.CurrentIdx = prevIdx
}

func (e *Editor) ensureSearchCurrent() {
	if e.search != nil && e.search.Query != "" && e.searchRevision != e.Revision() {
		e.recomputeMatches()
	}
}

// searchEdits builds one original-coordinate vector before any mutation.
// Both local Undo and shared documents must fit one document.MaxEdits vector.
// Keep sparse hits separate when possible. For larger sets, group nearby
// hits by source range, splitting again at linked selection boundaries.
func (e *Editor) searchEdits(first, count int) []document.Edit {
	s := e.search
	s.Status = ""
	limit := math.MaxInt
	if e.documentProjection != nil {
		limit = document.MaxBytes
	}
	var cuts []int
	width := 1
	if count > document.MaxEdits {
		protect := func(offset int) {
			// Start a new edit at the next hit, or the one containing
			// this caret. Never absorb a linked caret into a copied gap.
			i := sort.Search(count, func(i int) bool {
				hit := s.spans.At(i)
				return hit.Start >= offset || hit.End > offset
			})
			if i > 0 && i < count {
				cuts = append(cuts, s.spans.At(i).Start)
			}
		}
		e.eachView(func(v *Editor) {
			for _, sel := range v.SourceSelections() {
				protect(sel.Anchor)
				protect(sel.Cursor)
			}
		})
		slices.Sort(cuts)
		cuts = slices.Compact(cuts)
		slots := document.MaxEdits - len(cuts)
		if slots < 1 {
			s.Status = "Too many selections. Remove some carets."
			return nil
		}
		width = len(s.source)/slots + 1
	}

	edits := make([]document.Edit, 0, min(count, document.MaxEdits))
	size := len(s.source)
	var out []byte
	for i := first; i < first+count; {
		start := s.spans.At(i).Start
		boundary := (start/width + 1) * width
		for len(cuts) > 0 && cuts[0] <= start {
			cuts = cuts[1:]
		}
		if len(cuts) > 0 {
			boundary = min(boundary, cuts[0])
		}
		end := start
		out = out[:0]
		for i < first+count {
			hit := s.spans.At(i)
			if hit.Start >= boundary {
				break
			}
			out = append(out, s.source[end:hit.Start]...)
			var ok bool
			out, ok = s.matcher.AppendExpansion(out, s.source, hit, s.Replace, limit)
			if !ok {
				s.Status = "File too large. Use shorter text."
				return nil
			}
			i++
			end = hit.End
		}
		size += len(out) - (end - start)
		if size > limit {
			s.Status = "File too large. Use shorter text."
			return nil
		}
		edits = append(edits, document.Edit{Start: start, End: end, Text: string(out)})
	}
	return edits
}
