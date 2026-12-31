package findinfiles

import (
	"sort"
	"strings"
	"unicode/utf8"

	"crude/tui/cell"
	"crude/tui/fileicons"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
	"crude/workspace/fileio"
)

// rowKind distinguishes per-file header rows from match rows in the results
// list.
type rowKind uint8

const (
	rowHeader rowKind = iota
	rowMatch
)

// displayRow is one visible list row. Header rows carry the group's first
// result index so selecting a header still previews and opens something
// sensible.
type displayRow struct {
	kind   rowKind
	group  int
	result int
	indent int // leading spaces and tabs skipped in the line label
}

// resultGroup collects the result indices of one file, ordered for display.
type resultGroup struct {
	path string
	rel  string
	rows []int
	// lastLine is the largest line number: it sets the column of the text.
	lastLine int
}

// buildGroups groups results by file. Group order follows the first
// occurrence in the depth-ranked result list. At each depth, files with exact
// matches come first. Within a group, exact matches come before fuzzy suggestions; each kind
// is ordered by line and column (filename-only rows first, since their line is
// zero).
func buildGroups(results []fileio.ProjectSearchMatch) []resultGroup {
	byPath := make(map[string]int)
	groups := make([]resultGroup, 0, 8)
	for i, r := range results {
		gi, ok := byPath[r.Path]
		if !ok {
			gi = len(groups)
			byPath[r.Path] = gi
			groups = append(groups, resultGroup{path: r.Path, rel: r.RelativePath})
		}
		groups[gi].rows = append(groups[gi].rows, i)
		groups[gi].lastLine = max(groups[gi].lastLine, r.Line)
	}
	for gi := range groups {
		rows := groups[gi].rows
		sort.SliceStable(rows, func(a, b int) bool {
			ra, rb := results[rows[a]], results[rows[b]]
			if ra.FuzzyOnly != rb.FuzzyOnly {
				return !ra.FuzzyOnly
			}
			if ra.Line != rb.Line {
				return ra.Line < rb.Line
			}
			return ra.Column < rb.Column
		})
	}
	return groups
}

// rebuildRows flattens groups into display rows, omitting the match rows of
// collapsed groups.
func (s *Screen) rebuildRows() {
	s.rowsGeneration++
	s.rows = s.rows[:0]
	if s.mode == ModeFiles {
		for i := range s.results {
			s.rows = append(s.rows, displayRow{kind: rowMatch, result: i})
		}
		return
	}
	for gi, g := range s.groups {
		if len(g.rows) == 0 {
			continue
		}
		s.rows = append(s.rows, displayRow{kind: rowHeader, group: gi, result: g.rows[0]})
		if s.collapsed[g.path] {
			continue
		}
		for _, ri := range g.rows {
			s.rows = append(s.rows, displayRow{kind: rowMatch, group: gi, result: ri})
		}
	}
}

// setResults replaces the flat result set and rebuilds groups, rows, and the
// initial selection (the first match row).
func (s *Screen) setResults(results []fileio.ProjectSearchMatch) {
	s.ClearFilePreview()
	s.results = results
	s.previewNotice = ""
	s.collapsed = make(map[string]bool)
	s.groups = buildGroups(results)
	s.rebuildRows()
	if len(s.rows) == 0 {
		s.selRow = -1
		s.selected = -1
		s.previewSrc = nil
		return
	}
	s.selRow = s.firstMatchRow()
	s.selected = s.rows[s.selRow].result
}

// firstMatchRow returns the first match row index, falling back to row 0.
func (s *Screen) firstMatchRow() int {
	for i, row := range s.rows {
		if row.kind == rowMatch {
			return i
		}
	}
	return 0
}

// rowAt returns the display row at idx.
func (s *Screen) rowAt(idx int) (displayRow, bool) {
	if idx < 0 || idx >= len(s.rows) {
		return displayRow{}, false
	}
	return s.rows[idx], true
}

// headerRowOf returns the display index of a group's header row.
func (s *Screen) headerRowOf(group int) int {
	for i, row := range s.rows {
		if row.kind == rowHeader && row.group == group {
			return i
		}
	}
	return 0
}

// toggleGroup collapses or expands one file group and parks the selection on
// its header row.
func (s *Screen) toggleGroup(group int) {
	if group < 0 || group >= len(s.groups) {
		return
	}
	path := s.groups[group].path
	s.collapsed[path] = !s.collapsed[path]
	s.rebuildRows()
	s.selRow = s.headerRowOf(group)
	if row, ok := s.rowAt(s.selRow); ok {
		if row.result != s.selected {
			s.selected = row.result
			s.rebuildPreview()
		}
	}
	s.sync()
}

// GroupCollapsed reports whether the file group containing path is collapsed.
func (s *Screen) GroupCollapsed(path string) bool { return s.collapsed[path] }

// DisplayRowCount returns the number of visible list rows (headers plus
// expanded matches).
func (s *Screen) DisplayRowCount() int { return len(s.rows) }

// SelectedRow returns the selected display row index (-1 when empty).
func (s *Screen) SelectedRow() int { return s.selRow }

// SelectedRowIsHeader reports whether the selection sits on a group header.
func (s *Screen) SelectedRowIsHeader() bool {
	row, ok := s.rowAt(s.selRow)
	return ok && row.kind == rowHeader
}

// selectRow moves the selection to a display row, deriving the selected
// result (headers map to their group's first match) and refreshing the
// preview when it changed.
func (s *Screen) selectRow(idx int) {
	if len(s.rows) == 0 {
		s.selRow = -1
		s.selected = -1
		s.previewSrc = nil
		return
	}
	idx = max(0, min(idx, len(s.rows)-1))
	if idx == s.selRow {
		return
	}
	s.selRow = idx
	s.list.list.SelectIndex(idx)
	if res := s.rows[idx].result; res != s.selected {
		s.selected = res
		s.rebuildPreview()
	}
	s.sync()
}

// collapseAtSelection implements Left: a header collapses its group (or is a
// no-op when already collapsed); a match row jumps to its header.
func (s *Screen) collapseAtSelection() ui.EventResult {
	row, ok := s.rowAt(s.selRow)
	if !ok {
		return ui.EventResult{Handled: true}
	}
	if row.kind == rowHeader {
		if !s.collapsed[s.groups[row.group].path] {
			s.toggleGroup(row.group)
		}
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
	}
	s.selectRow(s.headerRowOf(row.group))
	return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
}

// expandAtSelection implements Right: a collapsed header expands; an expanded
// header steps into its first match row.
func (s *Screen) expandAtSelection() ui.EventResult {
	row, ok := s.rowAt(s.selRow)
	if !ok || row.kind != rowHeader {
		return ui.EventResult{Handled: true}
	}
	if s.collapsed[s.groups[row.group].path] {
		s.toggleGroup(row.group)
	} else if s.selRow+1 < len(s.rows) && s.rows[s.selRow+1].kind == rowMatch {
		s.selectRow(s.selRow + 1)
	}
	return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
}

// paintResultRow is the custom VirtualList row painter: group headers show a
// chevron, file icon, relative path, and match count; match rows show the
// line number and line text with every matched rune highlighted.
func (s *Screen) paintResultRow(buf *surface.CellBuffer, x, y, width int, item ui.VirtItem, line int, st ui.ControlState, _ ui.PaintContext, tokens *ui.TokenSet) {
	row, ok := item.Payload.(displayRow)
	if !ok || tokens == nil || width < 4 {
		return
	}
	if s.phone {
		s.paintPhoneRow(buf, x, y, width, item, row, line, tokens)
		return
	}
	fg, bg := tokens.ListRowColors(st)
	muted := tokens.Color(ui.ColorMuted)
	matchFG := tokens.Color(ui.ColorAccent)
	matchAttr := cell.AttrBold
	if st == ui.StateFocused {
		muted = fg
		matchFG = fg
		matchAttr = cell.AttrUnderline
	}
	xMax := x + width

	if row.kind == rowHeader {
		g := s.groups[row.group]
		chevron := ui.DropdownChevron(tokens)
		if s.collapsed[g.path] {
			chevron = ui.LinkChevron(tokens)
		}
		count := itoa(len(g.rows))
		countW := rendering.VisibleWidth(count)
		writeClipped(buf, x, xMax, y, chevron, muted, bg, 0)
		at := x + resultIconCol
		if s.fileIcon(baseName(g.rel)) == "" {
			at = x + resultTextCol
		}
		cx := s.paintFileName(buf, at, xMax-countW-1, y, g.rel, nil, fg, fg, bg, cell.AttrBold, 0)
		countX := xMax - countW
		if countX >= cx+1 {
			writeClipped(buf, countX, xMax, y, count, muted, bg, 0)
		}
		return
	}

	r := s.results[row.result]
	if s.mode == ModeFiles {
		s.paintFileName(buf, x, xMax, y, r.RelativePath, r.PathMatches, fg, matchFG, bg, 0, matchAttr)
		return
	}
	if r.NameOnly {
		text, positions := nameOnlyRowText(r)
		writeHighlightedClipped(buf, x+resultTextCol, xMax, y, text, positions, fg, matchFG, bg, 0, matchAttr)
		return
	}
	lineNo := itoa(r.Line)
	digits := max(resultTextCol-1, len(itoa(s.groups[row.group].lastLine)))
	writeClipped(buf, x+digits-len(lineNo), xMax, y, lineNo, muted, bg, 0)
	cx := x + digits + 1
	if r.FuzzyOnly {
		cx = writeClipped(buf, cx, xMax, y, "≈ ", muted, bg, 0)
	}
	writeHighlightedFrom(buf, cx, xMax, y, item.Detail, lineHighlights(r), row.indent, fg, matchFG, bg, 0, matchAttr)
}

// nameOnlyRowText renders a filename-only match as its base name with the
// fuzzy positions shifted from RelativePath space into base-name space.
func nameOnlyRowText(r fileio.ProjectSearchMatch) (string, []int) {
	base := baseName(r.RelativePath)
	return base, shift(r.PathMatches, len([]rune(r.RelativePath))-len([]rune(base)))
}

// Search returns slashes, but recent files retain the host's separators.
func baseName(rel string) string { return fileicons.Base(rel) }

func folderName(rel string) string {
	if at := len(rel) - len(baseName(rel)); at > 0 {
		if at == 1 || at == 3 && rel[1] == ':' {
			return rel[:at]
		}
		return ui.ShortPath(rel[:at-1])
	}
	return "Project folder"
}

// writeClipped writes one label, stopping before xMax. Returns the next x
// position.
func writeClipped(buf *surface.CellBuffer, x, xMax, y int, text string, fg, bg cell.Color, attr cell.Attrs) int {
	return writeHighlightedClipped(buf, x, xMax, y, text, nil, fg, fg, bg, attr, attr)
}

// writeHighlightedClipped is writeClipped with match highlighting. Positions
// are ascending rune indices into text; a grapheme is highlighted when one
// of its runes matched. The label is arranged as one paragraph, so a
// right-to-left path or line keeps its reading order and its highlights.
func writeHighlightedClipped(buf *surface.CellBuffer, x, xMax, y int, text string, positions []int, fg, matchFG, bg cell.Color, attr, matchAttr cell.Attrs) int {
	return writeHighlightedFrom(buf, x, xMax, y, text, highlights{positions: positions}, 0, fg, matchFG, bg, attr, matchAttr)
}

type highlights struct {
	positions []int
	from, to  int
}

func lineHighlights(r fileio.ProjectSearchMatch) highlights {
	if r.FuzzyOnly {
		return highlights{positions: r.TextMatches}
	}
	to := r.EndColumn
	if r.EndLine > r.Line {
		// All remaining graphemes on this line match. The byte length is
		// an upper bound; don't scan a minified line to count its runes.
		to = len(r.LineText)
	}
	return highlights{from: r.Column, to: to}
}

// Indentation is ASCII, so its byte and rune offsets coincide. Keep the
// original match positions even when the visible label starts past them.
func writeHighlightedFrom(buf *surface.CellBuffer, x, xMax, y int, text string, hits highlights, indent int, fg, matchFG, bg cell.Color, attr, matchAttr cell.Attrs) int {
	positions := hits.positions
	start, pi, ri := x, sort.SearchInts(positions, indent), indent
	rest := text[indent:]
	for len(rest) > 0 {
		cluster, w := rendering.FirstGrapheme(rest)
		if cluster == "" || x+w > xMax {
			break
		}
		runes := utf8.RuneCountInString(cluster)
		for pi < len(positions) && positions[pi] < ri {
			pi++
		}
		inRange := hits.from < hits.to && ri < hits.to && ri+runes > hits.from
		if inRange || pi < len(positions) && positions[pi] < ri+runes {
			x = buf.WriteLogical(x, y, cluster, matchFG, bg, attr|matchAttr)
		} else {
			x = buf.WriteLogical(x, y, cluster, fg, bg, attr)
		}
		ri += runes
		rest = rest[len(cluster):]
	}
	// Only the painted graphemes form the paragraph. Do not index or retain
	// a whole minified source line as the bidi cache key.
	label := text[indent : len(text)-len(rest)]
	if len(label) != len(text) {
		label = strings.Clone(label)
	}
	buf.ArrangeLabel(start, y, x, label)
	return x
}

// itoa converts a non-negative int without fmt allocation overhead.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [12]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
