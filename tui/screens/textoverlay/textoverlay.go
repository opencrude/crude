// Package textoverlay provides the native text window for session and plan details.
package textoverlay

import (
	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

const (
	ScreenID  ui.ComponentID = "textoverlay"
	InputID   ui.ComponentID = "textoverlay/input"
	ActionsID ui.ComponentID = "textoverlay/actions"
)

// SaveMsg is emitted when the overlay saves its content.
type SaveMsg struct {
	Target *Screen
	RefID  string
	Text   string
	Epoch  uint64
}

// CancelMsg is emitted when the overlay is dismissed without saving.
type CancelMsg struct {
	Target *Screen
	Epoch  uint64
}

// Screen is the retained native text/reference editor body: TextArea +
// ActionBar inside the existing OverlayHost / WindowFrame shell.
type Screen struct {
	ui.Base
	th       *theme.Theme
	tokens   *ui.TokenSet
	input    *overlayInput
	actions  *ui.ActionBar
	title    string
	refID    string
	readOnly bool
	busy     bool
	epoch    uint64
	box      ui.Rect // the rounded field around the text on a phone
	focus    func(ui.ComponentID)
}

// New creates a closed text-overlay screen.
func New(th *theme.Theme) *Screen {
	if th == nil {
		th = theme.DefaultDark()
	}
	tokens := ui.NewTokenSet(th)
	s := &Screen{Base: ui.NewBase(ScreenID), th: th, tokens: tokens}
	area := ui.NewTextArea(InputID, tokens, true)
	area.SetSubmitAction("")
	s.input = &overlayInput{Base: ui.NewBase(InputID), area: area, owner: s}
	s.actions = ui.NewActionBar(ActionsID, tokens)
	s.actions.SetShowRule(true)
	s.actions.SetSurfaceBackground(ui.ColorPopupBg)
	s.actions.SetCancelAction("textoverlay.cancel")
	s.rebuildActions()
	return s
}

func (s *Screen) Open(refID, title, content string) {
	s.open(refID, title, content, false)
}

// OpenReadOnly opens the overlay as a preview: editing keys are swallowed,
// there is no Save action, and dismissal never persists anything. Used for
// session details and plan evidence.
func (s *Screen) OpenReadOnly(refID, title, content string) {
	s.open(refID, title, content, true)
}

func (s *Screen) open(refID, title, content string, readOnly bool) {
	s.epoch++
	s.refID = refID
	s.title = title
	s.readOnly = readOnly
	s.busy = false
	s.input.area.SetReadOnly(readOnly)
	s.input.area.SetValue(content)
	s.input.area.SetCursorFlat(0)
	s.rebuildActions()
	s.actions.FocusFirst()
}

func (s *Screen) ReadOnly() bool    { return s.readOnly }
func (s *Screen) OpenEpoch() uint64 { return s.epoch }

func (s *Screen) SetBusy(busy bool) {
	s.busy = busy
	s.input.area.SetReadOnly(s.readOnly || busy)
	s.rebuildActions()
}

func (s *Screen) Close() {
	s.epoch++
	s.refID = ""
	s.title = ""
	s.input.area.Clear()
}

func (s *Screen) RefID() string { return s.refID }
func (s *Screen) Title() string { return s.title }
func (s *Screen) Value() string { return s.input.area.Value() }
func (s *Screen) IsOpen() bool  { return s.refID != "" }

// Selecting reports an in-progress mouse-drag selection.
func (s *Screen) Selecting() bool { return s.input.area.IsSelecting() }

// HasActiveSelection reports a non-empty selection range.
func (s *Screen) HasActiveSelection() bool { return s.input.area.HasActiveSelection() }

// SelectedText returns the current selection, or "".
func (s *Screen) SelectedText() string { return s.input.area.SelectedText() }

// SelectionRange returns flat rune [start, end) of the selection.
func (s *Screen) SelectionRange() (int, int) { return s.input.area.SelectionRange() }

// SetFocusHandler binds the host's component focus operation.
func (s *Screen) SetFocusHandler(fn func(ui.ComponentID)) { s.focus = fn }

// FocusInput gives the reader's text area keyboard focus.
func (s *Screen) FocusInput() { s.focusID(s.input.ID()) }

func (s *Screen) focusID(id ui.ComponentID) {
	if s.focus != nil {
		s.focus(id)
	}
}

func (s *Screen) rebuildActions() {
	if s.readOnly {
		s.actions.SetButtons(
			ui.ActionBarButton{
				ID: ui.NewID(ActionsID, "cancel"), Label: "Close", Action: "textoverlay.cancel",
				Variant: ui.VariantSecondary, Enabled: true,
			},
		)
		return
	}
	s.actions.SetButtons(
		ui.ActionBarButton{
			ID: ui.NewID(ActionsID, "save"), Label: "Save", Action: "textoverlay.save",
			Shortcut: "ctrl+s", Variant: ui.VariantPrimary, Enabled: !s.busy,
		},
		ui.ActionBarButton{
			ID: ui.NewID(ActionsID, "cancel"), Label: "Cancel", Action: "textoverlay.cancel",
			Variant: ui.VariantSecondary, Enabled: true,
		},
	)
}

func (s *Screen) Children() []ui.Component {
	return []ui.Component{s.input, s.actions}
}

func (s *Screen) SetTokens(tokens *ui.TokenSet) {
	s.tokens = tokens
	s.input.SetTokens(tokens)
	s.actions.SetTokens(tokens)
}

func (s *Screen) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: cs.MaxH})
}

func (s *Screen) Layout(ctx ui.LayoutContext, r ui.Rect) {
	s.SetBounds(r)
	s.box = ui.Rect{}
	s.actions.SetShowRule(!ctx.Phone())
	if ctx.Phone() {
		barH := min(r.H, s.actions.HeightAt(ctx, r.W, r.H))
		s.actions.Layout(ctx, ui.Rect{Y: r.H - barH, W: r.W, H: barH})
		body := ui.Rect{W: r.W, H: max(0, r.H-barH-1)}
		if s.readOnly {
			s.input.area.SetBackgroundColor(s.tokens.Color(ui.ColorPopupBg)) // text to read is no field
		} else {
			s.box = body
			s.input.area.SetBackgroundColor(ui.FilterSurface(s.tokens))
			body = ui.TouchBoxText(body)
		}
		s.input.Layout(ctx, body)
		return
	}
	s.input.area.ClearBackgroundColor()
	// The shared bar owns its rule, fill and button row. Reserve its measured
	// height before giving the editor any rows; fabricating a minimum editor
	// row would paint and hit-test over the footer on a constrained frame.
	footer := s.actions.Measure(ctx, ui.Loose(max(0, r.W), max(0, r.H)))
	inputH := max(0, r.H-footer.H)
	s.input.Layout(ctx, ui.Rect{W: r.W, H: inputH})
	s.actions.Layout(ctx, ui.Rect{Y: inputH, W: r.W, H: footer.H})
}

// Paint draws the visible lines and the selection.
func (s *Screen) Paint(buf *surface.CellBuffer, originX, originY int, _ ui.PaintContext) {
	if !s.box.Empty() {
		ui.PaintRoundedRect(buf, originX+s.Bounds().X, originY+s.Bounds().Y, s.box, ui.FilterSurface(s.tokens), s.tokens.Color(ui.ColorPopupBg), s.tokens)
	}
}

func (s *Screen) Handle(_ ui.EventContext, _ ui.Event) ui.EventResult { return ui.EventResult{} }

func (s *Screen) HandleAction(_ ui.EventContext, action ui.Action) ui.EventResult {
	switch action.ID {
	case "textoverlay.save":
		if s.readOnly {
			// Read-only previews never persist; the Save action doesn't
			// even render, but a stale chord must stay inert too.
			return ui.EventResult{Handled: true}
		}
		return s.save()
	case "textoverlay.cancel":
		return s.cancel()
	case "actionbar.exit.backward", "actionbar.exit.forward":
		s.FocusInput()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	}
	return ui.EventResult{Action: &action}
}

func (s *Screen) Semantics() ui.Semantics {
	label := s.title
	if label == "" {
		label = "Text editor"
	}
	return ui.Semantics{Role: ui.RoleDialog, Label: label, Value: s.Value()}
}

func (s *Screen) save() ui.EventResult {
	if s.busy {
		return ui.EventResult{Handled: true}
	}
	msg := SaveMsg{Target: s, RefID: s.refID, Text: s.Value(), Epoch: s.epoch}
	return ui.EventResult{
		Handled: true,
		Cmd:     func() tea.Msg { return msg },
	}
}

func (s *Screen) cancel() ui.EventResult {
	msg := CancelMsg{Target: s, Epoch: s.epoch}
	return ui.EventResult{
		Handled: true,
		Cmd:     func() tea.Msg { return msg },
	}
}

type overlayInput struct {
	ui.Base
	area  *ui.TextArea
	owner *Screen
}

// TextEditor returns the overlay's editor so context menus can copy or cut its
// content (TextEditorProvider).
func (o *overlayInput) TextEditor() ui.TextClipboardTarget { return o.area }

func (o *overlayInput) Measure(ctx ui.LayoutContext, cs ui.Constraints) ui.Size {
	return o.area.Measure(ctx, cs)
}

func (o *overlayInput) Layout(ctx ui.LayoutContext, r ui.Rect) {
	o.SetBounds(r)
	o.area.Layout(ctx, ui.Rect{W: r.W, H: r.H})
}

func (o *overlayInput) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	o.area.Paint(buf, ox+o.Bounds().X, oy+o.Bounds().Y, ctx)
}

func (o *overlayInput) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if o.owner == nil {
		return o.area.Handle(ctx, evt)
	}
	if evt.IsKey() {
		key := evt.Key
		switch {
		case key.Code == tea.KeyEsc:
			if o.area.HasActiveSelection() {
				return o.area.Handle(ctx, evt)
			}
			return o.owner.cancel()
		case key.String() == "ctrl+s":
			if o.owner.readOnly {
				return ui.EventResult{Handled: true}
			}
			return o.owner.save()
		case ui.IsCopyChord(key):
			// Copy never navigates or closes an attachment editor.
			return o.area.Handle(ctx, evt)
		case key.Code == tea.KeyTab:
			o.owner.focusID(ActionsID)
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
		}
		if o.owner.readOnly && !isReadingKey(key) {
			// Read-only preview: navigation and selection keys pass through,
			// everything that mutates text is swallowed.
			return ui.EventResult{Handled: true}
		}
	}
	return o.area.Handle(ctx, evt)
}

// isReadingKey reports whether a key only moves the cursor or extends the
// selection: the keys a read-only preview still honors.
func isReadingKey(key tea.KeyPressMsg) bool {
	switch key.Code {
	case tea.KeyLeft, tea.KeyRight, tea.KeyUp, tea.KeyDown,
		tea.KeyHome, tea.KeyEnd, tea.KeyPgUp, tea.KeyPgDown:
		return true
	}
	return false
}

func (o *overlayInput) Semantics() ui.Semantics       { return o.area.Semantics() }
func (o *overlayInput) SetTokens(tokens *ui.TokenSet) { o.area.SetTokens(tokens) }
