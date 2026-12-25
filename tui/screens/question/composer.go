package question

import (
	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/input"
	"crude/tui/surface"
	"crude/tui/ui"
)

// ComposerAction carries a write-in's attachment gesture to the shell. The
// shell completes it off the UI thread for the exact draft named in the
// ComposerRequest, and drops it when that draft is gone.
const ComposerAction = "question.composer"

// ComposerRequest is the payload of ComposerAction.
type ComposerRequest struct {
	Screen   *Screen
	Composer *input.Model
	// Event is the composer's own attachment event: a large paste, a copied
	// fragment, a pending paste or Attach files.
	Event input.Event
	// Clipboard asks the shell to paste the system clipboard image-first
	// (Ctrl+V). ImageOnly is an empty terminal paste: only an image counts.
	Clipboard, ImageOnly bool
	// Open names an attachment chip the person opened.
	Open string
}

// ComposerFactory makes one question's write-in. The shell binds it to the
// composer configuration and to the attachment store of the session that
// asked, which can differ from the active session.
type ComposerFactory func() input.Model

// answerComposer mounts the current question's write-in: the shared composer
// engine in answer mode. Each question owns its own draft, attachments and
// undo history; this component only shows the current one.
type answerComposer struct {
	ui.Base
	screen *Screen
	model  *input.Model
}

func newAnswerComposer(screen *Screen) *answerComposer {
	return &answerComposer{Base: ui.NewBase(InputID), screen: screen}
}

func (a *answerComposer) bind(model *input.Model) { a.model = model }

// Value is the current draft text, chip labels included.
func (a *answerComposer) Value() string {
	if a.model == nil {
		return ""
	}
	return a.model.Value()
}

// BackgroundColor reports the write-in's fill; the deck paints it flat.
func (a *answerComposer) BackgroundColor() (cell.Color, bool) {
	if a.model == nil {
		return cell.NoColor, false
	}
	return a.model.TextEditor().BackgroundColor()
}

func (a *answerComposer) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	h := 1
	if a.model != nil {
		h = a.model.ShellHeight(cs.MaxW)
	}
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: h})
}

func (a *answerComposer) Layout(_ ui.LayoutContext, r ui.Rect) {
	a.SetBounds(r)
	if a.model != nil {
		a.model.LayoutShell(r.W, r.H)
	}
}

func (a *answerComposer) Paint(buf *surface.CellBuffer, originX, originY int, ctx ui.PaintContext) {
	r := a.Bounds()
	if r.Empty() || buf == nil || a.model == nil {
		return
	}
	a.model.PaintShell(buf, originX+r.X, originY+r.Y, r.W, r.H, ctx)
}

// Handle routes keys and pastes through the composer exactly as the session
// composer does, then turns its events into deck steps or shell requests.
func (a *answerComposer) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if a.model == nil {
		return ui.EventResult{}
	}
	switch evt.Kind {
	case ui.EventKey:
		if ui.IsPasteChord(evt.Key) {
			return a.request(ComposerRequest{Clipboard: true})
		}
		before := a.model.Value()
		result, event := a.model.HandleAnswerKey(ctx, evt.Key)
		return a.changed(before, a.route(result, event))
	case ui.EventCustom:
		paste, ok := evt.Custom.(tea.PasteMsg)
		if !ok {
			return ui.EventResult{}
		}
		if paste.Content == "" {
			// Windows Terminal sends an empty paste for an image-only clipboard.
			return a.request(ComposerRequest{Clipboard: true, ImageOnly: true})
		}
		return a.update(paste)
	}
	before := a.model.Value()
	result := a.model.HandleShell(ctx, evt)
	if result.Action != nil {
		id, _ := result.Action.Payload.(string)
		switch result.Action.ID {
		case "input.attachment.remove":
			a.model.RemoveReference(id)
			result.Action = nil
		case "input.attachment.open":
			// The attachment belongs to the asking session, which the shell
			// resolves from this request rather than from the active tab.
			return a.request(ComposerRequest{Open: id})
		}
	}
	return a.changed(before, result)
}

func (a *answerComposer) update(msg tea.Msg) ui.EventResult {
	before := a.model.Value()
	updated, cmd, event := a.model.Update(msg, false, false)
	*a.model = updated
	return a.changed(before, a.route(ui.EventResult{Handled: true, Cmd: cmd, Invalidate: ui.InvalidatePaint}, event))
}

// route turns a composer event into the deck's next step, its way back to
// the choices, or an attachment request for the shell.
func (a *answerComposer) route(result ui.EventResult, event input.Event) ui.EventResult {
	switch e := event.(type) {
	case nil:
		return result
	case input.AnswerNextEvent:
		result.Action = &ui.Action{ID: "question.next"}
	case input.AnswerLeaveEvent:
		if e.Down {
			return focusTargetResult(ActionsID, true)
		}
		result.Action = &ui.Action{ID: lastChoiceAction}
		result.Invalidate |= ui.InvalidateFocus
	default:
		request := a.request(ComposerRequest{Event: event})
		request.Cmd = result.Cmd
		return request
	}
	return result
}

func (a *answerComposer) request(request ComposerRequest) ui.EventResult {
	request.Screen, request.Composer = a.screen, a.model
	return ui.EventResult{Handled: true, Action: &ui.Action{ID: ComposerAction, Payload: request}, Invalidate: ui.InvalidatePaint}
}

// changed publishes an edit to the deck: the answer, the rail mark and the
// write-in height follow the draft.
func (a *answerComposer) changed(before string, result ui.EventResult) ui.EventResult {
	if a.model.Value() != before {
		a.screen.onInputChanged(a.model.Value())
		result.Handled = true
		result.Invalidate |= ui.InvalidatePaint | ui.InvalidateLayout
	}
	return result
}

// TextEditor exposes the draft editor to the deck's clipboard menus.
func (a *answerComposer) TextEditor() ui.TextClipboardTarget {
	if a.model == nil {
		return nil
	}
	return a.model.TextEditor()
}

// PickableText is the draft, for a finger (ui.PickableTextProvider).
func (a *answerComposer) PickableText() ui.PickableText {
	if a.model == nil {
		return nil
	}
	return a.model
}

// PointerTextSelectable follows the draft editor.
func (a *answerComposer) PointerTextSelectable(x, y int) bool {
	if a.model == nil {
		return false
	}
	source, ok := any(a.model.TextEditor()).(ui.PointerTextSource)
	return ok && source.PointerTextSelectable(x, y)
}

func (a *answerComposer) CancelPointerCapture() {
	if a.model != nil {
		a.model.CancelPointerCapture()
	}
}

func (a *answerComposer) CursorVisualLine() int {
	if a.model == nil {
		return 0
	}
	return a.model.CursorVisualLine()
}

func (a *answerComposer) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleTextInput, Label: "Answer"}
}

var _ ui.Component = (*answerComposer)(nil)
