package backgroundjobs

import (
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
)

// A phone has no room for the columns of the table. Each job is a touch row
// there: its state as an icon, its command, and its state, agent and time in
// words below it. A running job has Stop at the end of its row. A tap opens
// the output and a long press opens the row's menu.

const (
	phonePitch   = ui.PhoneNotedRows
	phoneTextCol = ui.PhoneLabelCol - ui.PhoneMargin
)

// noJobs is the page without jobs.
var noJobs = ui.EmptyState{Icon: ui.JobsIcon, Title: "No background jobs", Hint: "Commands that agents leave running show here."}

func (s *Screen) layoutPhone(ctx ui.LayoutContext, rect ui.Rect) {
	s.capacity = max(1, rect.H/phonePitch)
	s.first = max(0, min(s.first, len(s.rows)-s.capacity))
	s.statuses, s.children = s.statuses[:0], s.children[:0]
	s.columns, s.rules = columnLayout{}, nil
	s.buttonJobs = make(map[ui.ComponentID]Job)
	controls := make(map[ui.ComponentID]*rowControl)
	s.visibleArc = false
	for i, job := range s.rows[s.first:min(len(s.rows), s.first+s.capacity)] {
		s.statuses = append(s.statuses, describeStatus(job))
		s.visibleArc = s.visibleArc || showsArc(job)
		if job.Status != "running" || rect.W < 4*ui.PhoneIconCols || s.marks.Count() > 0 {
			continue
		}
		control := s.placeControl(ctx, controls, controlTerminate, columnTerminate, i, job, terminateLabel,
			ui.Rect{X: rect.W - ui.PhoneIconCols, Y: i * phonePitch, W: ui.PhoneIconCols, H: phonePitch})
		control.button.SetIcon(stopIcon, 0)
	}
	s.controls = controls
	s.page.Begin(s.ID(), s.tokens)
	s.page.End()
	s.mounted = append(s.mounted[:0], s.children...)
}

func (s *Screen) paintPhone(buf *surface.CellBuffer, x, y, frame int, bg cell.Color) {
	r := s.Bounds()
	fg, muted := s.tokens.Color(ui.ColorFg), s.tokens.Color(ui.ColorMuted)
	for i, status := range s.statuses {
		job, top := s.rows[s.first+i], y+i*phonePitch
		room, fill := r.W-phoneTextCol, bg
		if s.controls[s.controlID(controlTerminate, job)] != nil {
			room -= ui.PhoneIconCols + 1
		}
		if s.marks.Has(jobKey(job)) {
			fill = s.tokens.Color(ui.ColorSelection)
			ui.PaintRoundedRect(buf, x, top, ui.Rect{X: -1, W: r.W + 2, H: phonePitch}, fill, bg, s.tokens)
		}
		glyph, ink, attr := s.statusGlyph(job, frame)
		if ui.IsLargeIcon(glyph) {
			ui.PaintIcon(buf, x, top+1, glyph, ink, fill, true, true)
		} else {
			buf.WriteString(x, top+1, glyph, ink, fill, attr)
		}
		parts := []string{status.text}
		if s.ID() == workspaceID && job.OwnerName != "" {
			parts = append(parts, rendering.SanitizeForTerminal(job.OwnerName))
		}
		parts = append(parts, s.durationLabel(job))
		buf.WriteString(x+phoneTextCol, top+1, rendering.TruncateVisual(rendering.SanitizeForTerminal(job.Command), max(0, room), "…"), fg, fill, 0)
		buf.WriteString(x+phoneTextCol, top+2, rendering.TruncateVisual(strings.Join(parts, " · "), max(0, room), "…"), muted, fill, 0)
		s.tokens.OffsetLine(buf, x+phoneTextCol, top+1, x+phoneTextCol+room, ui.LeadTitle)
		s.tokens.OffsetLine(buf, x+phoneTextCol, top+2, x+phoneTextCol+room, ui.LeadNote)
	}
}

// handlePhone gives a finger's scroll and tap their phone meaning. It reports
// false for the events that a phone handles as a desktop does.
func (s *Screen) handlePhone(ctx ui.EventContext, event ui.Event) (ui.EventResult, bool) {
	switch {
	case event.Kind == ui.EventMouseWheel:
		first := max(0, min(s.first+s.wheel.Items(event, phonePitch), len(s.rows)-s.capacity))
		if first == s.first {
			return ui.EventResult{Handled: true}, true
		}
		s.first = first
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}, true
	case event.Kind != ui.EventMouseClick:
		return ui.EventResult{}, false
	}
	job, ok := s.JobAtRow(ctx.LocalY)
	switch {
	case !ok:
		return ui.EventResult{Handled: true}, true
	case event.MouseClick.Button != tea.MouseLeft:
		return ui.EventResult{Handled: true, Action: s.menuAction(job)}, true
	case s.marks.Count() > 0:
		s.marks.Toggle(jobKey(job))
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}, true
	}
	return ui.EventResult{Handled: true, Action: &ui.Action{ID: ActionOutput, Payload: OutputRequest{Target: s, Job: job}}}, true
}
