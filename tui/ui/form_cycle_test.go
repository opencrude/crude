package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/theme"
)

// paintedForm lays out and paints a spacious settings-style form.
func paintedForm(t *testing.T, fields ...*FieldState) (*Form, *FormModel, *surface.CellBuffer) {
	t.Helper()
	tokens := NewTokenSet(theme.DefaultDark())
	model := NewFormModel()
	for _, field := range fields {
		model.AddField(field)
	}
	form := NewForm("form", model, "", "", tokens)
	form.SetHideDescriptions(true)
	form.Layout(LayoutContext{}, Rect{W: 90, H: 10})
	buf := surface.NewCellBuffer(90, 10)
	form.Paint(buf, 0, 0, PaintContext{})
	return form, model, buf
}

func clickField(form *Form, id string, x int) {
	field := form.Field(id)
	field.Handle(EventContext{LocalX: x, LocalY: 0}, Event{Kind: EventMouseClick, MouseClick: tea.MouseClickMsg{Button: tea.MouseLeft}})
}

// Two or three choices lie beside each other. More of them are a list, which
// Left and Right change without opening it.
func TestNumberOfChoicesDecidesTheControl(t *testing.T) {
	few := CycleFieldState("few", "Theme", []string{"one", "two", "three"}, "two", "")
	many := CycleFieldState("many", "Speed", []string{"a", "b", "c", "d"}, "b", "")
	form, model, buf := paintedForm(t, few, many)
	text := formBufferPlain(buf)
	if !strings.Contains(text, "one  two  three") || strings.Contains(text, "a  b") || strings.ContainsAny(text, "‹›") {
		t.Fatalf("the controls do not follow their choices:\n%s", text)
	}
	clickField(form, "few", formColOf(buf, 0, "three"))
	if got := model.Field("few").Value.String(); got != "three" {
		t.Fatalf("a press on three chose %q", got)
	}
	list := form.Field("many")
	for _, step := range []struct {
		key  rune
		want string
	}{{tea.KeyRight, "c"}, {tea.KeyRight, "d"}, {tea.KeyLeft, "c"}} {
		list.Handle(EventContext{}, KeyEvent(tea.KeyPressMsg{Code: step.key}))
		if got := model.Field("many").Value.String(); got != step.want || list.SelectOpen() {
			t.Fatalf("got %q, want %q in the closed list", got, step.want)
		}
	}
	list.Handle(EventContext{}, KeyEvent(tea.KeyPressMsg{Code: tea.KeyEnter}))
	if !list.SelectOpen() {
		t.Fatal("Enter does not open the list")
	}
}

func TestSegmentedClickSelectsThatSegment(t *testing.T) {
	segments := SegmentedFieldState("severity", "Show", []FormOption{{ID: "error", Label: "Errors"}, {ID: "warning", Label: "Warnings"}, {ID: "hint", Label: "Hints"}}, "error", "")
	form, model, buf := paintedForm(t, segments)
	x := formColOf(buf, 0, "Hints")
	if x < 0 || formColOf(buf, 0, "Warnings") < 0 {
		t.Fatalf("segments not painted inline:\n%s", formBufferPlain(buf))
	}
	clickField(form, "severity", x)
	if got := model.Field("severity").Value.String(); got != "hint" {
		t.Fatalf("clicked Hints, selected %q", got)
	}
}

// A check box has its label beside it, and check boxes that follow each other
// stand close together. A press on the box or the label changes it. A press on
// the empty space after the label does not.
func TestCheckBoxesStandBesideTheirLabels(t *testing.T) {
	form, model, buf := paintedForm(t, BoolFieldState("on", "Enabled", true, ""), BoolFieldState("off", "Hidden", false, ""))
	form.SetFieldGap(1)
	form.Layout(LayoutContext{}, form.Bounds())
	form.Paint(buf, 0, 0, PaintContext{})
	if a, b := formRowText(buf, 0), formRowText(buf, 1); !strings.HasPrefix(a, "[x] Enabled") || !strings.HasPrefix(b, "[ ] Hidden") {
		t.Fatalf("rows %q and %q", a, b)
	}
	clickField(form, "off", 40)
	if got := model.Field("off").Value.String(); got != "off" {
		t.Fatal("a press on the empty space changed the check box")
	}
	for i, x := range []int{2, 7} {
		clickField(form, "off", x)
		if got := model.Field("off").Value.String(); got != []string{"on", "off"}[i] {
			t.Fatalf("a press in column %d left it %q", x, got)
		}
	}
}

// Number inputs are short boxes with their unit beside them, never a slab
// spanning the pane.
func TestUnitFieldIsContentSized(t *testing.T) {
	form, _, buf := paintedForm(t, NumberFieldState("delay", "Update delay", 300, "ms", ""))
	if formColOf(buf, 0, "ms") < 0 {
		t.Fatalf("unit not painted:\n%s", formBufferPlain(buf))
	}
	if w := form.Field("delay").Control().Bounds().W; w > 20 {
		t.Fatalf("number input width %d, want a short box", w)
	}
}

func TestHelpFieldFollowsHoverThenFocus(t *testing.T) {
	form, _, _ := paintedForm(t, BoolFieldState("a", "Alpha", true, "alpha help"), BoolFieldState("b", "Beta", true, "beta help"))
	if got := form.HelpField(); got == nil || got.ID != "a" {
		t.Fatalf("help = %+v, want focused alpha", got)
	}
	form.hovered = 1
	if got := form.HelpField(); got == nil || got.ID != "b" {
		t.Fatalf("help = %+v, want hovered beta", got)
	}
}

func TestUnitFieldKeepsItsUnitInsideNarrowBounds(t *testing.T) {
	for _, width := range []int{36, 40, 42, 50, 90} {
		for _, compact := range []bool{false, true} {
			form, model, _ := paintedForm(t, NumberFieldState("tab-size", "Tab size", 8, "columns", ""))
			form.SetCompact(compact)
			form.Layout(LayoutContext{}, Rect{W: width, H: 5})
			buf := surface.NewCellBuffer(width, 5)
			form.Paint(buf, 0, 0, PaintContext{})
			if !strings.Contains(formBufferPlain(buf), "columns") {
				t.Fatalf("width=%d compact=%t clipped number unit: %s", width, compact, formBufferPlain(buf))
			}
			field := form.Field("tab-size")
			if field.unitInputWidth(1, 12, 3) != 1 {
				t.Fatal("unit reservation exceeded available width")
			}
			control := field.Control()
			if formColOf(buf, 0, "columns") < control.Bounds().X+control.Bounds().W {
				t.Fatal("unit not reserved in input geometry")
			}
			field.Handle(EventContext{}, Event{Kind: EventKey, Key: tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl}})
			field.Handle(EventContext{}, Event{Kind: EventKey, Key: tea.KeyPressMsg{Code: '2', Text: "2"}})
			if model.Field("tab-size").Value.String() != "2" {
				t.Fatal("narrow number input lost native editing")
			}
		}
	}
}

func TestNarrowUnitFieldKeepsTheNumberVisibleAtTheEndCaret(t *testing.T) {
	form, _, _ := paintedForm(t,
		NumberFieldState("tab-size", "Tab size", 8, "columns", ""),
		NumberFieldState("wrap", "Preferred wrapping column", 80, "columns", ""),
	)
	form.Layout(LayoutContext{}, Rect{W: 26, H: 4})
	if !form.FocusField("tab-size") {
		t.Fatal("could not focus the number")
	}
	form.Handle(EventContext{}, KeyEvent(tea.KeyPressMsg{Code: tea.KeyEnd}))
	form.Layout(LayoutContext{}, Rect{W: 26, H: 4})
	buf := surface.NewCellBuffer(26, 4)
	form.Paint(buf, 0, 0, PaintContext{Focused: true})
	if got := formBufferPlain(buf); formColOf(buf, 0, "8") < 0 {
		t.Fatalf("narrow unit hid its number despite space to show it:\n%s", got)
	}
}

func TestPhoneNumberShowsUnitsOnlyForNumbers(t *testing.T) {
	for _, width := range []int{24, 48} {
		for _, value := range []string{"", "9000"} {
			field := TextFieldState("keep", "Keep word for word", value, "")
			field.Numeric, field.Unit, field.Placeholder = true, "tokens", "Automatic"
			form, _, _ := paintedForm(t, field)
			form.Layout(LayoutContext{Compact: true, Touch: true}, Rect{W: width, H: 10})
			buf := surface.NewCellBuffer(width, 10)
			form.Paint(buf, 0, 0, PaintContext{})
			text := formBufferPlain(buf)
			if value == "" && (!strings.Contains(text, "Automatic") || strings.Contains(text, "tokens")) || value != "" && (!strings.Contains(text, value) || !strings.Contains(text, "tokens")) {
				t.Errorf("width %d, value %q:\n%s", width, value, text)
			}
		}
	}
}
