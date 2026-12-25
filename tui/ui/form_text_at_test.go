package ui

import (
	"testing"

	"crude/tui/theme"
)

// One tap in a text field of a form brings the keyboard, also when another
// field has the focus.
func TestTextAtFindsTheFieldUnderAPress(t *testing.T) {
	model := NewFormModel()
	model.AddField(ToggleFieldState("switch", "Switch", false, ""))
	model.AddField(TextFieldState("name", "Name", "crude", ""))
	form := NewForm("form", model, "", "", NewTokenSet(theme.DefaultDark()))
	host := NewHost(theme.DefaultDark(), form)
	host.Resize(40, 6)
	host.Layout()
	host.Focus(form.ID())
	field, other := form.fields[1].Bounds(), form.fields[0].Bounds()
	if !host.TextAt(field.X+field.W-2, field.Y) {
		t.Fatal("a tap on the text field does not count as a tap in text")
	}
	if host.TextAt(other.X+other.W-2, other.Y) {
		t.Fatal("a tap on the switch counts as a tap in text")
	}
}
