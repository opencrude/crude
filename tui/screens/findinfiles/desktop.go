package findinfiles

import (
	"path"
	"slices"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
)

// On a desktop the search is one surface, as the Find window: the text and its
// filters, then Replace, then the folder and the names of the files, with a
// hairline between them. The count stands beside the title. The results and the
// preview use the whole width. The preview has a header that names the file and
// opens it. Without results a picture says what to do.

const (
	chipCols     = 4  // one filter: its label with a column on each side
	noteCols     = 40 // the longest text beside the title
	fieldMinCols = 34 // the least width of the text beside its controls
	// desktopShortRows is a window too short for lines between the fields.
	desktopShortRows = 14

	// The columns of a result: its chevron, its file icon and its text. A line
	// number ends one column before the text.
	resultIconCol = 2
	resultTextCol = 5
	fileNameCol   = 3 // the name after the icon where no chevron stands
)

func (s *Screen) layoutDesktop(ctx ui.LayoutContext, r ui.Rect) {
	const inset = ui.WindowInset
	s.rules = s.rules[:0]
	rule := func(y int) int {
		if r.H <= desktopShortRows {
			return y
		}
		s.rules = append(s.rules, y)
		return y + 1
	}
	controls := r.W - inset + 1 - len(s.toggles())*chipCols
	field, y := ui.Rect{X: inset, W: max(0, controls-inset), H: 1}, 0
	if field.W < fieldMinCols {
		field, y = ui.WindowFieldRect(r.W, 0), 1
	}
	s.queryField.Layout(ctx, field)
	for i, toggle := range s.toggles() {
		toggle.Layout(ctx, ui.Rect{X: controls + i*chipCols, Y: y, W: chipCols, H: 1})
	}
	y++
	if s.mode == ModeReplace {
		y = rule(y)
		buttons := s.replaceActions.Measure(ctx, ui.Loose(r.W, 1)).W
		x := max(inset, r.W-inset-buttons)
		field := ui.Rect{X: inset, Y: y, W: max(0, x-1-inset), H: 1}
		if field.W < fieldMinCols {
			field.W = max(0, r.W-2*inset)
			y++
		}
		s.replaceField.Layout(ctx, field)
		s.replaceActions.Layout(ctx, ui.Rect{X: x, Y: y, W: max(0, r.W-inset-x), H: 1})
		y++
	}
	s.scopeSplit.Layout(ctx, ui.Rect{})
	if s.hasScope() {
		y = rule(y)
		folder, files := ui.WindowFieldRect(r.W, y), ui.WindowFieldRect(r.W, y)
		folder.W = max(0, r.W*3/5-inset)
		split := ui.Rect{X: folder.X + folder.W + 1, Y: y, W: 1, H: 1}
		s.scopeSplit.Layout(ctx, split)
		files.X = split.X + inset
		files.W = max(0, r.W-inset+1-files.X)
		s.folderField.Layout(ctx, folder)
		s.filesField.Layout(ctx, files)
		y++
	}
	s.rules = append(s.rules, y)
	y++
	// The group's check stands above the checks of the rows.
	above := ui.Rect{X: inset, Y: y, W: max(0, r.W-2*inset), H: 1}
	s.selectionRow, above = s.list.list.SelectionHeader().Split(above, 12)
	message := s.statusNeedsRow()
	if message {
		s.status.Layout(ctx, above)
	} else {
		s.status.Layout(ctx, ui.Rect{}) // WindowNote
	}
	if message || !s.selectionRow.Empty() {
		y++
	}
	s.listY0 = y
	s.layoutResults(ctx, ui.Rect{Y: y, W: r.W, H: max(0, r.H-y)})
}

// statusNeedsRow reports a message that is too long for the title row.
func (s *Screen) statusNeedsRow() bool { return rendering.VisibleWidth(s.status.Text()) > noteCols }

// WindowNote puts the count beside the title (ui.WindowNoter).
func (s *Screen) WindowNote() (string, ui.SemanticColor) {
	if s.phone || s.statusNeedsRow() {
		return "", ui.ColorMuted
	}
	return s.status.Text(), s.status.ColorRole()
}

// WindowRules joins the lines of the search to the border (ui.WindowRuler).
func (s *Screen) WindowRules() []int {
	if s.phone {
		return nil
	}
	if d := s.divider.Bounds(); d.H == 1 && d.W > 1 {
		return append(slices.Clone(s.rules), d.Y)
	}
	return s.rules
}

// layoutResults splits body between the results and the preview: side by side
// for a wide file chooser, else one below the other.
func (s *Screen) layoutResults(ctx ui.LayoutContext, body ui.Rect) {
	s.emptyRect, s.previewHead = ui.Rect{}, ui.Rect{}
	if len(s.rows) == 0 {
		s.emptyRect = body
		for _, c := range []ui.Component{s.list, s.scrollbar, s.divider, s.preview, s.actions} {
			c.Layout(ctx, ui.Rect{})
		}
		return
	}
	axis, minFirst, minSecond := ui.Vertical, 4, 4
	if s.mode == ModeFiles && body.W >= 94 {
		axis, minFirst, minSecond = ui.Horizontal, 32, 36
	}
	split := s.divider.Model()
	split.SetDirection(axis)
	split.SetMinSizes(minFirst, minSecond)
	list, preview := s.divider.LayoutSplit(ctx, body)
	s.resultH = list.H
	bar := 0
	if s.scrollbar.NeededForViewport(list.H) {
		bar = min(ui.ScrollbarWidth, list.W) // it stands in the inset of the rows
	}
	s.list.Layout(ctx, list)
	s.scrollbar.Layout(ctx, ui.Rect{X: list.X + list.W - bar, Y: list.Y, W: bar, H: list.H})
	const inset = ui.WindowInset
	open := min(s.actions.Measure(ctx, ui.Loose(preview.W, 1)).W, max(0, preview.W-2*inset))
	head := min(1, preview.H)
	s.actions.Layout(ctx, ui.Rect{X: preview.X + preview.W - inset - open, Y: preview.Y, W: open, H: head})
	s.previewHead = ui.Rect{X: preview.X + inset, Y: preview.Y, W: max(0, preview.W-open-2*inset-1), H: head}
	preview.Y, preview.H = preview.Y+head, preview.H-head
	s.preview.Layout(ctx, preview)
}

func (s *Screen) paintDesktop(buf *surface.CellBuffer, ox, oy int) {
	for _, y := range s.rules {
		ui.PaintWindowRule(buf, ox, oy, ui.Rect{Y: y, W: s.Bounds().W, H: 1}, s.tokens)
	}
	s.list.list.SelectionHeader().Paint(buf, ox, oy, s.selectionRow, s.tokens)
	if head := s.previewHead; !head.Empty() {
		s.paintFileName(buf, ox+head.X, ox+head.X+head.W, oy+head.Y, s.previewName(), nil, s.tokens.Color(ui.ColorFg), s.tokens.Color(ui.ColorAccent), s.tokens.Color(ui.ColorPopupBg), cell.AttrBold, 0)
	}
}

// previewName is the selected file as the results write it.
func (s *Screen) previewName() string {
	if s.selected >= 0 && s.selected < len(s.results) {
		return s.results[s.selected].RelativePath
	}
	return s.SelectedFilePath()
}

// paintFileName writes a file as every result does: its icon, its name
// fileNameCol columns later, then its folder in a quiet ink. positions are the
// matched runes of rel.
func (s *Screen) paintFileName(buf *surface.CellBuffer, x, xMax, y int, rel string, positions []int, fg, match, bg cell.Color, attr, matchAttr cell.Attrs) int {
	name := baseName(rel)
	if icon := s.fileIcon(name); icon != "" {
		writeClipped(buf, x, xMax, y, icon, fg, bg, 0)
		x += fileNameCol
	}
	at := len([]rune(rel)) - len([]rune(name))
	x = writeHighlightedClipped(buf, x, xMax, y, name, shift(positions, at), fg, match, bg, attr, attr|matchAttr)
	if dir := path.Dir(rel); dir != "." && at > 0 {
		x = writeHighlightedClipped(buf, x+2, xMax, y, dir, before(positions, len([]rune(dir))), s.tokens.Color(ui.ColorMuted), match, bg, 0, matchAttr)
	}
	return x
}

// fileIcon is the icon of a file name, or empty in a plain terminal.
func (s *Screen) fileIcon(name string) string {
	if !s.th.Tree.Config.ShowIcons {
		return ""
	}
	return s.icons.ResolveIcon(name, false, false, false).Icon
}

// shift moves the positions from at on to a text that starts there.
func shift(positions []int, at int) []int {
	var out []int
	for _, p := range positions {
		if p >= at {
			out = append(out, p-at)
		}
	}
	return out
}

// before keeps the positions inside the first n runes.
func before(positions []int, n int) []int {
	for i, p := range positions {
		if p >= n {
			return positions[:i]
		}
	}
	return positions
}

// emptyState stands in place of the results: what the search can do before the
// first word, or that it found nothing. It is false while a search runs, so
// that typing does not flash.
func (s *Screen) emptyState() (ui.EmptyState, bool) {
	switch {
	case s.loading || s.errText != "" || s.exactPath() != "":
		return ui.EmptyState{}, false
	case s.Query() != "" && s.scopeSet():
		return ui.EmptyState{Icon: ui.NoMatches.Icon, Title: ui.NoMatches.Title, Hint: "Clear the folder and the file names to search everywhere."}, true
	case s.Query() != "":
		return ui.EmptyState{Icon: ui.NoMatches.Icon, Title: ui.NoMatches.Title, Hint: "Try a shorter or an exact word."}, true
	case s.mode == ModeFiles:
		return ui.EmptyState{Icon: ui.ActionIcon{Nerd: "\uf15b"}, Title: "Go to a file", Hint: "Type a part of its name or its path."}, true
	}
	hint := "Type a word, or a part of a name."
	if queryHistory.Len() > 0 && !s.phone {
		hint = "Type a word. The Up key brings back an earlier search."
	}
	return ui.EmptyState{Icon: ui.NoMatches.Icon, Title: "Find in " + path.Base(s.rootName()), Hint: hint}, true
}
