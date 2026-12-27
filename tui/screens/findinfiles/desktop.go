package findinfiles

import (
	"path"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
)

// On a desktop the search has the rows of the Find window (ui.findBody): the
// text, the filters and the count on one row, then Replace with the same
// columns. The results stand below a blank row. The preview has a header that
// names the file and opens it. Without results a picture says what to do.

const (
	chipCols     = 4  // one filter: its label with a column on each side
	countCols    = 18 // the count at the end of the row
	controlCols  = 3*chipCols + 1 + countCols
	fieldMinCols = 24 // the least width of the text beside its controls
	// desktopShortRows is a window too short for blank rows.
	desktopShortRows = 14
)

func (s *Screen) layoutDesktop(ctx ui.LayoutContext, r ui.Rect) {
	pad, inner := ui.ContentInset(r.W, 1)
	gap := 1
	if r.H <= desktopShortRows {
		gap = 0
	}
	field, controls, y := inner, pad, 0
	narrow := inner < fieldMinCols+1+controlCols
	if narrow {
		y = 1
	} else {
		field = inner - controlCols - 1
		controls = pad + field + 1
	}
	s.queryBox = ui.Rect{X: pad, W: field, H: 1}
	s.queryField.Layout(ctx, inField(s.queryBox))
	for i, toggle := range s.toggles() {
		toggle.Layout(ctx, ui.Rect{X: controls + i*chipCols, Y: y, W: chipCols, H: 1})
	}
	text := s.status.Text()
	message := rendering.VisibleWidth(text) > countCols
	if w := rendering.VisibleWidth(text); !message {
		s.status.Layout(ctx, ui.Rect{X: pad + inner - w, Y: y, W: w, H: 1})
	}
	y++
	s.replaceBox = ui.Rect{}
	if s.mode == ModeReplace {
		y += gap
		s.replaceBox = ui.Rect{X: pad, Y: y, W: field, H: 1}
		s.replaceField.Layout(ctx, inField(s.replaceBox))
		if narrow {
			y++
		}
		s.replaceActions.Layout(ctx, ui.Rect{X: controls, Y: y, W: max(0, pad+inner-controls), H: 1})
		y++
	}
	y += gap
	// The group's check stands above the checks of the rows; a message alone
	// starts with the text of the fields.
	above := ui.Rect{X: pad, Y: y, W: inner, H: 1}
	s.selectionRow, above = s.list.list.SelectionHeader().Split(above, 12)
	if message {
		if s.selectionRow.Empty() {
			above.X, above.W = above.X+1, max(0, above.W-1)
		}
		s.status.Layout(ctx, above)
	}
	if message || !s.selectionRow.Empty() {
		y++
	}
	s.listY0 = y
	s.layoutResults(ctx, ui.Rect{X: pad, Y: y, W: inner, H: max(0, r.H-y)})
}

// inField is the place of the text in its field.
func inField(box ui.Rect) ui.Rect {
	return ui.Rect{X: box.X + 1, Y: box.Y, W: max(0, box.W-2), H: box.H}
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
		bar = min(ui.ScrollbarWidth, list.W)
	}
	list.W -= bar
	s.list.Layout(ctx, list)
	s.scrollbar.Layout(ctx, ui.Rect{X: list.X + list.W, Y: list.Y, W: bar, H: list.H})
	open := min(s.actions.Measure(ctx, ui.Loose(preview.W, 1)).W, preview.W)
	head := min(1, preview.H)
	s.actions.Layout(ctx, ui.Rect{X: preview.X + preview.W - open, Y: preview.Y, W: open, H: head})
	s.previewHead = ui.Rect{X: preview.X + 1, Y: preview.Y, W: max(0, preview.W-open-2), H: head}
	preview.Y, preview.H = preview.Y+head, preview.H-head
	s.preview.Layout(ctx, preview)
}

func (s *Screen) paintDesktop(buf *surface.CellBuffer, ox, oy int) {
	field := ui.FilterSurface(s.tokens)
	for _, box := range []ui.Rect{s.queryBox, s.replaceBox} {
		if !box.Empty() {
			ui.FillRect(buf, ox, oy, box, cell.BlankCell(field))
		}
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

// paintFileName writes a file as every result does: its icon, its name, then
// its folder in a quiet ink. positions are the matched runes of rel.
func (s *Screen) paintFileName(buf *surface.CellBuffer, x, xMax, y int, rel string, positions []int, fg, match, bg cell.Color, attr, matchAttr cell.Attrs) int {
	name := baseName(rel)
	if s.th.Tree.Config.ShowIcons {
		if icon := s.icons.ResolveIcon(name, false, false, false).Icon; icon != "" {
			x = writeClipped(buf, x, xMax, y, icon+" ", fg, bg, 0)
		}
	}
	at := len([]rune(rel)) - len([]rune(name))
	x = writeHighlightedClipped(buf, x, xMax, y, name, shift(positions, at), fg, match, bg, attr, attr|matchAttr)
	if dir := path.Dir(rel); dir != "." && at > 0 {
		x = writeHighlightedClipped(buf, x+2, xMax, y, dir, before(positions, len([]rune(dir))), s.tokens.Color(ui.ColorMuted), match, bg, 0, matchAttr)
	}
	return x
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
