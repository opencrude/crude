package ui

import (
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
)

// ToggleButton is a compact checkable action control.
type ToggleButton struct {
	Base
	label        string
	actionID     string
	cancelID     string
	checked      bool
	mixed        bool
	disabled     bool
	switchChrome bool
	segment      bool
	part         bool // of a track of choices
	first, last  bool
	track        bool
	busy         bool
	chip, inline bool
	checkbox     bool
	tokens       *TokenSet
	surfaceRole  SemanticColor
	surfaceSet   bool
	// card, cardIcon and cardText present the toggle to a finger as a
	// switch row (SetCard); cardOn is set when the layout grants it room.
	card               bool
	cardOn             bool
	cardIcon, cardText string
	// touch paints a touch control when the owner lays the toggle out
	// touch-high without a card: the selection fill while on. finger is the
	// layout's pointer, for chips.
	touch, finger bool
}

// SetCard presents the toggle to a finger as a switch row, as native phone
// settings do: a rounded card with an icon, the label in bold, a short
// description below it and a switch at its end. The whole card is the
// target. It applies when the owner lays the button out touch-high.
func (b *ToggleButton) SetCard(icon, description string) {
	b.card, b.cardIcon, b.cardText = true, icon, description
}

// SetChip paints the toggle as a filter chip: a padded label that takes the
// selection fill and accent ink while on, never a bracketed button, so a
// filter state never reads as a command.
func (b *ToggleButton) SetChip(enabled bool) { b.chip = enabled }

// SetInline makes a chip part of a line of text, such as a title row: bold
// accent ink shows that it is on, and it never has a fill of its own.
func (b *ToggleButton) SetInline() { b.inline = true }

// SetCheckboxChrome shows a check box before the toggle label.
func (b *ToggleButton) SetCheckboxChrome(enabled bool) { b.checkbox = enabled }

// NewToggleButton creates a compact checkable action control.
func NewToggleButton(id ComponentID, label, actionID string, tokens *TokenSet) *ToggleButton {
	return &ToggleButton{Base: NewBase(id), label: label, actionID: actionID, tokens: tokens}
}

// NewRememberChoiceToggle is the shared Do not ask again control.
func NewRememberChoiceToggle(id ComponentID, action string, tokens *TokenSet) *ToggleButton {
	toggle := NewToggleButton(id, "Do not ask again", action, tokens)
	toggle.SetCheckboxChrome(true)
	toggle.SetSwitchChrome(true)
	toggle.SetSurfaceBackground(ColorPopupBg)
	toggle.SetCard("", "")
	return toggle
}

// SetSurfaceBackground sets the resting fill of a quiet toggle. A chip that is
// on keeps the selection fill, so that its state shows without color alone.
func (b *ToggleButton) SetSurfaceBackground(role SemanticColor) {
	b.surfaceRole, b.surfaceSet = role, true
}

// SetTokens updates the theme token set.
func (b *ToggleButton) SetTokens(tokens *TokenSet) { b.tokens = tokens }

// Label is the text of the toggle.
func (b *ToggleButton) Label() string { return b.label }

// SetLabel changes the text of the toggle.
func (b *ToggleButton) SetLabel(label string) { b.label = label }

// SetSwitchChrome uses a quiet unselected track and a persistent selected
// background, rather than the standalone action-button background.
func (b *ToggleButton) SetSwitchChrome(enabled bool) { b.switchChrome = enabled }

// SetSegment makes the toggle one side of a switch between places. A finger
// sees the chosen side as the pill that marks the current tab of the tab
// bar, and the other side as plain text beside it.
func (b *ToggleButton) SetSegment() { b.segment = true }

// SetTrackChrome uses a four-cell switch track with one padding cell per side.
func (b *ToggleButton) SetTrackChrome() { b.track = true }

// SetBusy dims a switch while its requested value is saved.
func (b *ToggleButton) SetBusy(busy bool) { b.busy = busy }

// SetChecked updates the displayed state.
func (b *ToggleButton) SetChecked(checked bool) { b.checked, b.mixed = checked, false }

// SetMixed displays a partial selection in checkbox chrome.
func (b *ToggleButton) SetMixed() { b.checked, b.mixed = false, true }

// Checked reports the displayed state.
func (b *ToggleButton) Checked() bool { return b.checked }

// SetDisabled enables or disables activation.
func (b *ToggleButton) SetDisabled(disabled bool) { b.disabled = disabled }

// SetCancelAction sets the optional action emitted when Escape is pressed.
func (b *ToggleButton) SetCancelAction(actionID string) { b.cancelID = actionID }

// Measure reports the size of the label on one row. A finger gets the whole
// width and a touch target's height for a card (SetCard).
func (b *ToggleButton) Measure(ctx LayoutContext, cs Constraints) Size {
	if b.card && ctx.Touch {
		return cs.ClampSize(Size{W: cs.MaxW, H: PhoneTargetRows})
	}
	if b.track && ctx.Touch {
		return cs.ClampSize(Size{W: PhoneSwitchCols, H: PhoneTargetRows})
	}
	if b.track {
		return cs.ClampSize(Size{W: 6, H: 1})
	}
	w := rendering.VisibleWidth(b.label)
	if b.chip {
		w += 2
	}
	if b.checkbox {
		w += CheckboxWidth(b.tokens) + 1
	}
	return cs.ClampSize(Size{W: w, H: 1})
}

// Layout places the toggle in r. A finger with a touch target's height gets
// the card (SetCard) or the touch control.
func (b *ToggleButton) Layout(ctx LayoutContext, r Rect) {
	b.cardOn = b.card && ctx.Touch && r.H >= PhoneTargetRows
	// A check box laid out touch-high shows its state as the fill.
	plain := !b.card && !b.track && !b.chip
	b.touch = plain && ctx.Touch && r.H >= PhoneTargetRows
	b.finger = ctx.Touch
	b.SetBounds(r)
}

func (b *ToggleButton) Paint(buf *surface.CellBuffer, originX, originY int, ctx PaintContext) {
	r := b.Bounds()
	if r.Empty() {
		return
	}
	st := ResolveControlState(b.disabled, ctx.Focused, false, false, ctx.Hovered)
	if b.cardOn && b.tokens != nil {
		b.paintCard(buf, originX, originY, r)
		return
	}
	if b.touch && b.tokens != nil {
		b.paintTouch(buf, originX, originY, r, st)
		return
	}
	if b.track && b.finger && b.tokens != nil {
		PaintTouchSwitch(buf, originX+r.X+r.W-PhoneSwitchCols, originY+r.Y+r.H/2, b.checked, b.busy, b.disabled, b.tokens, b.tokens.Color(ColorPopupBg))
		return
	}
	if b.track && b.tokens != nil {
		b.paintTrack(buf, originX, originY, r, st)
		return
	}
	if b.chip && b.tokens != nil {
		b.paintChip(buf, originX, originY, r, st)
		return
	}
	fg, bg := cell.NoColor, cell.NoColor
	if b.tokens != nil {
		fg, bg = b.tokens.ButtonColors(st)
		if b.switchChrome {
			role := ColorPopupBg
			if b.surfaceSet {
				role = b.surfaceRole
			}
			fg, bg = b.tokens.Color(ColorMuted), b.tokens.Color(role)
			if b.checkbox {
				fg = b.tokens.Color(ColorFg)
			}
			if b.checked || b.mixed {
				fg = b.tokens.Color(ColorFg)
				if !b.checkbox { // a check box says it with its mark
					bg = b.tokens.Color(ColorSelection)
				}
			}
			switch st {
			case StateDisabled:
				fg = b.tokens.Color(ColorMuted)
			case StateHovered:
				bg = b.tokens.Color(ColorHover)
				if !b.checked && !b.mixed {
					fg = b.tokens.Color(ColorFg)
				}
			case StateFocused:
				bg = b.tokens.Color(ColorSelection)
				fg = cell.ContrastInk(bg)
			}
		} else if b.checked && st != StateDisabled {
			fg = b.tokens.Color(ColorAccent)
			bg = b.tokens.Color(ColorPopupSubtleBg)
		}
	}
	FillRect(buf, originX, originY, r, cell.BlankCell(bg))
	attr := cell.Attrs(0)
	if b.switchChrome && !b.checkbox && (b.checked || b.mixed) {
		attr = cell.AttrBold
	}
	label := b.label
	if b.checkbox {
		label = checkboxLead(b.tokens, b.checked, b.mixed) + label
	}
	buf.WriteString(originX+r.X, originY+r.Y, rendering.TruncateVisual(label, r.W, ""), fg, bg, attr)
	if b.tokens != nil && b.switchChrome && !b.checkbox {
		behind := ColorPopupBg
		if b.surfaceSet {
			behind = b.surfaceRole
		}
		roundRows(buf, Rect{X: originX + r.X, Y: originY + r.Y, W: r.W, H: 1}, nil, b.tokens.Color(behind), b.tokens)
	}
}

// CheckboxWidth is the width of one compact checkbox, without its label: the
// brackets of plain text, or an icon with a cell for the ink that a font draws
// past its own.
func CheckboxWidth(tokens *TokenSet) int {
	if tokens.NerdFont() {
		return 2
	}
	return 3
}

// paintTouch draws the toggle as a touch control in the touch button
// dialect: the quiet raised fill while off, recessed while disabled, and
// the accent fill while on, as a phone switch's track is.
func (b *ToggleButton) paintTouch(buf *surface.CellBuffer, originX, originY int, r Rect, st ControlState) {
	t := b.tokens
	behind := t.Color(ColorBg)
	if b.surfaceSet {
		behind = t.Color(b.surfaceRole)
	}
	fill, ink, attr := t.Color(ColorPopupSubtleBg), t.Color(ColorFg), cell.Attrs(0)
	switch {
	case st == StateDisabled:
		fill, ink = t.Color(ColorPopupBg), t.Color(ColorMuted)
	case b.segment && b.checked:
		fill, attr = t.Color(ColorSelection), cell.AttrBold
	case b.segment:
		ink = t.Color(ColorMuted)
	case b.checked: // a mixed state is an action still to take, not on
		fill = t.Color(ColorAccent)
		ink, attr = cell.ContrastColor(fill), cell.AttrBold
	}
	PaintTouchControl(buf, originX, originY, r, b.label, fill, ink, behind, attr, t)
}

// checkboxMark is a check box: an empty frame, or a filled box with a check or
// a dash for a partial selection.
func checkboxMark(tokens *TokenSet, checked, mixed bool) string {
	if mixed {
		return ActionIcon{Text: "[-]", Nerd: "\U000f0375"}.ForFont(tokens.NerdFont())
	}
	return ChoiceMark(tokens, true, checked)
}

// checkboxLead is a check box with the space before its label.
func checkboxLead(tokens *TokenSet, checked, mixed bool) string {
	mark := checkboxMark(tokens, checked, mixed)
	return mark + strings.Repeat(" ", CheckboxWidth(tokens)+1-rendering.VisibleWidth(mark))
}

// RowCheckbox is an inline checkbox in a virtual row. Rect covers the
// visible marker and any space the row includes in the target.
type RowCheckbox struct {
	Rect
	Checked bool
	Mixed   bool
}

// Paint draws the marker and its interaction state within the row's bounds.
func (b RowCheckbox) Paint(buf *surface.CellBuffer, x, y int, tokens *TokenSet, bg cell.Color, role SemanticColor, state ControlState) {
	if b.W < CheckboxWidth(tokens) || b.H < 1 {
		return
	}
	var attrs cell.Attrs
	switch state {
	case StateFocused:
		bg, attrs = tokens.Color(ColorSelection), cell.AttrBold
	case StateHovered:
		bg = tokens.Color(ColorHover)
	}
	FillRect(buf, x, y, b.Rect, cell.BlankCell(bg))
	buf.WriteString(x+b.X, y+b.Y, checkboxMark(tokens, b.Checked, b.Mixed), tokens.Color(role), bg, attrs)
}

func (b *ToggleButton) paintTrack(buf *surface.CellBuffer, x, y int, r Rect, state ControlState) {
	t := b.tokens
	switch state {
	case StateHovered:
		FillRect(buf, x, y, r, cell.BlankCell(t.Color(ColorHover)))
	case StateFocused:
		FillRect(buf, x, y, r, cell.BlankCell(t.Color(ColorSelection)))
	}
	track, knob := t.Color(ColorBorder), t.Color(ColorMuted)
	if b.checked {
		track, knob = t.Color(ColorSuccess), t.Color(ColorFg)
	}
	if b.busy {
		track = t.Color(ColorMuted)
	} else if b.disabled {
		track, knob = t.Color(ColorPopupSubtleBg), t.Color(ColorBorder)
	} else if state == StateHovered {
		knob = t.Color(ColorAccent)
	}
	n := min(4, max(0, r.W-2))
	for i := range n {
		fill := track
		if (i >= n/2) == b.checked {
			fill = knob
		}
		buf.Set(x+r.X+1+i, y+r.Y, cell.BlankCell(fill))
	}
}

// paintCard paints the switch row of SetCard.
func (b *ToggleButton) paintCard(buf *surface.CellBuffer, originX, originY int, r Rect) {
	t := b.tokens
	behind := t.Color(ColorBg)
	if b.surfaceSet {
		behind = t.Color(b.surfaceRole)
	}
	fill := t.Color(ColorPopupBg)
	if fill.Equal(behind) {
		fill = t.Color(ColorPopupSubtleBg) // a card on a sheet
	}
	PaintRoundedRect(buf, originX, originY, r, fill, behind, t)
	lines := 1
	if b.cardText != "" {
		lines = 2
	}
	x, y := originX+r.X+PhoneMargin, originY+r.Y+(r.H-lines)/2
	if b.cardIcon != "" {
		ink := t.Color(ColorMuted)
		if b.checked {
			ink = t.Color(ColorAccent)
		}
		PaintIcon(buf, x, y, b.cardIcon, ink, fill, true, lines == 2)
		x += LargeIconCols + 2
	}
	switchX := originX + r.X + r.W - PhoneMargin - PhoneSwitchCols
	room := max(0, switchX-2-x)
	ink := t.Color(ColorFg)
	if b.disabled && !b.busy {
		ink = t.Color(ColorMuted)
	}
	buf.WriteString(x, y, rendering.TruncateVisual(b.label, room, "…"), ink, fill, cell.AttrBold)
	if lines == 2 {
		buf.WriteString(x, y+1, rendering.TruncateVisual(b.cardText, room, "…"), t.Color(ColorMuted), fill, 0)
		b.tokens.OffsetLine(buf, x, y, x+room, LeadTitle)
		b.tokens.OffsetLine(buf, x, y+1, x+room, LeadNote)
	}
	PaintTouchSwitch(buf, switchX, originY+r.Y+(r.H-1)/2, b.checked, b.busy, b.disabled, t, fill)
}

func (b *ToggleButton) paintChip(buf *surface.CellBuffer, originX, originY int, r Rect, st ControlState) {
	fg, bg, attr := b.tokens.Color(ColorMuted), b.tokens.Color(ColorPopupSubtleBg), cell.Attrs(0)
	if b.surfaceSet {
		bg = b.tokens.Color(b.surfaceRole)
	}
	if b.checked {
		fg, attr = b.tokens.Color(ColorAccent), cell.AttrBold
		if !b.inline {
			bg = b.tokens.Color(ColorSelection)
			if b.tokens.Chips() {
				fg = b.tokens.Color(ColorFg) // the fill says it
			}
		}
	}
	if b.part && (!b.finger || r.H < PhoneTargetRows) {
		b.paintPart(buf, originX+r.X, originY+r.Y, r.W, st)
		return
	}
	switch st {
	case StateFocused, StateHovered:
		bg = b.tokens.Color(ColorHover)
		if !b.checked {
			fg = b.tokens.Color(ColorFg)
		}
	case StateDisabled:
		if !b.surfaceSet || !b.checked || b.busy {
			fg = b.tokens.Color(ColorMuted)
		}
	}
	if b.finger && r.H >= PhoneTargetRows {
		b.paintTouchChip(buf, originX, originY, r)
		return
	}
	FillRect(buf, originX, originY, r, cell.BlankCell(bg))
	buf.WriteString(originX+r.X+1, originY+r.Y, rendering.TruncateVisual(b.label, max(0, r.W-2), "…"), fg, bg, attr)
	if !b.inline {
		behind := ColorPopupBg
		if b.surfaceSet {
			behind = b.surfaceRole
		}
		roundRows(buf, Rect{X: originX + r.X, Y: originY + r.Y, W: r.W, H: 1}, nil, b.tokens.Color(behind), b.tokens)
	}
}

// SetTrackPart makes the chip one of a few choices that lie on one track, as a
// form draws them. first and last have the round ends of the track.
func (b *ToggleButton) SetTrackPart(first, last bool) { b.part, b.first, b.last = true, first, last }

func (b *ToggleButton) paintPart(buf *surface.CellBuffer, x, y, w int, st ControlState) {
	t := b.tokens
	behind, box, chosen, ink := t.Color(ColorBg), t.Color(ColorPopupSubtleBg), t.Color(ColorSelection), t.Color(ColorMuted)
	if b.surfaceSet {
		behind = t.Color(b.surfaceRole)
	}
	switch st {
	case StateFocused:
		chosen, ink = t.Color(ColorPopupButtonBg), t.Color(ColorFg)
	case StateHovered:
		ink = t.Color(ColorFg)
	}
	if b.checked {
		ink = legible(t.Color(ColorFg), chosen)
	}
	FillRect(buf, 0, 0, Rect{X: x, Y: y, W: w, H: 1}, cell.BlankCell(box))
	at, total := 1, w+2
	if b.first {
		at, total = 0, total-1
		if t.Chips() {
			shapeDrop.paintEnd(buf, x, y, false, true, true, box, behind, t)
		}
	}
	if b.last {
		total--
		if t.Chips() {
			shapeDrop.paintEnd(buf, x+w-1, y, true, true, true, box, behind, t)
		}
	}
	paintSegment(buf, x-at, y, total, cycleSegment{x: at, w: w}, b.label, b.checked, ink, chosen, box, behind, t)
}

// paintTouchChip draws a filter for a finger: a quiet pill on the middle row
// of its touch target while off, and an accent pill while on.
func (b *ToggleButton) paintTouchChip(buf *surface.CellBuffer, originX, originY int, r Rect) {
	t := b.tokens
	behind := t.Color(ColorBg)
	if b.surfaceSet {
		behind = t.Color(b.surfaceRole)
	}
	fill, ink, attr := FilterSurface(t), t.Color(ColorFg), cell.Attrs(0)
	if b.disabled {
		ink = t.Color(ColorMuted)
	}
	pill := Rect{X: r.X, Y: r.Y + r.H/2, W: rendering.VisibleWidth(b.label) + 2, H: 1}
	pill.X += r.W - pill.W // chips end on the owner's edge
	if b.checked && !b.disabled {
		fill = t.Color(ColorAccent)
		ink, attr = cell.ContrastColor(fill), cell.AttrBold
	}
	PaintRoundedRect(buf, originX, originY, pill, fill, behind, t)
	buf.WriteString(originX+pill.X+1, originY+pill.Y, b.label, ink, fill, attr)
}

func (b *ToggleButton) Handle(_ EventContext, evt Event) EventResult {
	if b.disabled {
		return EventResult{}
	}
	switch evt.Kind {
	case EventKey:
		if evt.Key.Code == tea.KeyEsc && b.cancelID != "" {
			return EventResult{Handled: true, Action: &Action{ID: b.cancelID}, Invalidate: InvalidatePaint}
		}
		if evt.Key.Code == tea.KeyEnter || evt.Key.Code == tea.KeySpace {
			return EventResult{Handled: true, Action: &Action{ID: b.actionID}, Invalidate: InvalidatePaint}
		}
	case EventMouseClick:
		if evt.MouseClick.Button == tea.MouseLeft {
			return EventResult{Handled: true, Action: &Action{ID: b.actionID}, Invalidate: InvalidatePaint}
		}
	}
	return EventResult{}
}

func (b *ToggleButton) Semantics() Semantics {
	sem := Semantics{Role: RoleButton, Label: b.label, Selected: b.checked, Disabled: b.disabled}
	if b.mixed {
		sem.Value = "Some selected"
	}
	return sem
}
