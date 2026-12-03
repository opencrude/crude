package shellchat

import (
	"crude/tui/cell"
	"crude/tui/chatprojection"
	"crude/tui/surface"
	"crude/tui/ui"
)

// reasoningAction uses the native button's input, focus and semantic
// activation while keeping the reasoning preview's styled text projection.
type reasoningAction struct {
	*ui.Button
	owner      *Screen
	line       chatprojection.PaintLine
	payload    chatprojection.ChatTogglePayload
	generation uint64
}

func (b *reasoningAction) update(line chatprojection.PaintLine, payload chatprojection.ChatTogglePayload) {
	if b.payload != payload {
		b.generation++
	}
	b.line, b.payload = line, payload
}

func (b *reasoningAction) ControlEditGeneration() uint64 { return b.generation }
func (b *reasoningAction) WheelTarget() ui.ComponentID   { return b.owner.ID() }

func (b *reasoningAction) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	r := b.Bounds()
	if r.Empty() {
		return
	}
	t := b.owner.tokens
	state := ui.ResolveControlState(false, ctx.Focused, false, false, ctx.Hovered)
	_, bg, _ := ui.LinkStateColors(t, cell.NoColor, cell.NoColor, 0, state)
	chatprojection.PaintLineAtBackground(buf, ox+r.X, oy+r.Y, r.W, b.line, t, 0, 0, bg)
}

func (b *reasoningAction) handle(result ui.EventResult) ui.EventResult {
	if result.Action != nil {
		b.owner.ResetWheelGesture()
		result.Action.Payload = b.payload
		result.Invalidate |= ui.InvalidateLayout
	}
	return result
}

func (b *reasoningAction) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	return b.handle(b.Button.Handle(ctx, evt))
}

func (b *reasoningAction) HandleControl(ctx ui.EventContext, op ui.ControlOperation) (ui.EventResult, error) {
	result, err := b.Button.HandleControl(ctx, op)
	return b.handle(result), err
}
