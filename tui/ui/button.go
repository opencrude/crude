package ui

import (
	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
)

// Button is a focusable, clickable control that emits an Action on activate.
type Button struct {
	Base
	label         string
	actionID      string
	disabled      bool
	selected      bool
	regularWeight bool
	stripIcon     bool
	tokens        *TokenSet
	variant       ButtonVariant
	variantSet    bool
	surface       cell.Color
	surfaceSet    bool
	wheelTarget   ComponentID
}

// NewButton creates a button.
func NewButton(id ComponentID, label, actionID string) *Button {
	return &Button{
		Base:     NewBase(id),
		label:    label,
		actionID: actionID,
	}
}

// SetRegularWeight prevents a font change from resizing an icon on focus.
func (b *Button) SetRegularWeight(regular bool) { b.regularWeight = regular }

// SetTokens wires theme tokens for state colors.
func (b *Button) SetTokens(ts *TokenSet) { b.tokens = ts }

// SetDisabled enables/disables the button.
func (b *Button) SetDisabled(d bool) { b.disabled = d }

// SetSelected marks the current choice in a group of buttons.
func (b *Button) SetSelected(v bool) { b.selected = v }

// SetWheelTarget passes wheel events to a scrolling ancestor without
// changing the button's click or focus behavior.
func (b *Button) SetWheelTarget(id ComponentID) { b.wheelTarget = id }

// WheelTarget returns the scroll owner for this button.
func (b *Button) WheelTarget() ComponentID { return b.wheelTarget }

// SetVariant selects the semantic treatment used by ActionBar buttons.
func (b *Button) SetVariant(v ButtonVariant) { b.variant, b.variantSet = v, true }

// SetSurfaceBackground is the idle fill so unfocused buttons sit on the
// surrounding form or dock instead of a raised chip.
func (b *Button) SetSurfaceBackground(c cell.Color) {
	b.surface = c
	b.surfaceSet = true
}

// SetStripIcon centers a bare icon in a vertical activity strip.
func (b *Button) SetStripIcon(v bool) { b.stripIcon = v }

// SetLabel updates the visible label.
func (b *Button) SetLabel(s string) { b.label = s }

func (b *Button) SetActionID(actionID string) { b.actionID = actionID }

func (b *Button) tokenSet() *TokenSet {
	if b.tokens != nil {
		return b.tokens
	}
	return NewTokenSet(theme.DefaultDark())
}

// Measure: "[ label ]" width.
func (b *Button) Measure(_ LayoutContext, cs Constraints) Size {
	return cs.ClampSize(Size{W: ButtonWidth(b.label), H: 1})
}

// ButtonWidth reports the full cell width of a bracketed action.
func ButtonWidth(label string) int { return rendering.VisibleWidth(label) + 4 }

func (b *Button) Layout(_ LayoutContext, r Rect) {
	b.SetBounds(r)
}

func (b *Button) Paint(buf *surface.CellBuffer, originX, originY int, ctx PaintContext) {
	r := b.Bounds()
	if r.Empty() {
		return
	}
	st := ResolveControlState(b.disabled, ctx.Focused, b.selected, false, ctx.Hovered)
	b.paintState(buf, originX, originY, r, st)
}

func (b *Button) paintState(buf *surface.CellBuffer, originX, originY int, r Rect, st ControlState) {
	if r.Empty() {
		return
	}
	tokens := b.tokenSet()
	// Idle surface is the surrounding surface (dialog/form bg), with the
	// variant-colored label carrying identity; the accent/variant FILL is
	// reserved for keyboard focus.
	bg := tokens.Color(ColorPopupBg)
	if b.surfaceSet {
		bg = b.surface
	}
	surfaceColor := bg
	fg := b.idleForeground(tokens)
	if b.stripIcon && b.variant != VariantDanger {
		fg = tokens.Color(ColorFg)
		if st == StateHovered || st == StateSelected {
			fg = tokens.Color(ColorAccent)
		}
	}
	attr := cell.Attrs(0)
	switch st {
	case StateDisabled:
		fg = tokens.Color(ColorMuted)
	case StateHovered:
		// Hover language: subtle tinted fill, never the accent/variant fill
		// (reserved for keyboard focus, as in ButtonColors()).
		bg = tokens.Color(ColorHover)
	case StateSelected:
		bg, attr = tokens.Color(ColorSelection), cell.AttrBold
	case StateFocused, StatePressed:
		bg = b.variantFill(tokens)
		fg = cell.ContrastColor(bg)
		attr = cell.AttrBold
	}
	// Keep adjacent selected modes visually separate. The whole band
	// remains clickable, but the highlight is centered on its icon.
	if b.stripIcon && r.H > 1 {
		FillRect(buf, originX, originY, r, cell.BlankCell(surfaceColor))
		r.Y += (r.H - 1) / 2
		r.H = 1
	}
	FillRect(buf, originX, originY, r, cell.BlankCell(bg))
	if b.regularWeight {
		attr = 0
	}
	if b.stripIcon {
		text := rendering.TruncateVisual(b.label, r.W, "")
		x := originX + r.X + (r.W-rendering.VisibleWidth(text))/2
		buf.WriteString(x, originY+r.Y+(r.H-1)/2, text, fg, bg, attr)
		if b.selected && !b.disabled && x > originX+r.X && r.W >= 4 {
			for y := range r.H {
				buf.Set(originX+r.X, originY+r.Y+y, cell.NewCell('▎', tokens.Color(ColorAccent), bg, 0))
			}
		}
		return
	}
	// Keep a usable label even when a split leaves only a few columns.
	var text string
	switch {
	case r.W >= 5:
		text = "[ " + rendering.TruncateVisual(b.label, r.W-4, "…") + " ]"
	case r.W >= 3:
		text = "[" + rendering.TruncateVisual(b.label, r.W-2, "") + "]"
	default:
		text = rendering.TruncateVisual(b.label, r.W, "")
	}
	buf.WriteString(originX+r.X, originY+r.Y, text, fg, bg, attr)
}

// RowButton is a button placed inside a virtual row. It uses the same width,
// hit bounds, and paint as a mounted Button without mounting off-screen rows.
type RowButton struct {
	Rect
	Label    string
	Action   string
	Variant  ButtonVariant
	Disabled bool
}

// Paint draws the button using the containing row's surface.
func (b RowButton) Paint(buf *surface.CellBuffer, x, y int, tokens *TokenSet, bg cell.Color, state ControlState) {
	if b.Disabled {
		state = StateDisabled
	}
	button := Button{label: b.Label, tokens: tokens, variant: b.Variant, variantSet: true, surface: bg, surfaceSet: true}
	button.paintState(buf, x, y, b.Rect, state)
}

// ActionAt returns the visible action under the pointer.
func (b RowButton) ActionAt(x, y int) string {
	if !b.Disabled && b.Contains(x, y) {
		return b.Action
	}
	return ""
}

func (b *Button) idleForeground(tokens *TokenSet) cell.Color {
	if !b.variantSet {
		return tokens.Color(ColorPopupButtonFg)
	}
	switch b.variant {
	case VariantPrimary, VariantGhost:
		return tokens.Color(ColorAccent)
	case VariantDanger:
		return tokens.Color(ColorError)
	case VariantSecondary:
		return tokens.Color(ColorAccent2)
	default:
		return tokens.Color(ColorPopupButtonFg)
	}
}

func (b *Button) variantFill(tokens *TokenSet) cell.Color {
	if !b.variantSet {
		return tokens.Color(ColorAccent)
	}
	switch b.variant {
	case VariantPrimary, VariantGhost:
		return tokens.Color(ColorAccent)
	case VariantDanger:
		return tokens.Color(ColorError)
	case VariantSecondary:
		return tokens.Color(ColorAccent2)
	default:
		return tokens.Color(ColorAccent)
	}
}

func (b *Button) Handle(ctx EventContext, evt Event) EventResult {
	if b.disabled {
		return EventResult{}
	}
	switch evt.Kind {
	case EventKey:
		if evt.Key.Code == tea.KeyEnter || evt.Key.Code == tea.KeySpace {
			return b.activateControl()
		}
	case EventMouseClick:
		if evt.MouseClick.Button == tea.MouseLeft {
			return b.activateControl()
		}
	}
	return EventResult{}
}

// TouchTarget lets a nearby touch press reach an enabled button.
func (b *Button) TouchTarget() bool { return !b.disabled }

func (b *Button) Semantics() Semantics {
	return Semantics{
		Role:     RoleButton,
		Label:    b.label,
		Disabled: b.disabled,
		Selected: b.selected,
	}
}
