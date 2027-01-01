package problems

import (
	"fmt"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
)

// A phone shows the problems as touch rows: the search bar, one row of
// counts, then each file and each of its problems with room for a finger.
// Refresh and the language settings are in the app bar's menu (PhoneMenu). A problem shows its whole message with its place below it, and
// one tap opens it. The projection stays one entry per screen row, so
// painting, selection and pointing share it as on a desktop.

// Rows of the phone page above the list: the search bar, the gap between two
// groups, then the counts. The first file's own blank line follows.
const (
	phoneCountsRow = ui.PhoneTargetRows + ui.PhoneGroupGap
	phoneListTop   = phoneCountsRow + 1
)

// rowPart says what a screen row of a phone shows.
type rowPart uint8

const (
	partText  rowPart = iota // a file, or a line of a message
	partPlace                // the line and the source below a message
	partBlank                // space inside a touch target
)

// phoneTextX is the column of names and messages after their icon.
const phoneTextX = ui.PhoneLabelCol - ui.PhoneMargin

func (s *Screen) appendPhoneFile(group int) {
	for line, part := range []rowPart{partBlank, partText, partBlank} {
		s.rows = append(s.rows, row{group: group, problem: -1, line: line, part: part})
	}
}

func (s *Screen) appendPhoneProblem(group, problem int, p Problem, width int) {
	// As tall as every two-line row: a blank row, the message, its place and
	// a blank row.
	lines := s.wrapMessage(p.Message, max(1, width-phoneTextX))
	s.rows = append(s.rows, row{group: group, problem: problem, line: -1, part: partBlank})
	for line, text := range lines {
		s.rows = append(s.rows, row{group: group, problem: problem, line: line, text: text})
	}
	s.rows = append(s.rows,
		row{group: group, problem: problem, line: len(lines), part: partPlace},
		row{group: group, problem: problem, line: len(lines) + 1, part: partBlank})
}

// PhoneMenu implements ui.PhoneMenu.
func (s *Screen) PhoneMenu() []ui.ActionBarButton {
	var menu []ui.ActionBarButton
	if s.model.Refresh {
		menu = append(menu, ui.ActionBarButton{Label: refreshLabel, Action: RefreshAction, Enabled: true})
	}
	if status := s.model.Status; status.Action != "" && status.ActionLabel != "" {
		menu = append(menu, ui.ActionBarButton{Label: status.ActionLabel, Action: statusAction, Enabled: true})
	}
	return menu
}

func (s *Screen) layoutPhone(ctx ui.LayoutContext, r ui.Rect) {
	s.filter.Layout(ctx, ui.Rect{W: r.W, H: min(ui.PhoneTargetRows, r.H)})
	s.refresh.Layout(ctx, ui.Rect{}) // PhoneMenu has them
	s.link.Layout(ctx, ui.Rect{})
	s.list.Layout(ctx, ui.Rect{Y: min(phoneListTop, r.H), W: r.W, H: max(0, r.H-phoneListTop)})
	bar := ui.Rect{}
	if s.scrollbar.NeededForViewport(s.list.Bounds().H) {
		bar = ui.Rect{X: r.W - 1, Y: s.list.Bounds().Y, W: 1, H: s.list.Bounds().H}
	}
	s.scrollbar.Layout(ctx, bar)
}

// paintPhoneRow draws one screen row. A finger leaves no cursor behind.
func (l *list) paintPhoneRow(buf *surface.CellBuffer, x, y, width int, r row, bg cell.Color) {
	t := l.owner.tokens
	g := l.owner.groups[r.group]
	muted := t.Color(ui.ColorMuted)
	if r.part == partBlank {
		return
	}
	if r.problem < 0 {
		l.paintPhoneFile(buf, x, y, width, g, bg)
		return
	}
	p := g.problems[r.problem]
	if r.part == partPlace {
		place := fmt.Sprintf("Line %d, column %d", p.Line, p.Col)
		if tag := problemTag(p); tag != "" {
			place += " · " + tag
		}
		buf.WriteString(x+phoneTextX, y, rendering.TruncateVisual(place, max(0, width-phoneTextX), "…"), muted, bg, 0)
		l.owner.tokens.OffsetLine(buf, x+phoneTextX, y, x+width, ui.LeadNote)
		return
	}
	ink, mark := t.Color(ui.ColorFg), t.Color(severityRole(p.Severity))
	if p.Note != "" {
		ink = muted
	}
	if waiting(p) {
		mark = muted
	}
	if r.line == 0 {
		// A quiet mark: ten problems are not ten alarms.
		buf.WriteString(x, y, ui.DiagnosticGlyph(int(p.Severity)+1, t.NerdFont()), mark, bg, 0)
	}
	buf.WriteString(x+phoneTextX, y, rendering.TruncateVisual(r.text, max(0, width-phoneTextX), "…"), ink, bg, 0)
	l.owner.tokens.OffsetLine(buf, x, y, x+width, ui.LeadTitle) // with its mark
}

// paintPhoneFile draws a file as the other phone lists do: its large icon,
// its name and folder, then its counts and the chevron at the end.
func (l *list) paintPhoneFile(buf *surface.CellBuffer, x, y, width int, g group, bg cell.Color) {
	t := l.owner.tokens
	muted := t.Color(ui.ColorMuted)
	chevron := ui.AccordionChevron(t, !l.owner.collapsed[g.path])
	end := width - rendering.VisibleWidth(chevron)
	buf.WriteString(x+end, y, chevron, muted, bg, 0)
	end--
	for severity := len(g.counts) - 1; severity >= 0; severity-- {
		if count := g.counts[severity]; count > 0 {
			text := ui.DiagnosticCount(severity+1, count, t.NerdFont())
			end -= rendering.VisibleWidth(text)
			buf.WriteString(x+end, y, text, t.Color(severityRole(Severity(severity))), bg, 0)
			end -= 2
		}
	}
	status := g.wait
	if status == "" && g.unverified {
		status = "Not confirmed"
	}
	if status != "" {
		status = rendering.TruncateVisual(status, width/2, "…")
		end -= rendering.VisibleWidth(status)
		buf.WriteString(x+end, y, status, muted, bg, 0)
		end -= 2
	}
	ink := t.Color(ui.ColorFg)
	icon, iconInk := t.FileIcon(g.name)
	if g.wait != "" {
		ink, iconInk = muted, muted
	}
	col := 0
	if icon != "" {
		ui.PaintIcon(buf, x, y, icon, iconInk, bg, true, false)
		col = phoneTextX
	}
	at := buf.WriteString(x+col, y, rendering.TruncateVisual(g.name, max(0, end-col), "…"), ink, bg, cell.AttrBold) - x
	if g.folder != "" && at+2 < end {
		buf.WriteString(x+at+2, y, rendering.TruncateVisual(g.folder, end-at-2, "…"), muted, bg, 0)
	}
}
