package chatprojection

import (
	"strings"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/ui"
	"crude/types/conversation"
	"crude/types/statuscenter"
)

// last_action.go joins the action that an agent finished with the one it does
// now, in the strip of the compact view. The strip says what runs, with the
// tide over it, and behind it, quiet, what was done just before.

// lastStep is the call that ended last in this turn.
type lastStep struct {
	Text   string
	Failed bool
}

// lastWork remembers the words of the call that ended last, so a frame does not
// read its arguments again.
type lastWork struct {
	message, status string
	step            lastStep
}

func (r *Renderer) lastStepOf(msg *conversation.ChatMessage) lastStep {
	if r.lastWork.message == msg.InternalID && r.lastWork.status == msg.ToolStatus {
		return r.lastWork.step
	}
	title, _ := briefTitle(*msg, renderContext{phase: r.phase, projectPaths: r.projectPaths, tokens: r.Tokens()})
	step := lastStep{Text: stripText(title.Action + " " + title.Operand), Failed: title.Failed}
	r.lastWork = lastWork{message: msg.InternalID, status: msg.ToolStatus, step: step}
	return step
}

// leadIcon is the icon at the start of a compact strip: the kind of the call
// that runs, or else who the agent waits for, or that it thinks. The words of
// every state then start in one column.
func (s *ActivityStrip) leadIcon() RowSpan {
	icon, role := ui.AgentIcon, ui.ColorActivityText
	switch phase := s.source.Status.Phase; {
	case phase == statuscenter.AgentRetrying, phase == statuscenter.AgentRecovering, s.source.CompactionPhase == "compaction_retrying", s.source.Status.NeedsAction:
		icon, role = ui.WarningIcon, ui.ColorWarning
	case s.source.CompactionPhase != "":
		icon = ui.UsageIcon
	case phase == statuscenter.AgentThinking:
		icon = workIcons[workThought]
	case s.stepped:
		icon = s.step.Icon
	case phase == statuscenter.AgentResponding:
		icon = workIcons[workMessage]
	default:
		if logo := s.tokens.ModelLogo(s.source.Status.ModelID); logo != "" {
			icon.Nerd = logo
		}
	}
	if icon.Text == "" {
		icon.Text = "●"
	}
	return iconSpan(icon, s.nerd, role)
}

// withLast adds the call that ended last behind the current one, if there is
// room for enough of it. now is the columns of the current action.
func (s *ActivityStrip) withLast(line PaintLine) (PaintLine, int) {
	now := line.VisibleWidth()
	last := s.step.Last
	if last.Text == "" {
		return line, now
	}
	const gap, least = 3, 12
	glyph, role := ui.CheckIcon.ForFont(s.nerd), ui.ColorMuted
	if last.Failed {
		glyph, role = ui.ErrorIcon.ForFont(s.nerd), ui.ColorError
	}
	mark := glyph + ui.IconSpace(glyph)
	quiet := func(role ui.SemanticColor) cell.Color { // it is over
		return s.tokens.Color(role).Blend(s.tokens.Color(ui.ColorBg), .3)
	}
	room := s.width - now - gap - rendering.VisibleWidth(mark)
	if room < least {
		return line, now
	}
	line.Spans = append(append([]RowSpan(nil), line.Spans...),
		RowSpan{Text: strings.Repeat(" ", gap), Role: ui.ColorMuted},
		RowSpan{Text: mark, FGColor: quiet(role), FGSet: true},
		RowSpan{Text: rendering.TruncateVisual(last.Text, room, "…"), FGColor: quiet(ui.ColorMuted), FGSet: true})
	return line, now
}

// live is the row of the compact view at frame.
func (s *ActivityStrip) live(line PaintLine, frame int, forward bool) ActivityLine {
	line.Spans = append([]RowSpan{s.leadIcon()}, line.Spans...)
	line, now := s.withLast(line)
	return ActivityLine{PaintLine: line, TextTide: true, Now: now, TideCenter: s.tide.Advance(frame, now, forward)}
}
