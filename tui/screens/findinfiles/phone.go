package findinfiles

import (
	"strconv"
	"strings"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
	"crude/workspace/fileio"
)

// On a phone the search is a sheet: the search bar, the count beside the
// filters, then the results as touch rows. A tap on a result opens it, so the
// phone has neither a preview nor Open and Close buttons; the sheet closes
// itself. Replace adds its field and one button for all results. A long press
// on a result has the commands for that result.

const (
	phoneRowH = ui.PhoneTargetRows
	// phoneChipCols is the width of one filter: its label, the ends of its
	// pill and a column between filters.
	phoneChipCols = 6
	// phoneMessageRows is the most rows of a message below the filters.
	phoneMessageRows = 3
	// phoneTextX is the column of names and matches after an icon.
	phoneTextX = ui.PhoneLabelCol - ui.PhoneMargin
)

// setPhone chooses between the phone's rows and the desktop's.
func (s *Screen) setPhone(on bool) {
	if s.phone == on {
		return
	}
	s.phone = on
	s.fillReplace()
	s.list.list.SetInset(ui.WindowInset)
	if on {
		s.list.list.SetInset(0) // the sheet has the margins
	}
	s.status.SetWrap(on, phoneMessageRows)
	s.rebuildReplaceActions()
	s.rowsGeneration++
	s.sync()
}

// fillReplace gives the replacement text the fill of what it stands on: the
// window, or the rounded field of a phone.
func (s *Screen) fillReplace() {
	fill := s.tokens.Color(ui.ColorPopupBg)
	if s.phone {
		fill = ui.FilterSurface(s.tokens)
	}
	s.replaceField.field.SetBackgroundColor(fill)
}

func (s *Screen) rowHeight() int {
	if s.phone {
		return phoneRowH
	}
	return 1
}

func (s *Screen) layoutPhone(ctx ui.LayoutContext, r ui.Rect) {
	s.selectionRow, s.previewHead, s.emptyRect = ui.Rect{}, ui.Rect{}, ui.Rect{}
	s.preview.Layout(ctx, ui.Rect{})
	s.divider.Layout(ctx, ui.Rect{})
	s.scopeSplit.Layout(ctx, ui.Rect{})
	s.actions.Layout(ctx, ui.Rect{})
	s.queryField.Layout(ctx, ui.Rect{W: r.W, H: min(phoneRowH, r.H)})
	y, bottom := phoneRowH, r.H
	s.replaceBox = ui.Rect{}
	if s.mode == ModeReplace {
		s.replaceBox = ui.Rect{Y: y + 1, W: r.W, H: phoneRowH}
		s.replaceField.Layout(ctx, ui.Rect{X: ui.PhoneMargin, Y: y + 2, W: max(0, r.W-2*ui.PhoneMargin), H: 1})
		y += phoneRowH + 1
		h := s.replaceActions.HeightAt(ctx, r.W, r.H)
		s.replaceActions.Layout(ctx, ui.Rect{Y: r.H - h, W: r.W, H: h})
		bottom -= h + 1
	}
	toggles := s.toggles()
	if s.hasScope() {
		toggles = append(toggles, s.scopeToggle)
	}
	chips := r.W - len(toggles)*phoneChipCols
	for i, toggle := range toggles {
		toggle.Layout(ctx, ui.Rect{X: chips + i*phoneChipCols, Y: y, W: phoneChipCols, H: phoneRowH})
	}
	s.status.Layout(ctx, ui.Rect{Y: y + 1, W: max(0, chips-1), H: 1})
	y += phoneRowH
	if s.scopeOpen() {
		for _, field := range []*scopeField{s.folderField, s.filesField} {
			field.Layout(ctx, ui.Rect{Y: y, W: r.W, H: phoneRowH})
			y += phoneRowH
		}
		y++
	}
	if text := s.status.Text(); rendering.VisibleWidth(text) >= chips {
		// A message that needs more room than a count has rows of its own.
		h := min(len(rendering.WordWrap(text, max(1, r.W))), phoneMessageRows, max(0, bottom-y))
		s.status.Layout(ctx, ui.Rect{Y: y, W: r.W, H: h})
		y += h + 1
	}
	s.listY0 = y
	list := ui.Rect{Y: y, W: r.W, H: max(0, bottom-y)}
	if len(s.rows) == 0 {
		s.emptyRect = list
	}
	s.resultH = list.H
	s.list.Layout(ctx, list)
	bar := ui.Rect{}
	if s.scrollbar.NeededForViewport(list.H) {
		bar = ui.Rect{X: r.W - 1, Y: y, W: 1, H: list.H}
	}
	s.scrollbar.Layout(ctx, bar)
}

// paintPhoneRow draws one screen row of a result: a file with its folder, or
// a match with its line below it. The last row is the space to the next one.
func (s *Screen) paintPhoneRow(buf *surface.CellBuffer, x, y, width int, item ui.VirtItem, row displayRow, line int, tokens *ui.TokenSet) {
	bg := tokens.Color(ui.ColorPopupBg)
	if item.Marked() {
		bg = tokens.Color(ui.ColorSelection)
	}
	ui.FillRect(buf, 0, 0, ui.Rect{X: x, Y: y, W: width, H: 1}, cell.BlankCell(bg))
	if line >= phoneRowH-1 {
		return
	}
	if line == 0 {
		defer ui.LeadTitle(buf, x+phoneTextX, y, x+width)
	}
	fg, muted, accent := tokens.Color(ui.ColorFg), tokens.Color(ui.ColorMuted), tokens.Color(ui.ColorAccent)
	end := x + width
	below := func(text string) {
		buf.WriteString(x+phoneTextX, y, rendering.TruncateVisual(text, max(0, width-phoneTextX), "…"), muted, bg, 0)
		ui.LeadNote(buf, x+phoneTextX, y, x+width)
	}
	icon := func(name string) {
		if s.th.Tree.Config.ShowIcons {
			if glyph := s.icons.ResolveIcon(name, false, false, false).Icon; glyph != "" {
				ui.PaintIcon(buf, x, y, glyph, muted, bg, true, true)
			}
		}
	}
	if row.kind == rowHeader {
		g := s.groups[row.group]
		name, folder := baseName(g.rel), folderName(g.rel)
		if line == 1 {
			below(folder)
			return
		}
		icon(name)
		chevron := ui.AccordionChevron(tokens, !s.collapsed[g.path])
		end -= rendering.VisibleWidth(chevron)
		buf.WriteString(end, y, chevron, muted, bg, 0)
		count := itoa(len(g.rows))
		end -= rendering.VisibleWidth(count) + 1
		buf.WriteString(end, y, count, muted, bg, 0)
		writeClipped(buf, x+phoneTextX, end-1, y, name, fg, bg, cell.AttrBold)
		return
	}
	r := s.results[row.result]
	switch {
	case s.mode == ModeFiles && line == 1:
		below(folderName(r.RelativePath))
	case s.mode == ModeFiles:
		name, positions := nameOnlyRowText(r)
		icon(name)
		writeHighlightedClipped(buf, x+phoneTextX, end, y, name, positions, fg, accent, bg, 0, cell.AttrBold)
	case line == 1:
		below(phonePlace(r))
	case r.NameOnly:
		name, positions := nameOnlyRowText(r)
		writeHighlightedClipped(buf, x+phoneTextX, end, y, name, positions, fg, accent, bg, 0, cell.AttrBold)
	default:
		writeHighlightedFrom(buf, x+phoneTextX, end, y, item.Detail, lineHighlights(r), row.indent, fg, accent, bg, 0, cell.AttrBold)
	}
}

// phonePlace says where a match is.
func phonePlace(r fileio.ProjectSearchMatch) string {
	switch {
	case r.NameOnly:
		return "File name"
	case r.FuzzyOnly:
		return "Line " + strconv.Itoa(r.Line) + " · similar"
	}
	return "Line " + strconv.Itoa(r.Line)
}

// folderName is the folder of a relative path, or the project folder's own
// place for a file at its top.
func folderName(rel string) string {
	if before, _, ok := strings.CutLast(rel, "/"); ok {
		return before
	}
	return "Project folder"
}
