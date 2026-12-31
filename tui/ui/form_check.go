package ui

import (
	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
)

// A form on a desktop has one control for each kind of choice. On and off is a
// check box with its label beside it, two or three choices are a track, and
// more choices are a list that opens. So a person knows what a control does
// from its shape.

// trackChoices is the number of choices that a track shows at most.
const trackChoices = 3

// useLists turns the long choices of a model into lists.
func (m *FormModel) useLists() {
	if m == nil {
		return
	}
	for _, field := range m.fields {
		if field.Type != FieldCycle || field.Style == StyleSwitch {
			continue
		}
		if len(field.Options) > trackChoices {
			field.Type, field.stepped = FieldSelect, true
		} else {
			field.Style = StyleSegmented
		}
	}
}

// fitTracks turns a track that has no room for its choices into a list, and
// back when the form is wide enough again.
func (f *Form) fitTracks(width int) {
	if f.compact || f.phone() || f.model == nil || width <= 0 {
		return
	}
	label := f.labelWidthAt(width)
	for i, field := range f.fields {
		state := field.FieldState()
		if state.Style != StyleSegmented || state.Type != FieldCycle && !state.stepped {
			continue
		}
		field.SetLabelWidth(label)
		field.stacked = f.stackFields(width) && field.canStack()
		was := state.Type
		state.Type = FieldCycle
		if len(state.Options) > trackChoices || field.isStepper(width) {
			state.Type = FieldSelect
		}
		state.stepped = state.Type == FieldSelect
		if state.Type == was {
			continue
		}
		// Only this control is new: a list that is open elsewhere stays open.
		control := NewBoundFormField(field.ID(), f.model, state, f.tokens)
		control.section = field.section
		f.dress(control)
		f.fields[i] = control
	}
}

// checkRow reports a check box with its label beside it. A switch with other
// words than on and off shows them in the value column.
func (ff *FormField) checkRow() bool {
	if ff.compact || ff.phone || ff.field.Label == "" {
		return false
	}
	switch ff.field.Type {
	case FieldToggle, FieldCheckbox:
		return true
	case FieldCycle:
		return ff.field.Style == StyleSwitch && ff.switchText() == ""
	}
	return false
}

// checkLabel is the label with the marks of the field.
func (ff *FormField) checkLabel(width int) string {
	label := ff.field.Label
	if ff.field.Required {
		label += " *"
	}
	if ff.field.Dirty && !ff.hideModified {
		label += " " + DefaultGlyphsFromTokens(ff.tokens).Modified
	}
	return rendering.TruncateVisual(label, max(1, width), "…")
}

// checkTextX is the column of the label after the check box.
func (ff *FormField) checkTextX() int {
	return rendering.VisibleWidth(checkboxLead(ff.tokens, true, false))
}

// checkWidth is the columns that a press on the check box can hit: the box, its
// label and a blank column.
func (ff *FormField) checkWidth(width int) int {
	x := ff.checkTextX()
	return min(width, x+rendering.VisibleWidth(ff.checkLabel(width-x-1))+1)
}

func (ff *FormField) paintCheckRow(buf *surface.CellBuffer, x, y int, r Rect, focused, hovered bool, fg, muted, bg cell.Color) {
	fill := bg
	if (focused || hovered) && !ff.field.Disabled {
		fill = ff.boxBG(focused, hovered, bg)
		start := 0
		if left := buf.Get(x-1, y); x > 0 && (left.Char == ' ' || left.Char == 0) {
			start = 1 // the fill starts in the margin, like the one of a table row
		}
		ff.paintPlace(buf, x-start, y, ff.checkWidth(r.W)+start, fill, bg)
	}
	ink, mark := fg, muted
	switch {
	case ff.field.Disabled || ff.field.ReadOnly:
		ink = muted
	case ff.switchOn():
		mark = legible(ff.tokensColor(ColorPopupButtonBg, fg), fill)
	}
	attr := cell.Attrs(0)
	if focused && ff.tokens.Lines() {
		attr = cell.AttrBold // the fill does not show with 16 colors
	}
	at := ff.checkTextX()
	buf.WriteString(x, y, checkboxMark(ff.tokens, ff.switchOn(), false), mark, fill, 0)
	buf.WriteString(x+at, y, ff.checkLabel(r.W-at-1), ink, fill, attr)
	ff.notes(max(1, r.W-at), func(i int, text string, role SemanticColor) {
		if i+1 < r.H {
			buf.WriteString(x+at, y+i+1, text, ff.tokensColor(role, muted), bg, 0)
		}
	})
}

// roundCorners marks the corners of a filled box of several rows. The shell
// rounds them like those of a window (Host.RoundBoxes).
func roundCorners(buf *surface.CellBuffer, r Rect, fill cell.Color, tokens *TokenSet) {
	if !tokens.Chips() || r.W < 4 || r.H < 2 {
		return
	}
	right, bottom := r.X+r.W-1, r.Y+r.H-1
	for _, y := range [2]int{r.Y, bottom} {
		buf.Set(r.X, y, cell.NewCell(edgeLeft, fill, fill, 0))
		buf.Set(right, y, cell.NewCell(edgeRight, fill, fill, 0))
	}
}

// roundBox is the box of a field that has several rows, in the field.
func (ff *FormField) roundBox() Rect {
	if ff.compact || ff.phone || !ff.tokens.Chips() {
		return Rect{}
	}
	r := ff.Bounds()
	box := Rect{X: ff.valueX(r.W), Y: ff.valueRow(), W: ff.boxWidth(r.W)}
	switch {
	case ff.field.Type == FieldTextArea && !ff.field.ReadOnly && ff.area != nil:
		box.H = ff.area.Bounds().Y - ff.valueRow() + ff.area.Bounds().H
	case ff.field.Type == FieldKeyValues && ff.grid != nil:
		box.H = ff.keyValuesHeight()
	}
	if box.H < 2 {
		return Rect{}
	}
	return box
}

// PaintTextBox fills the box of a text area that stands in a window of its own.
// It looks as the text area of a form does; the owner reports the box to its
// host too (RoundBoxer).
func PaintTextBox(buf *surface.CellBuffer, r Rect, fill cell.Color, tokens *TokenSet) {
	FillRect(buf, 0, 0, r, cell.BlankCell(fill))
	roundCorners(buf, r, fill, tokens)
}
