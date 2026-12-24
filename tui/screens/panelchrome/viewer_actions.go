package panelchrome

import (
	"crude/tui/rendering"
	"crude/tui/ui"
)

// ViewerButton is an icon action in a file viewer's vertical strip.
type ViewerButton struct {
	*ui.Button
	name, tip, nerd, plain, shortcut string
	glyph                            string // the icon for the current font preference
	inkCell                          bool   // glyph is a Nerd Font icon
	owner                            ui.ComponentID
	group                            int // of a phone's Tools sheet (SetTouchGroup)
}

// MouseOnly is the group of a tool that a phone does not list, because fingers
// do it on the document: they drag, zoom and turn pages.
const MouseOnly = -1

// SetTouchGroup puts the tool in a part of a phone's Tools sheet. Tools with
// the same number stand together, and the parts are in the order of the tools.
func (b *ViewerButton) SetTouchGroup(group int) { b.group = group }

// NewViewerButton gives an icon an accessible name and a tooltip with its
// shortcut, if any. The caller sets theme tokens before mounting it.
func NewViewerButton(id, owner ui.ComponentID, action, name, shortcut, nerd, plain string) *ViewerButton {
	b := &ViewerButton{Button: ui.NewButton(id, plain, action), owner: owner, shortcut: shortcut}
	b.SetPresentation(name, nerd, plain)
	b.SetVariant(ui.VariantGhost)
	b.SetStripIcon(true)
	b.SetRegularWeight(true)
	return b
}

func (b *ViewerButton) viewerButtonBase() *ViewerButton { return b }

// SetPresentation keeps the visible icon, tooltip and accessible action in sync.
func (b *ViewerButton) SetPresentation(name, nerd, plain string) {
	if b.name == name && b.nerd == nerd && b.plain == plain {
		return
	}
	b.name, b.tip, b.nerd, b.plain = name, name, nerd, plain
	if b.shortcut != "" {
		b.tip += " (" + b.shortcut + ")"
	}
	b.refreshGlyph()
}

// PointerFocusTarget returns keys to the pane after a click.
func (b *ViewerButton) PointerFocusTarget() ui.ComponentID { return b.owner }

// SetTokens applies the shared color and font preferences. The idle button
// sits on the pane, not on a raised chip.
func (b *ViewerButton) SetTokens(tokens *ui.TokenSet) {
	b.Button.SetTokens(tokens)
	b.SetSurfaceBackground(tokens.Color(ui.ColorBg))
	b.inkCell = tokens.NerdFont()
	b.refreshGlyph()
}
func (b *ViewerButton) refreshGlyph() {
	b.glyph = b.plain
	if b.inkCell {
		b.glyph = b.nerd
	}
	// A palette-only rebuild may not run Layout. Keep the label fitted to
	// the current allocation, not the width Measure would prefer.
	b.SetLabel(b.labelFor(b.Bounds().W))
}

func (b *ViewerButton) labelFor(width int) string {
	if b.inkCell && rendering.VisibleWidth(b.glyph) == 1 && width >= 2 {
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
