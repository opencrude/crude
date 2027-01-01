package chatprojection

import (
	"fmt"
	"slices"
	"time"

	"crude/tui/rendering"
	"crude/tui/tools"
	"crude/tui/ui"
	"crude/types/conversation"
	"crude/types/statuscenter"
)

// LiveStep is the call an agent runs now, for the activity strip: the icon of
// its kind and what it does, such as "Reading server.go". It comes from the
// call itself, so it costs no model output.
type LiveStep struct {
	Icon            ui.ActionIcon
	Action, Operand string
	More            int // other calls that run at the same time
	Since           time.Time
	Last            lastStep // the call that ended last in this turn
}

// longStepSeconds is when a running call says how long it takes.
const longStepSeconds = 3

// LiveStep returns the newest running call and the call that ended last in the
// turn, or a zero step.
func (r *Renderer) LiveStep() LiveStep {
	var step LiveStep
	// Running calls are the newest rows; an older one is not worth a walk
	// over a long turn on every frame.
	recent := r.activityFlat[max(0, len(r.activityFlat)-128):]
	for _, msg := range slices.Backward(recent) {
		if msg.Role == conversation.RoleUser && !msg.WaitingAtTail() && !isCollaborationRow(msg) {
			break // the turn starts here
		}
		if msg.Role != conversation.RoleTool || msg.ToolName == "question" {
			continue
		}
		if !activityRunning(msg) {
			if step.Last.Text == "" && r.brief && msg.SubPaneID == "" {
				step.Last = r.lastStepOf(msg)
			}
			continue
		}
		if step.Action != "" {
			step.More++
			continue
		}
		state, phase, _, _ := toolTitleState(*msg, r.phase)
		if r.brief && phase == conversation.ToolPreviewPreparing {
			phase = conversation.ToolPreviewStreaming // one action from its first word to its result
		}
		title := tools.BuildToolTitle(state, phase)
		step.Icon = workIcons[workKindOf(msg)]
		step.Action = rendering.SanitizeForTerminal(title.Action)
		step.Operand = stripText(tools.ToolOperand(ui.FileLabels{Paths: r.projectPaths}, msg, title.Operand))
		step.Since = msg.ToolStartTime
	}
	return step
}

// stepLine is the row of the call in progress, with the place in the plan. The
// full view shows calls in the transcript, so its strip keeps the whole plan.
func (s *ActivityStrip) stepLine(source statuscenter.AgentActivityView) (PaintLine, bool) {
	plan := source.Active && livePlan(source.Plan)
	if !source.Active || s.step.Action == "" || plan && !s.brief {
		return PaintLine{}, false
	}
	var end []RowSpan
	if s.step.More > 0 {
		end = append(end, RowSpan{Text: fmt.Sprintf(" · %d more", s.step.More), Role: ui.ColorActivityText})
	}
	if plan && source.Plan.Total > 0 {
		end = append(end, RowSpan{Text: fmt.Sprintf(" · %d/%d done", source.Plan.Completed, source.Plan.Total), Role: ui.ColorActivityText})
	}
	var spans []RowSpan
	if !s.brief {
		spans = append(spans, iconSpan(s.step.Icon, s.nerd, ui.ColorActivityText))
	}
	spans = append(spans, RowSpan{Text: s.step.Action, Role: ui.ColorActivityText})
	if s.step.Operand != "" {
		room := s.words - spansWidth(spans) - spansWidth(end) - 1
		if room < 6 && len(end) > 1 {
			end = end[:1]
			room = s.words - spansWidth(spans) - spansWidth(end) - 1
		}
		if room > 0 {
			spans = append(spans, RowSpan{Text: " " + rendering.TruncateVisual(s.step.Operand, room, "…"), Role: ui.ColorActivityText})
		}
	}
	return PaintLine{Spans: append(spans, end...)}, true
}
