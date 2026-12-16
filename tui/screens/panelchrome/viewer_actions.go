package panelchrome

import (
	"crude/tui/rendering"
	"crude/tui/ui"
)

// ViewerButton is an icon action in a file viewer's vertical strip.
type ViewerButton struct {
	*ui.Button
	name, tip, nerd, plain string
	glyph                  string // the icon for the current font preference
	inkCell                bool   // glyph is a Nerd Font icon
	owner                  ui.ComponentID
}

// NewViewerButton gives an icon an accessible name and a tooltip with its
// shortcut, if any. The caller sets theme tokens before mounting it.
func NewViewerButton(id, owner ui.ComponentID, action, name, shortcut, nerd, plain string) *ViewerButton {
	b := &ViewerButton{Button: ui.NewButton(id, plain, action), name: name, tip: name, nerd: nerd, plain: plain, owner: owner}
	if shortcut != "" {
		b.tip += " (" + shortcut + ")"
	}
	b.SetVariant(ui.VariantGhost)
	b.SetStripIcon(true)
	b.SetRegularWeight(true)
	return b
}

// PointerFocusTarget returns keys to the pane after a click. A selected
// mode is persistent; zoom or Fit is only an action, not a selected mode.
func (b *ViewerButton) PointerFocusTarget() ui.ComponentID { return b.owner }

// SetTokens applies the shared color and font preferences. The idle button
// sits on the pane, not on a raised chip.
func (b *ViewerButton) SetTokens(tokens *ui.TokenSet) {
	b.Button.SetTokens(tokens)
	b.SetSurfaceBackground(tokens.Color(ui.ColorBg))
	b.glyph, b.inkCell = b.plain, false
	if NerdFont(tokens.Theme()) {
		b.glyph, b.inkCell = b.nerd, true
	}
	// A palette-only rebuild may not run Layout. Keep the label fitted to
	// the current allocation, not the width Measure would prefer.
	b.SetLabel(b.labelFor(b.Bounds().W))
}

func (b *ViewerButton) labelFor(width int) string {
	if b.inkCell && width >= rendering.VisibleWidth(b.glyph)+1 {
		return b.glyph + " "
	}
	return b.glyph
}

// Measure asks for the width of one activity icon.
func (b *ViewerButton) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: stripWidth, H: 1})
}

// Layout fits the label to the width of the strip.
func (b *ViewerButton) Layout(ctx ui.LayoutContext, r ui.Rect) {
	b.SetLabel(b.labelFor(r.W))
	b.Button.Layout(ctx, r)
}

// Semantics keeps the action name independent of the chosen glyph.
func (b *ViewerButton) Semantics() ui.Semantics {
	sem := b.Button.Semantics()
	sem.Label, sem.Description = b.name, b.tip
	return sem
}

// Tooltip returns the full name and shortcut for the icon.
func (b *ViewerButton) Tooltip() (string, ui.Rect, bool) {
	r := b.Bounds()
	return b.tip, ui.Rect{W: r.W, H: r.H}, !r.Empty()
}
