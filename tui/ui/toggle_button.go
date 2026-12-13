package ui

import (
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
	track        bool
	busy         bool
	chip         bool
	checkbox     bool
	tokens       *TokenSet
	surfaceRole  SemanticColor
	surfaceSet   bool
}

// SetChip paints the toggle as a filter chip: a padded label that takes the
// selection fill and accent ink while on, never a bracketed button, so a
// filter state never reads as a command.
func (b *ToggleButton) SetChip(enabled bool) { b.chip = enabled }

// SetCheckboxChrome shows a check box before the toggle label.
func (b *ToggleButton) SetCheckboxChrome(enabled bool) { b.checkbox = enabled }

// NewToggleButton creates a compact checkable action control.
func NewToggleButton(id ComponentID, label, actionID string, tokens *TokenSet) *ToggleButton {
	return &ToggleButton{Base: NewBase(id), label: label, actionID: actionID, tokens: tokens}
}

// SetTokens updates the theme token set.
// NewRememberChoiceToggle is the shared Do not ask again control.
func NewRememberChoiceToggle(id ComponentID, action string, tokens *TokenSet) *ToggleButton {
	toggle := NewToggleButton(id, "Do not ask again", action, tokens)
	toggle.SetCheckboxChrome(true)
	toggle.SetSwitchChrome(true)
	return toggle
}

// SetSurfaceBackground sets the resting fill of a quiet toggle. Inline chips
// indicate selection with bold accent ink instead of a separate background.
func (b *ToggleButton) SetSurfaceBackground(role SemanticColor) {
	b.surfaceRole, b.surfaceSet = role, true
}

func (b *ToggleButton) SetTokens(tokens *TokenSet) { b.tokens = tokens }

func (b *ToggleButton) SetLabel(label string) { b.label = label }

// SetSwitchChrome uses a quiet unselected track and a persistent selected
// background, rather than the standalone action-button background.
func (b *ToggleButton) SetSwitchChrome(enabled bool) { b.switchChrome = enabled }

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

func (b *ToggleButton) Measure(_ LayoutContext, cs Constraints) Size {
	if b.track {
		return cs.ClampSize(Size{W: 6, H: 1})
	}
	w := rendering.VisibleWidth(b.label)
	if b.chip {
		w += 2
	}
	if b.checkbox {
		w += 4 // [ ] plus a separating space
	}
	return cs.ClampSize(Size{W: w, H: 1})
}

func (b *ToggleButton) Layout(_ LayoutContext, r Rect) { b.SetBounds(r) }

func (b *ToggleButton) Paint(buf *surface.CellBuffer, originX, originY int, ctx PaintContext) {
	r := b.Bounds()
	if r.Empty() {
		return
	}
	st := ResolveControlState(b.disabled, ctx.Focused, false, false, ctx.Hovered)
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
				fg, bg = b.tokens.Color(ColorAccent), b.tokens.Color(ColorSelection)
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
	if b.switchChrome && (b.checked || b.mixed) {
		attr = cell.AttrBold
	}
	label := b.label
	if b.checkbox {
		label = checkboxMark(b.checked, b.mixed) + " " + label
	}
	buf.WriteString(originX+r.X, originY+r.Y, rendering.TruncateVisual(label, r.W, ""), fg, bg, attr)
}

// CheckboxWidth is the width of one compact checkbox, without its label.
const CheckboxWidth = 3

func checkboxMark(checked, mixed bool) string {
	if mixed {
		return "[-]"
	}
	if checked {
		return "[x]"
	}
	return "[ ]"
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
	if b.W < CheckboxWidth || b.H < 1 {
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
	buf.WriteString(x+b.X, y+b.Y, checkboxMark(b.Checked, b.Mixed), tokens.Color(role), bg, attrs)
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

func (b *ToggleButton) paintChip(buf *surface.CellBuffer, originX, originY int, r Rect, st ControlState) {
	fg, bg, attr := b.tokens.Color(ColorMuted), b.tokens.Color(ColorPopupSubtleBg), cell.Attrs(0)
	if b.checked {
		fg, bg, attr = b.tokens.Color(ColorAccent), b.tokens.Color(ColorSelection), cell.AttrBold
	}
	if b.surfaceSet {
		bg = b.tokens.Color(b.surfaceRole)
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
	FillRect(buf, originX, originY, r, cell.BlankCell(bg))
	buf.WriteString(originX+r.X+1, originY+r.Y, rendering.TruncateVisual(b.label, max(0, r.W-2), "…"), fg, bg, attr)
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
