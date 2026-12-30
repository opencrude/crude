package question

import (
	"fmt"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/ui"
)

// This file owns the dedicated answer controls for the question deck: the
// stacked option rows and the focus gates that give each pane its Tab/Esc
// policy. The write-in is the shared composer (composer.go). Nothing here
// touches the shared form field types; the deck composes existing shared
// primitives instead.

const (
	// OptionsID is the focusable wrapped question/choice reader and final review.
	OptionsID ui.ComponentID = "session-question/options"
	// InputID is the free-text write-in prompt area under the option rows.
	InputID ui.ComponentID = "session-question/input"
)

// Focus actions emitted by the gates. The screen resolves them so entering
// the action bar can also seed its first/last button.
const (
	focusForwardAction  = "question.focus.forward"
	focusBackwardAction = "question.focus.backward"
	railFocusAction     = "question.rail.focus"
	// writeAction moves from the choices into the write-in; its payload is
	// text typed on a choice, which the write-in receives.
	writeAction = "question.write"
	// lastChoiceAction moves from the write-in back up to the last choice.
	lastChoiceAction = "question.rows.last"
	// confirmAction is Enter on a row. Space and clicks activate the row.
	confirmAction = "question.option.confirm"
)

// focusGate wraps a retained control and carries the pane's canonical focus
// ID. Arrow keys, Enter, and editing keys pass straight through to the child;
// Tab/Shift+Tab become forward/backward focus actions and Esc climbs the
// deck's escape ladder one level at a time (input → rows → rail → cancel), so
// leaving the write-in never denies the whole tool in a single keystroke.
type focusGate struct {
	ui.Base
	child      ui.Component
	next       ui.ComponentID
	prev       ui.ComponentID
	escAction  string // action emitted on Esc; "" focuses the rail
	escPayload any
}

func newFocusGate(id ui.ComponentID, child ui.Component, next, prev ui.ComponentID, escAction string, escPayload any) *focusGate {
	return &focusGate{
		Base:       ui.NewBase(id),
		child:      child,
		next:       next,
		prev:       prev,
		escAction:  escAction,
		escPayload: escPayload,
	}
}

func (g *focusGate) Measure(ctx ui.LayoutContext, cs ui.Constraints) ui.Size {
	return g.child.Measure(ctx, cs)
}

// Layout mirrors the gate rect onto the child in parent-local space; the
// child keeps a zero-origin rect so delegated paint/hit math stays aligned.
func (g *focusGate) Layout(ctx ui.LayoutContext, r ui.Rect) {
	g.SetBounds(r)
	g.child.Layout(ctx, ui.Rect{X: 0, Y: 0, W: r.W, H: r.H})
}

func (g *focusGate) Paint(buf *surface.CellBuffer, originX, originY int, ctx ui.PaintContext) {
	// Framework contract: Paint receives the PARENT's origin; this component
	// adds its own bounds (exactly like List/TextField/railDivider do) before
	// delegating to the wrapped control, whose own bounds sit at zero.
	r := g.Bounds()
	g.child.Paint(buf, originX+r.X, originY+r.Y, ctx)
}

func (g *focusGate) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if evt.IsKey() {
		switch evt.Key.Code {
		case tea.KeyTab:
			if evt.Key.Mod.Contains(tea.ModShift) {
				return focusTargetResult(g.prev, false)
			}
			return focusTargetResult(g.next, true)
		case tea.KeyEsc:
			if result := g.child.Handle(ctx, evt); result.Handled {
				return result
			}
			action := g.escAction
			if action == "" {
				action = railFocusAction
			}
			return ui.EventResult{Handled: true, Action: &ui.Action{ID: action, Payload: g.escPayload}, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
		}
	}
	return g.child.Handle(ctx, evt)
}

func (g *focusGate) Semantics() ui.Semantics { return g.child.Semantics() }

// PointerTextSelectable follows the wrapped control.
func (g *focusGate) PointerTextSelectable(x, y int) bool {
	source, ok := g.child.(ui.PointerTextSource)
	return ok && source.PointerTextSelectable(x, y)
}

func (g *focusGate) CancelPointerCapture() {
	if child, ok := g.child.(ui.PointerCaptureCanceller); ok {
		child.CancelPointerCapture()
	}
}

// TextEditor exposes the wrapped control's editor so a context menu inside the
// gate's pane can copy or cut it (TextEditorProvider). The gate owns the pane's
// rect; the child keeps a zero-origin rect, so the editor spans the whole gate.
func (g *focusGate) TextEditor() ui.TextClipboardTarget {
	return ui.TextClipboardTargetIn(g.child)
}

// PickableText is the text of the wrapped control, which has the gate's cells.
func (g *focusGate) PickableText() ui.PickableText {
	switch child := g.child.(type) {
	case ui.PickableText:
		return child
	case ui.PickableTextProvider:
		return child.PickableText()
	}
	return nil
}

var _ ui.Component = (*focusGate)(nil)

// optionItems builds the stacked answer rows, one per option. The write-in
// directly below them is the last choice. Choice state rides the icon column
// (single ○/●, multiple [ ]/[x]) while the shared list row colors carry the
// highlight.
func optionItems(tokens *ui.TokenSet, item Item, choices []string) []ui.ListItem {
	if len(item.Options) == 0 {
		return nil
	}
	chosen := make(map[string]bool, len(choices))
	for _, id := range choices {
		chosen[id] = true
	}
	items := make([]ui.ListItem, 0, len(item.Options))
	for index, option := range item.Options {
		id := fmt.Sprintf("option:%d", index)
		items = append(items, ui.ListItem{
			ID:      id,
			Label:   option,
			Icon:    ui.ChoiceMark(tokens, item.Multiple, chosen[id]),
			Active:  chosen[id],
			Payload: id,
		})
	}
	return items
}

// focusTargetResult asks the screen to move deck focus. Direction matters only
// when the target is the action bar (first vs last button seeding).
func focusTargetResult(target ui.ComponentID, forward bool) ui.EventResult {
	id := focusBackwardAction
	if forward {
		id = focusForwardAction
	}
	return ui.EventResult{
		Handled:    true,
		Action:     &ui.Action{ID: id, Payload: target},
		Invalidate: ui.InvalidateFocus | ui.InvalidatePaint,
	}
}
