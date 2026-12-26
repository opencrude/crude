package shellchat

import (
	"fmt"

	"crude/tui/cell"
	"crude/tui/chatprojection"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
)

// activityAction uses the native button's input, focus and semantic
// activation while keeping the activity strip's styled text projection.
type activityAction[T comparable] struct {
	*ui.Button
	owner      *Screen
	line       chatprojection.ActivityLine
	payload    T
	generation uint64
}

func (b *activityAction[T]) update(line chatprojection.ActivityLine, payload T) {
	if b.payload != payload {
		b.generation++
	}
	b.line, b.payload = line, payload
}

func (b *activityAction[T]) ControlEditGeneration() uint64 { return b.generation }
func (b *activityAction[T]) WheelTarget() ui.ComponentID   { return b.owner.ID() }

func (b *activityAction[T]) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	r := b.Bounds()
	if r.Empty() {
		return
	}
	t := b.owner.tokens
	state := ui.ResolveControlState(false, ctx.Focused, false, false, ctx.Hovered)
	_, bg, _ := ui.LinkStateColors(t, cell.NoColor, cell.NoColor, 0, state)
	b.line.Paint(buf, ox+r.X, oy+r.Y, r.W, t, nil, bg)
}

func (b *activityAction[T]) handle(result ui.EventResult) ui.EventResult {
	if result.Action != nil {
		b.owner.ResetWheelGesture()
		result.Action.Payload = b.payload
		result.Invalidate |= ui.InvalidateLayout
	}
	return result
}

func (b *activityAction[T]) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	return b.handle(b.Button.Handle(ctx, evt))
}

func (b *activityAction[T]) HandleControl(ctx ui.EventContext, op ui.ControlOperation) (ui.EventResult, error) {
	result, err := b.Button.HandleControl(ctx, op)
	return b.handle(result), err
}

// ReviewAction opens the recorded edits for one finished turn.
const ReviewAction = "shellchat.review"

// TurnReview binds the counts to the exact agent and turn shown on screen.
type TurnReview struct {
	SessionID, AgentID, RunID, MessageID string
	Files, Added, Removed                int
	Partial, Failed                      bool
}

// SetTurnReview retains the action for the right side of the activity row.
func (s *Screen) SetTurnReview(review TurnReview) { s.reviewData = review }

func (s *Screen) layoutReview(ctx ui.LayoutContext, width int) int {
	r := s.reviewData
	if s.activity.Active || r.AgentID == "" || r.AgentID != s.agentID || r.Files == 0 && !r.Failed || width < 12 {
		return width
	}
	label := fmt.Sprintf("Review %d files", r.Files)
	if r.Files == 1 {
		label = "Review 1 file"
	}
	if r.Failed {
		label = "Retry review"
	}
	var added, removed string
	if r.Added > 0 || r.Removed > 0 {
		added = fmt.Sprintf("  +%d", r.Added)
		removed = fmt.Sprintf(" -%d", r.Removed)
	}
	if r.Partial {
		label += " · text only"
	}
	maxW := width - 6
	if rendering.VisibleWidth(label+added+removed) > maxW {
		label = "Review"
		if r.Failed {
			label = "Retry"
		} else if r.Partial {
			label = "Review*"
		}
	}
	if rendering.VisibleWidth(label+added+removed) > maxW {
		added, removed = "", ""
	}
	if rendering.VisibleWidth(label) > maxW {
		label = "Review"
	}
	line := chatprojection.ActivityLine{Spans: []chatprojection.RowSpan{{Text: label, Role: ui.ColorAccent2}}}
	if added != "" {
		line.Spans = append(line.Spans, chatprojection.RowSpan{Text: added, Role: ui.ColorDiffAddition}, chatprojection.RowSpan{Text: removed, Role: ui.ColorDiffDeletion})
	}
	w := line.VisibleWidth()
	s.review.SetLabel(line.PlainText())
	s.review.update(line, r)
	s.review.Layout(ctx, ui.Rect{X: s.layout.padLR + width - w, Y: s.height - 1, W: w, H: 1})
	return width - w - 1
}

// SetStopTarget binds the activity row to the exact turn it can stop.
func (s *Screen) SetStopTarget(target string) { s.stopTarget = target }

func (s *Screen) layoutStop(ctx ui.LayoutContext, width int) int {
	if s.stopTarget == "" {
		return width
	}
	icon := ui.ActionIcon{Nerd: "\uf04d", Text: "Stop"}
	nerd := s.tokens.NerdFont()
	label := icon.Prefix(nerd, "Stop")
	if rendering.VisibleWidth(label)+8 > width {
		label = icon.ForFont(nerd)
	}
	w := rendering.VisibleWidth(label) + 2
	if w+2 > width {
		return width
	}
	style := ui.SpanStyle{Surface: ui.ColorBg, Ink: ui.ColorError, PadLeft: 1, Bold: true, Tooltip: "Stop current run"}
	s.runActions.Place(ctx, ui.Rect{X: s.layout.padLR + width - w, Y: s.height - 1, W: w, H: 1}, label, "chat.stop", s.stopTarget, style)
	return width - w - 1
}

// SetShellAccess binds the status action to the grant the user can see.
func (s *Screen) SetShellAccess(target, label string) { s.accessTarget, s.accessLabel = target, label }

func (s *Screen) layoutAccess(ctx ui.LayoutContext, width int) int {
	if s.accessTarget == "" || width < 3 {
		return width
	}
	label := ui.WarningIcon.ForFont(s.tokens.NerdFont()) + " " + s.accessLabel
	if rendering.VisibleWidth(label)+2 > width {
		label = ui.WarningIcon.ForFont(s.tokens.NerdFont())
	}
	w := rendering.VisibleWidth(label) + 2
	if w > width {
		return width
	}
	style := ui.SpanStyle{Surface: ui.ColorBg, Ink: ui.ColorWarning, PadLeft: 1, Bold: true, Tooltip: "Review or revoke shell access"}
	s.runActions.Place(ctx, ui.Rect{X: s.layout.padLR + width - w, Y: s.height - 1, W: w, H: 1}, label, "chat.access", s.accessTarget, style)
	return max(0, width-w-1)
}

// SetReadTarget binds the shared action strip to an exact reply.
func (s *Screen) SetReadTarget(target string) { s.readTarget = target }

func (s *Screen) layoutReadAloud(ctx ui.LayoutContext, width int) int {
	if s.readTarget == "" || s.activity.Active {
		return width
	}
	icon := ui.ActionIcon{Nerd: "\uf028", Text: "Read"}
	label := icon.Prefix(s.tokens.NerdFont(), "Read aloud")
	if rendering.VisibleWidth(label)+5 > width {
		label = icon.ForFont(s.tokens.NerdFont())
	}
	w := rendering.VisibleWidth(label) + 2
	if w > width {
		return width
	}
	style := ui.SpanStyle{Surface: ui.ColorBg, Ink: ui.ColorAccent2, PadLeft: 1, Tooltip: "Read the last reply aloud"}
	s.runActions.Place(ctx, ui.Rect{X: s.layout.padLR + width - w, Y: s.height - 1, W: w, H: 1}, label, "chat.read-aloud", s.readTarget, style)
	return max(0, width-w-1)
}
