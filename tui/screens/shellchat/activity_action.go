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

// RunControls binds the activity row to a specific turn and workspace jobs view.
type RunControls struct {
	StopTarget      string
	Jobs, Running   int
	Open, Attention bool
}

// SetRunControls updates the controls without adding a transcript row.
func (s *Screen) SetRunControls(run RunControls) { s.run = run }

func (s *Screen) layoutRunActions(ctx ui.LayoutContext, width int) int {
	r := s.run
	nerd := s.tokens.NerdFont()
	place := func(label, short, tip, id, target string, ink ui.SemanticColor, active bool) {
		if rendering.VisibleWidth(label)+8 > width {
			label = short
		}
		w := rendering.VisibleWidth(label) + 2
		if w+2 > width {
			return
		}
		style := ui.SpanStyle{Surface: ui.ColorBg, Ink: ink, PadLeft: 1, Bold: true, Tooltip: tip}
		if active {
			style.Surface = ui.ColorSelection
		}
		s.runActions.Place(ctx, ui.Rect{X: s.layout.padLR + width - w, Y: s.height - 1, W: w, H: 1}, label, id, target, style)
		width -= w + 1
	}
	if r.StopTarget != "" {
		icon := ui.ActionIcon{Nerd: "\uf04d", Text: "Stop"}
		place(icon.Prefix(nerd, "Stop"), icon.ForFont(nerd), "Stop current run", "chat.stop", r.StopTarget, ui.ColorError, false)
	}
	if r.Jobs > 0 {
		count := r.Running
		if count == 0 {
			count = r.Jobs
		}
		label := fmt.Sprintf("Jobs %d", count)
		if r.Running == 0 {
			label = fmt.Sprintf("Recent jobs %d", count)
		}
		ink := ui.ColorAccent2
		if r.Attention {
			ink = ui.ColorWarning
		}
		place(ui.TerminalIcon.Prefix(nerd, label), fmt.Sprintf("Jobs %d", count), "Background jobs", "chat.jobs", s.agentID, ink, r.Open)
	}
	return width
}
