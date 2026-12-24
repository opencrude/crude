package localhistory

import (
	"strings"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
	"crude/workspace/localhistory"
)

// On a phone the Restore preview is a sheet: the question, the files as touch
// rows, the changes of one file, then the decision. The check box of a row
// chooses the file, and the rest of the row shows its changes.

// phoneFileRows is the height of one file with its detail.
const phoneFileRows = ui.PhoneTargetRows + 1

// setPhone gives the files their phone rows or their desktop rows.
func (s *Screen) setPhone(on bool) {
	if s.phone == on {
		return
	}
	s.phone = on
	s.bar.SetShowRule(!on)
	s.rebuildPlan()
}

// phoneRow is a file that the restore changes: its check box, its name, then
// what happens to it.
func (s *Screen) phoneRow(row ui.ListItem, c localhistory.Change) ui.ListItem {
	chosen := s.selected[c.Path]
	row.Icon, row.IconTone, row.FilePath = ui.ChoiceMark(s.tokens, true, chosen), ui.ColorMuted, ""
	if chosen {
		row.IconTone = ui.ColorAccent
	}
	row.Label = baseName(c.Path)
	if folder := strings.TrimSuffix(c.Path, row.Label); folder != "" {
		row.Detail += " · " + strings.TrimSuffix(folder, "/")
	}
	return row
}

// phoneText is the question and the detail in lines.
func (s *Screen) phoneText(width int) (question, detail []string, role ui.SemanticColor) {
	q, d, role := s.text()
	question = rendering.WordWrap(q, max(1, width))
	if d != "" {
		detail = rendering.WordWrap(d, max(1, width))
	}
	return question, detail, role
}

// measurePhone is the whole sheet for a review, and only the rows that a
// message and its buttons need.
func (s *Screen) measurePhone(ctx ui.LayoutContext, cs ui.Constraints) ui.Size {
	s.setPhone(true)
	h := cs.MaxH
	if !s.loading && (s.plan == nil || len(s.plan.Changes) == 0) {
		question, detail, _ := s.phoneText(cs.MaxW)
		h = len(question) + len(detail) + 1 + s.bar.HeightAt(ctx, cs.MaxW, cs.MaxH)
	}
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: h})
}

func (s *Screen) layoutPhone(ctx ui.LayoutContext, width, height int) {
	barH := min(height, s.bar.HeightAt(ctx, width, height))
	s.bar.Layout(ctx, ui.Rect{Y: height - barH, W: width, H: barH})
	question, detail, _ := s.phoneText(width)
	y, bottom := len(question)+len(detail), height-barH-1
	if s.plan == nil || len(s.plan.Changes) == 0 || bottom-y < phoneFileRows {
		return
	}
	files := len(s.plan.Changes)
	list := ui.Rect{Y: y, W: width, H: min(files*phoneFileRows, max(phoneFileRows, (bottom-y)/2/phoneFileRows*phoneFileRows))}
	s.list.Layout(ctx, list)
	if s.listBar.NeededForViewport(list.H) {
		s.listBar.Layout(ctx, ui.Rect{X: width - 1, Y: list.Y, W: 1, H: list.H})
	}
	y += list.H + 1
	if files > 1 {
		s.diffTitleY = y
		y++
	}
	s.diff.Layout(ctx, ui.Rect{Y: y, W: width, H: max(0, bottom-y)})
}

func (s *Screen) paintPhone(buf *surface.CellBuffer, x, y, width int, bg cell.Color) {
	question, detail, role := s.phoneText(width)
	for i, line := range question {
		buf.WriteString(x, y+i, line, s.tokens.Color(ui.ColorFg), bg, cell.AttrBold)
	}
	for i, line := range detail {
		buf.WriteString(x, y+len(question)+i, line, s.tokens.Color(role), bg, 0)
	}
	if c, ok := s.selectedChange(); ok && s.diffTitleY > 0 {
		buf.WriteString(x, y+s.diffTitleY, truncate("Changes in "+baseName(c.Path), width), s.tokens.Color(ui.ColorMuted), bg, 0)
	}
}

// phoneCheckCols is the part of a row, from its start, that belongs to the
// check box.
const phoneCheckCols = ui.PhoneLabelCol - ui.PhoneMargin
