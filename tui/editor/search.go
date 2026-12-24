package editor

import (
	"slices"
	"sort"
	"time"

	"crude/text/textsearch"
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
	Start, End  Position
	Matched     string
	sourceMatch textsearch.Match
}

// SearchState holds the live find/replace UI state for one tab. The
// editor widget reads Matches and CurrentIdx to render highlights and
// the floating popup reads Query, Replace, Options, and CurrentIdx to
// show its UI.
type SearchState struct {
	// UI text
	Query   string
	Replace string
	Options SearchOptions

	// Computed matches for the current Query + Options. Updated
	// whenever the user types a character in the find input. Matches
	// are in buffer order; CurrentIdx is an index into this slice.
	Matches     []SearchMatch
	CurrentIdx  int
	LastCompute time.Time

	// True when the search UI is open (Ctrl+F or Ctrl+H pressed).
	// The editor render path checks this to draw highlights.
	Open    bool
	Error   string
	matcher *textsearch.Matcher
}

// ShownMatches gives a view that paints the text itself, such as the
// Markdown live preview, the matches of the open search
// (textsource.Searched).
func (e *Editor) ShownMatches() func(start, end int) (found, current bool) {
	s := e.Search()
	if s == nil || !s.Open || len(s.Matches) == 0 {
		return nil
	}
	return func(start, end int) (found, current bool) {
		i := sort.Search(len(s.Matches), func(i int) bool { return s.Matches[i].sourceMatch.End > start })
		found = i < len(s.Matches) && s.Matches[i].sourceMatch.Start < end
		return found, found && i == s.CurrentIdx
	}
}

// NewSearchState returns a fresh search state.
func NewSearchState() *SearchState {
	return &SearchState{
		CurrentIdx: -1,
	}
}

// HasMatches reports whether the last search found anything.
func (s *SearchState) HasMatches() bool {
	return len(s.Matches) > 0
}

// CurrentMatch returns the match under the cursor, or false if none.
func (s *SearchState) CurrentMatch() (SearchMatch, bool) {
	if s.CurrentIdx < 0 || s.CurrentIdx >= len(s.Matches) {
		return SearchMatch{}, false
	}
	return s.Matches[s.CurrentIdx], true
}

// Next advances the cursor to the next match (wrapping around).
func (s *SearchState) Next() {
	if len(s.Matches) == 0 {
		s.CurrentIdx = -1
		return
	}
	s.CurrentIdx = (s.CurrentIdx + 1) % len(s.Matches)
}

// Prev moves the cursor to the previous match (wrapping around).
func (s *SearchState) Prev() {
	if len(s.Matches) == 0 {
		s.CurrentIdx = -1
		return
	}
	s.CurrentIdx--
	if s.CurrentIdx < 0 {
		s.CurrentIdx = len(s.Matches) - 1
	}
}

// Reset clears matches and resets the cursor. Called when the query
// changes or the buffer mutates.
func (s *SearchState) Reset() {
	s.Matches = nil
	s.CurrentIdx = -1
	s.matcher = nil
}

// computeMatches keeps original byte spans for replacement. Project the
// ordered match endpoints as they arrive, without a second list of hits.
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
	position := buf.orderedPositions()
	text := string(buf.cachedBytes)
	for hit := range matcher.Matches(text) {
		s.Matches = append(s.Matches, SearchMatch{
			Start: position(hit.Start), End: position(hit.End),
			Matched: text[hit.Start:hit.End], sourceMatch: hit,
		})
	}
}

func (e *Editor) reprojectSearch(old, width int) {
	s := e.search
	if s == nil || !s.Open || !s.HasMatches() {
		return
	}
	if s.matcher == nil {
		// Project previews supply only display positions, not byte offsets.
		for i := range s.Matches {
			m := &s.Matches[i]
			m.Start.Col = reprojectColumn(e.LineText(m.Start.Line), m.Start.Col, old, width)
			m.End.Col = reprojectColumn(e.LineText(m.End.Line), m.End.Col, old, width)
		}
		return
	}
	if e.searchRevision != e.Revision() {
		return // The next search read rebuilds stale matches at the new width.
	}
	position := e.buf.orderedPositions()
	for i := range s.Matches {
		m := &s.Matches[i]
		m.Start, m.End = position(m.sourceMatch.Start), position(m.sourceMatch.End)
	}
}

// Search returns the editor's SearchState. Callers can read Query,
// Options, Matches, CurrentIdx, etc. and call SetQuery/SetOptions to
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
	return len(e.search.Matches)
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
	e.search.Replace = r
}

// ConfigureSearch publishes one query/options generation. Replacement edits do
// not re-scan or reset navigation. Opening selects the hit at/after the caret;
// typing never moves the document's insertion point or destroys its selection.
func (e *Editor) ConfigureSearch(query, replacement string, options SearchOptions) {
	if e.search == nil {
		e.search = NewSearchState()
	}
	changed := e.search.Query != query || e.search.Options != options || !e.search.Open
	e.search.Query, e.search.Replace, e.search.Options, e.search.Open = query, replacement, options, true
	if changed || e.searchRevision != e.Revision() {
		e.recomputeMatches()
		if changed && len(e.search.Matches) > 0 {
			e.search.CurrentIdx = 0
			for i, m := range e.search.Matches {
				if !positionBefore(m.End, e.cursor) {
					e.search.CurrentIdx = i
					break
				}
			}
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
		return len(e.search.Matches), true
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
		return len(e.search.Matches), true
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
	if e.search == nil || e.search.CurrentIdx < 0 {
		return 0
	}
	if e.search.CurrentIdx >= len(e.search.Matches) {
		return 0
	}
	m := e.search.Matches[e.search.CurrentIdx]
	repl := e.search.matcher.Expand(e.Value(), m.sourceMatch, e.search.Replace)

	e.beginUndoGroup()
	defer e.endUndoGroup()
	cursor := e.cursor
	e.replaceSearchMatch(m, repl, cursor)
	after := m.sourceMatch.Start + len(repl)
	e.cursor = e.buf.positionAtOffset(after)
	e.notifyContentChanged()
	e.markDocumentWidthAll()
	e.invalidateEditorCaches()

	// Advance past the replaced source, not back to match zero. In particular,
	// replacement text that itself matches must not trap repeated Replace.
	e.recomputeMatches()
	if len(e.search.Matches) > 0 {
		e.search.CurrentIdx = 0
		for i, hit := range e.search.Matches {
			if hit.sourceMatch.Start >= after && (m.sourceMatch.Start != m.sourceMatch.End || hit.sourceMatch.Start > after) {
				e.search.CurrentIdx = i
				break
			}
		}
	}
	if m, ok := e.search.CurrentMatch(); ok {
		e.SetCursorPosition(m.Start.Line, m.Start.Col)
		e.ScrollToCursor()
	}
	return len(e.search.Matches)
}

// ReplaceAll replaces every match in the buffer. Returns the number
// of replacements actually made.
func (e *Editor) ReplaceAll() int {
	if e.readOnly || e.DeferDocumentEdit(func() { e.ReplaceAll() }) {
		return 0
	}
	e.ensureSearchCurrent()
	if e.search == nil || !e.search.HasMatches() {
		return 0
	}
	e.beginUndoGroup()
	defer e.endUndoGroup()
	cursor := e.cursor
	count := 0
	source := e.Value()
	// Iterate from the end so earlier offsets stay valid as we
	// mutate the buffer.
	for _, m := range slices.Backward(e.search.Matches) {

		repl := e.search.matcher.Expand(source, m.sourceMatch, e.search.Replace)
		e.replaceSearchMatch(m, repl, cursor)
		count++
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
	if prevIdx >= len(e.search.Matches) {
		prevIdx = len(e.search.Matches) - 1
	}
	if prevIdx < 0 && len(e.search.Matches) > 0 {
		prevIdx = 0
	}
	e.search.CurrentIdx = prevIdx
}

func (e *Editor) ensureSearchCurrent() {
	if e.search != nil && e.search.Query != "" && e.searchRevision != e.Revision() {
		e.recomputeMatches()
	}
}

func (e *Editor) replaceSearchMatch(m SearchMatch, replacement string, cursor Position) {
	if m.Matched == replacement {
		return
	}
	e.spliceRecorded(m.sourceMatch.Start, m.sourceMatch.End, replacement, cursor)
}
