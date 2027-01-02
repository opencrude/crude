package ui

import (
	"strconv"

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
	dense         bool
	rowIcon       ActionIcon
	tokens        *TokenSet
	variant       ButtonVariant
	variantSet    bool
	surface       cell.Color
	surfaceSet    bool
	wheelTarget   ComponentID
	// touch paints the rounded touch control laid out for a finger. large
	// paints a bare icon (SetStripIcon) at the phone icon size.
	touch, large bool
	// quiet leaves the accent fill to the button that leads the bar.
	quiet bool
	// bare paints muted words without brackets (RowButton.Bare), and current
	// the same words in full ink.
	bare, current bool
	// choice draws the button as the field of a menu of choices, with value
	// as its current one (SetChoice).
	choice bool
	value  string
	// floating draws the touch control as a floating action button with this
	// icon (ActionBar.LayoutFloating).
	floating string
	// icon stands in for the label where the font has it (SetIcon); count
	// is the number of settings that are on.
	icon  string
	count int
}

// FilterIcon opens the filters of a list, beside its search (nf-fa-filter).
var FilterIcon = ActionIcon{Nerd: "\uf0b0"}

// PhoneIconCols is the width of a touch button that shows only an icon. The
// icon stands at its end, on the margin of the page, and has no fill around it:
// it goes with a search bar or a row, which lead.
const PhoneIconCols = 4

// SetIcon shows the button as icon alone where the font has it: a picture
// that everyone knows takes less room than its name, which the button keeps
// as its tooltip and for plain terminals. count is how many of its settings
// are on. While there are any, the icon is lit and says how many.
func (b *Button) SetIcon(icon ActionIcon, count int) {
	b.icon, b.count = icon.Nerd, count
}

// SetRowAction identifies a control in a run of adjacent rows. A terminal
// cannot inset a fill behind text by a fraction of a cell. In those rows the
// action has only quiet ink at rest, leaving the full hit target for hover
// and focus.
func (b *Button) SetRowAction(icon ActionIcon) {
	b.dense = true
	b.rowIcon = icon
}

// RowActionWidth leaves the same padding for the icon and the whole word
// as the button paints. Plain mode keeps the bracketed text control.
func RowActionWidth(t *TokenSet, icon ActionIcon, label string) int {
	if !t.Chips() {
		return ButtonWidth(label)
	}
	return max(ButtonWidth(label), BareButtonWidth(IconText(icon.Nerd, label)))
}

// SetChoice makes the button the field of a menu of choices, such as the
// author of a list: quiet words without brackets, and the chevron of an open
// list. value is the current choice. While it is empty the words only name the
// field. The owner opens the menu below the button (Host.ScreenRect).
func (b *Button) SetChoice(value string) { b.choice, b.bare, b.value = true, true, value }

// SetBare paints quiet words without brackets or a fill.
func (b *Button) SetBare() { b.bare = true }

// Choice reports the value that SetChoice shows.
func (b *Button) Choice() string { return b.value }

// iconOnly reports whether the icon stands in for the label.
func (b *Button) iconOnly() bool { return b.icon != "" && b.tokenSet().NerdFont() }

// unframed reports a button without brackets: words of a dense document, and
// every button that is only an icon.
func (b *Button) unframed() bool { return b.bare || b.iconOnly() }

// Tooltip names an icon under the pointer (TooltipSource).
func (b *Button) Tooltip() (string, Rect, bool) {
	r := b.Bounds()
	return b.label, Rect{W: r.W, H: r.H}, b.iconOnly() && !r.Empty()
}

// face is the text of a mouse button.
func (b *Button) face() string {
	switch {
	case b.choice && b.value != "":
		return b.label + ": " + b.value + b.choiceMark()
	case b.choice:
		return b.label + b.choiceMark()
	case !b.iconOnly():
		return b.label
	case b.count > 0:
		return IconText(b.icon, strconv.Itoa(b.count))
	}
	return b.icon
}

// choiceMark is the chevron after the words of a field of choices.
func (b *Button) choiceMark() string {
	return " " + DropdownChevron(b.tokenSet())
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

// Disabled reports whether the button takes no press.
func (b *Button) Disabled() bool { return b.disabled }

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
// Label reports the button's text.
func (b *Button) Label() string { return b.label }

func (b *Button) SetLabel(s string) { b.label = s }

func (b *Button) SetActionID(actionID string) { b.actionID = actionID }

func (b *Button) tokenSet() *TokenSet {
	if b.tokens != nil {
		return b.tokens
	}
	return NewTokenSet(theme.DefaultDark())
}

// Measure reports the "[ label ]" width on one row. A finger gets a rounded
// control of one touch target's height with room around its label
// (PhoneTargetRows).
func (b *Button) Measure(ctx LayoutContext, cs Constraints) Size {
	if ctx.Touch && b.iconOnly() {
		return cs.ClampSize(Size{W: PhoneIconCols, H: PhoneTargetRows})
	}
	if ctx.Touch && !b.stripIcon {
		return cs.ClampSize(Size{W: TouchButtonWidth(b.label), H: PhoneTargetRows})
	}
	if b.unframed() {
		return cs.ClampSize(Size{W: BareButtonWidth(b.face()), H: 1})
	}
	if b.dense {
		return cs.ClampSize(Size{W: RowActionWidth(b.tokenSet(), b.rowIcon, b.face()), H: 1})
	}
	return cs.ClampSize(Size{W: ButtonWidth(b.face()), H: 1})
}

// TouchButtonWidth reports the cell width of a touch button.
func TouchButtonWidth(label string) int {
	return rendering.VisibleWidth(label) + 2*PhoneButtonPad
}

// ButtonWidth reports the full cell width of a bracketed action.
func ButtonWidth(label string) int { return rendering.VisibleWidth(label) + 4 }

// BareButtonWidth reports the full cell width of an action without brackets.
func BareButtonWidth(label string) int { return rendering.VisibleWidth(label) + 2 }

// Layout places the button in r; a finger gets the touch control.
func (b *Button) Layout(ctx LayoutContext, r Rect) {
	b.touch = ctx.Touch && !b.stripIcon
	b.large = ctx.Touch && b.stripIcon && r.H >= PhoneTargetRows
	b.SetBounds(r)
}

func (b *Button) Paint(buf *surface.CellBuffer, originX, originY int, ctx PaintContext) {
	r := b.Bounds()
	if r.Empty() {
		return
	}
	st := ResolveControlState(b.disabled, ctx.Focused, b.selected, false, ctx.Hovered)
	if b.touch {
		b.paintTouch(buf, originX, originY, r, st)
		return
	}
	b.paintState(buf, originX, originY, r, st)
}

// paintTouch draws the rounded touch control: the variant's fill, its label
// centred on the middle row, no brackets and no keyboard focus fill. A
// finger has no focus ring; the page shows a ripple under the press.
func (b *Button) paintTouch(buf *surface.CellBuffer, originX, originY int, r Rect, st ControlState) {
	tokens := b.tokenSet()
	behind := tokens.Color(ColorPopupBg)
	if b.surfaceSet {
		behind = b.surface
	}
	if b.floating != "" && st != StateDisabled {
		PaintFAB(buf, originX, originY, r, b.floating, b.label, false, tokens, behind)
		return
	}
	fill, ink, attr := b.touchColors(tokens, st)
	if b.iconOnly() {
		ink = tokens.Color(ColorMuted)
		switch {
		case st == StateDisabled:
			ink = tokens.Color(ColorBorder)
		case b.count > 0:
			ink = tokens.Color(ColorAccent)
		}
		FillRect(buf, originX, originY, r, cell.BlankCell(behind))
		end, y := originX+r.X+r.W, originY+r.Y+(r.H-1)/2
		PaintEndIcon(buf, end, y, b.icon, ink, behind, r.H%2 == 0)
		if b.count > 0 {
			PaintIconBadge(buf, end-LargeIconCols, y, b.count, tokens.Color(ColorAccent), behind)
		}
		return
	}
	PaintTouchControl(buf, originX, originY, r, b.label, fill, ink, behind, attr, tokens)
}

// PaintTouchControl draws a touch control in r: a rounded fill on behind
// with label centred on its middle row, keeping the touch padding when the
// label fits. Buttons and toggles share it, so every touch control has one
// shape.
func PaintTouchControl(buf *surface.CellBuffer, originX, originY int, r Rect, label string, fill, ink, behind cell.Color, attr cell.Attrs, tokens *TokenSet) {
	PaintRoundedRect(buf, originX, originY, r, fill, behind, tokens)
	pad := 1
	if r.W >= TouchButtonWidth(label) {
		pad = PhoneButtonPad
	}
	text := rendering.TruncateVisual(label, max(0, r.W-2*pad), "…")
	x := originX + r.X + (r.W-rendering.VisibleWidth(text))/2
	buf.WriteString(x, originY+r.Y+(r.H-1)/2, text, ink, fill, attr)
}

// touchColors are the fill and ink of a touch control. The primary action
// is filled with the accent; other actions sit on a quiet raised fill with
// the variant's ink, so one action leads and the rest stay calm.
func (b *Button) touchColors(tokens *TokenSet, st ControlState) (fill, ink cell.Color, attr cell.Attrs) {
	// A disabled control is recessed: the plain popup surface and muted
	// text. Every other secondary control shares one raised fill.
	if st == StateDisabled {
		return tokens.Color(ColorPopupBg), tokens.Color(ColorMuted), 0
	}
	if b.selected {
		fill = tokens.Color(ColorSelection)
		return fill, tokens.Color(ColorFg), cell.AttrBold
	}
	switch {
	case b.variantSet && b.variant == VariantPrimary && !b.quiet:
		fill = tokens.Color(ColorAccent)
		return fill, cell.ContrastColor(fill), cell.AttrBold
	case b.variantSet && b.variant == VariantDanger:
		return tokens.Color(ColorPopupSubtleBg), tokens.Color(ColorError), cell.AttrBold
	default:
		return tokens.Color(ColorPopupSubtleBg), tokens.Color(ColorFg), 0
	}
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
	// In a rail beside a document the icon looks as in the navigation rail:
	// quiet, brighter under the pointer, and accent ink for the current mode.
	rail := b.stripIcon && r.H > 1 && !b.large
	if rail && st == StateDefault {
		fg = tokens.Color(ColorMuted)
	}
	attr := cell.Attrs(0)
	switch st {
	case StateDisabled:
		fg = tokens.Color(ColorMuted)
	case StateHovered:
		// Hover language: subtle tinted fill, never the accent/variant fill
		// (reserved for keyboard focus, as in ButtonColors()).
		bg = tokens.Color(ColorHover)
		if rail {
			fg, bg = tokens.Color(ColorFg), surfaceColor
		}
	case StateSelected:
		bg, attr = tokens.Color(ColorSelection), cell.AttrBold
		if rail {
			bg = surfaceColor
		}
	case StateFocused, StatePressed:
		bg = b.variantFill(tokens)
		fg = cell.ContrastColor(bg)
		attr = cell.AttrBold
	}
	// The whole band of an icon is clickable. Only its row has the focus.
	if b.stripIcon && r.H > 1 {
		FillRect(buf, originX, originY, r, cell.BlankCell(surfaceColor))
		r.Y += (r.H - 1) / 2
		r.H = 1
	}
	FillRect(buf, originX, originY, r, cell.BlankCell(bg))
	if b.regularWeight {
		attr = 0
	}
	if b.stripIcon && b.large && IsLargeIcon(b.label) {
		PaintIcon(buf, originX+r.X+(r.W-LargeIconCols)/2, originY+r.Y, b.label, fg, bg, true, false)
		return
	}
	if b.stripIcon {
		text := rendering.TruncateVisual(b.label, r.W, "")
		x := originX + r.X + (r.W-rendering.VisibleWidth(text))/2
		buf.WriteString(x, originY+r.Y+(r.H-1)/2, text, fg, bg, attr)
		return
	}
	if b.unframed() {
		if st == StateDefault {
			fg = tokens.Color(ColorMuted)
			if b.icon != "" && b.variantSet && b.variant == VariantPrimary {
				fg = tokens.Color(ColorAccent)
			}
			switch {
			case b.current:
				fg = tokens.Color(ColorFg)
			case b.count > 0 && b.iconOnly():
				fg = tokens.Color(ColorAccent)
			}
		}
		x, y, text := originX+r.X+1, originY+r.Y, rendering.TruncateVisual(b.face(), max(0, r.W-2), "…")
		if tokens.Chips() && r.W >= 5 && (st == StateFocused || st == StatePressed) && (!b.variantSet || b.variant != VariantDanger) {
			// Quiet words stay quiet: the keys show where they are with the
			// fill of a selected row, not with the strong one of an answer.
			fg, bg, attr = tokens.Color(ColorFg), tokens.TreeCursorBg(), 0
		}
		buf.WriteString(x, y, text, fg, bg, attr)
		if tokens.Chips() && r.W >= 5 && !bg.Equal(surfaceColor) {
			shapeDrop.paintEnds(buf, x-1, y, r.W, bg, surfaceColor, tokens)
		}
		if b.choice && b.value != "" && st == StateDefault {
			// The value is what differs from the other fields.
			lead := rendering.VisibleWidth(b.label + ": ")
			value := rendering.TruncateVisual(b.value, max(0, r.W-2-lead-rendering.VisibleWidth(b.choiceMark())), "…")
			buf.WriteString(x+lead, y, value, tokens.Color(ColorFg), bg, 0)
		}
		return
	}
	face := b.face()
	// Bracketed actions and icon actions share the same quiet idle ink.
	if b.dense && st == StateDefault && (!b.variantSet || b.variant != VariantPrimary) {
		fg = legible(tokens.Color(ColorMuted), bg)
	}
	if b.dense && tokens.Chips() && r.W >= 5 {
		if st == StateHovered || st == StateDefault && b.variantSet && b.variant == VariantPrimary {
			ink := ColorAccent
			if b.variant == VariantDanger {
				ink = ColorError
			}
			fg = legible(tokens.Color(ink), bg)
		}
		if b.rowIcon.Nerd != "" && r.W >= RowActionWidth(tokens, b.rowIcon, face) {
			face = IconText(b.rowIcon.Nerd, face)
		}
		text := rendering.TruncateVisual(face, r.W-2, "…")
		x, y := originX+r.X, originY+r.Y
		if !bg.Equal(surfaceColor) {
			shapeDrop.paintEnds(buf, x, y, r.W, bg, surfaceColor, tokens)
		}
		buf.WriteString(x+(r.W-rendering.VisibleWidth(text))/2, y, text, fg, bg, attr)
		return
	}
	if tokens.Chips() && r.W >= 5 {
		b.paintChip(buf, originX+r.X, originY+r.Y, r.W, face, st, surfaceColor)
		return
	}
	// Keep a usable label even when a split leaves only a few columns.
	text := ""
	switch {
	case r.W >= 5:
		text = "[ " + rendering.TruncateVisual(face, r.W-4, "…") + " ]"
	case r.W >= 3:
		text = "[" + rendering.TruncateVisual(face, r.W-2, "") + "]"
	default:
		text = rendering.TruncateVisual(face, r.W, "")
	}
	buf.WriteString(originX+r.X, originY+r.Y, text, fg, bg, attr)
	if (st == StateDefault || st == StateHovered) && r.W >= 3 {
		// The words lead and their brackets step back.
		quiet := bg.Blend(fg, 0.5)
		buf.WriteString(originX+r.X, originY+r.Y, "[", quiet, bg, 0)
		buf.WriteString(originX+r.X+rendering.VisibleWidth(text)-1, originY+r.Y, "]", quiet, bg, 0)
	}
}

// paintChip draws a text button as a filled chip with round ends, in the
// columns that brackets take in a terminal without the icon font. One chip of a
// row is strong: the one that Enter runs. The others are a step above their
// surface, so a row of answers stays calm.
func (b *Button) paintChip(buf *surface.CellBuffer, x, y, w int, face string, st ControlState, behind cell.Color) {
	tokens := b.tokenSet()
	fg, attr := tokens.Color(ColorFg), cell.Attrs(0)
	leads := b.variantSet && b.variant == VariantPrimary && !b.quiet
	step, tint := float32(.09), fg
	if leads {
		step, tint = .32, tokens.Color(ColorPopupButtonBg)
	}
	fill := behind.Blend(tint, step)
	danger := b.variantSet && b.variant == VariantDanger
	switch st {
	case StateDisabled:
		fill, fg = behind.Blend(tokens.Color(ColorFg), .04), tokens.Color(ColorMuted)
	case StateHovered:
		fill = behind.Blend(tint, step+.1)
	case StateSelected:
		fill, attr = tokens.Color(ColorSelection), cell.AttrBold
	case StateFocused, StatePressed:
		// Only the main action takes the accent. A quiet answer that has the
		// keys is a brighter chip, so it does not look like the main one.
		switch {
		case danger:
			fill = tokens.Color(ColorError)
		case leads:
			fill = tokens.Color(ColorPopupButtonBg)
		default:
			fill = behind.Blend(tokens.Color(ColorFg), .3)
		}
		fg, attr = cell.ContrastColor(fill), cell.AttrBold
	}
	if danger && st != StateFocused && st != StatePressed && st != StateDisabled {
		fg = legible(tokens.Color(ColorError), fill)
	}
	if b.regularWeight {
		attr = 0
	}
	PaintDrop(buf, Rect{X: x, Y: y, W: w, H: 1}, fill, behind, tokens)
	text := rendering.TruncateVisual(face, w-4, "…")
	buf.WriteString(x+(w-rendering.VisibleWidth(text))/2, y, text, fg, fill, attr)
}

// RowButton is a button placed inside a virtual row. It uses the same width,
// hit bounds, and paint as a mounted Button without mounting off-screen rows.
type RowButton struct {
	Rect
	Label    string
	Action   string
	Variant  ButtonVariant
	Disabled bool
	// Touch paints the rounded touch control a finger gets, not brackets.
	Touch bool
	// Bare paints muted words without brackets, which take the color of the
	// variant under the pointer. It is for actions that many rows repeat.
	Bare bool
	// Icon stands in for the label where the font has it, without brackets.
	// The owner shows the label as the tooltip.
	Icon ActionIcon
	// Current gives the bare words of the row that the keys act on full ink.
	Current bool
}

func (b RowButton) button(tokens *TokenSet) Button {
	return Button{label: b.Label, icon: b.Icon.Nerd, tokens: tokens, variant: b.Variant, variantSet: true, bare: b.Bare, current: b.Current}
}

// Width is the room of the button in a row for a mouse.
func (b RowButton) Width(tokens *TokenSet) int {
	button := b.button(tokens)
	return button.Measure(LayoutContext{}, Loose(rendering.VisibleWidth(b.Label)+8, 1)).W
}

// Paint draws the button using the containing row's surface.
func (b RowButton) Paint(buf *surface.CellBuffer, x, y int, tokens *TokenSet, bg cell.Color, state ControlState) {
	if b.Disabled {
		state = StateDisabled
	}
	button := b.button(tokens)
	button.surface, button.surfaceSet = bg, true
	if b.Touch {
		button.paintTouch(buf, x, y, b.Rect, state)
		return
	}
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
		return tokens.Color(ColorFg) // the ink of ColorPopupButtonFg belongs on that fill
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
		Value:    b.value,
		Disabled: b.disabled,
		Selected: b.selected,
	}
}
