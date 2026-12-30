package ui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/internal/qrcode"
	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
)

func TestFormRoutesPasteAndMouseToRetainedFields(t *testing.T) {
	tokens := NewTokenSet(theme.DefaultDark())
	textValue := StringValue("before")
	cycleValue := StringValue("one")
	model := NewFormModel()
	model.AddField(&FieldState{ID: "text", Label: "Text", Type: FieldText, Value: textValue, Initial: textValue})
	model.AddField(&FieldState{ID: "cycle", Label: "Cycle", Type: FieldCycle, Value: cycleValue, Initial: cycleValue, Options: []FormOption{{ID: "one", Label: "one"}, {ID: "two", Label: "two"}}})
	form := NewForm("form", model, "Form", "Shared field interactions", tokens)
	host := NewHost(theme.DefaultDark(), form)
	host.RegisterTree(form)
	host.Resize(60, 10)
	host.Layout()
	host.Focus(form.ID())

	host.Handle(tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
	host.Handle(tea.PasteMsg{Content: "after"})
	if got := model.Field("text").Value.String(); got != "after" {
		t.Fatalf("pasted text=%q, want after", got)
	}
	host.Handle(tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
	request := host.Handle(tea.KeyPressMsg{Code: 'v', Mod: tea.ModCtrl})
	if request.Action == nil || request.Action.ID != ActionTextPaste {
		t.Fatalf("Ctrl+V action=%+v", request.Action)
	}
	target, ok := request.Action.Payload.(ClipboardPasteTarget)
	if !ok || !target.PasteActive() {
		t.Fatalf("Ctrl+V target=%T active=%v", request.Action.Payload, ok && target.PasteActive())
	}
	target.PasteText("native")
	if got := model.Field("text").Value.String(); got != "native" {
		t.Fatalf("targeted Ctrl+V paste=%q", got)
	}

	// Click the right half of the second field's control (it starts after
	// the title, detail, divider, first row and the breathing gap).
	cycle := form.Field("cycle")
	host.Handle(tea.MouseClickMsg{X: cycle.Bounds().X + cycle.valueX(cycle.Bounds().W) + cycle.boxWidth(cycle.Bounds().W) - 2, Y: cycle.Bounds().Y, Button: tea.MouseLeft})
	if got := model.Field("cycle").Value.String(); got != "two" {
		t.Fatalf("mouse cycle value=%q, want two", got)
	}
	replacement := NewFormModel()
	replacement.AddField(TextFieldState("text", "Text", "", ""))
	form.SetForm(replacement, "Form", "")
	form.FocusFirst()
	target.PasteText("late")
	if target.PasteActive() || replacement.Field("text").Value.String() != "" {
		t.Fatal("late paste reached a replacement field at the same index")
	}
}

func TestSpaciousFormUsesRoomOnlyWhereNeeded(t *testing.T) {
	value := strings.Repeat("path/", 14) + "terminal"
	model := NewFormModel()
	model.AddField(TextFieldState("path", "Folder", value, ""))
	model.AddField(&FieldState{ID: "nav", Label: "Destination", Type: FieldNav, Columns: []string{value, "Regional"}})
	model.AddField(&FieldState{ID: "secret", Label: "Secret", Type: FieldPassword, Value: StringValue(value)})
	model.AddField(&FieldState{ID: "short", Label: "Code", Type: FieldText, Width: 12, Value: StringValue("42")})
	form := NewForm("form", model, "", "", NewTokenSet(theme.DefaultDark()))
	for _, w := range []int{160, 45, 160} {
		form.Layout(LayoutContext{}, Rect{W: w, H: 10})
		buf := surface.NewCellBuffer(w, 10)
		form.Paint(buf, 0, 0, PaintContext{Focused: true})
		text := formBufferPlain(buf)
		if w == 160 && strings.Count(text, value) != 2 || !strings.Contains(text, "Regional") {
			t.Fatalf("width %d: public values clipped or password exposed:\n%s", w, text)
		}
		if form.Field("secret").boxWidth(w) > wideControlW || form.Field("short").boxWidth(w) != 12 {
			t.Fatalf("width %d: masked or explicitly sized box expanded", w)
		}
	}
}

func TestSpaciousEditRefitsImmediately(t *testing.T) {
	model := NewFormModel()
	model.AddField(TextFieldState("path", "Path", "", ""))
	th := theme.DefaultDark()
	form := NewForm("form", model, "", "", NewTokenSet(th))
	host := NewHost(th, form)
	host.Resize(144, 9)
	host.Focus(form.ID())
	buf := surface.NewCellBuffer(144, 9)
	host.Paint(buf)
	start := form.Field("path").Control().Bounds()
	value := strings.Repeat("long/", 16) + "target"
	for _, clipboard := range []bool{false, true} {
		if clipboard {
			request := host.Handle(tea.KeyPressMsg{Code: 'v', Mod: tea.ModCtrl})
			request.Action.Payload.(ClipboardPasteTarget).PasteText(value)
		} else {
			host.Handle(tea.PasteMsg{Content: value})
		}
		host.Paint(buf)
		if !strings.Contains(formRowText(buf, 0), value) {
			t.Fatalf("paste clipped the new value: %s", formRowText(buf, 0))
		}
		host.Handle(tea.KeyPressMsg{Code: 'z', Mod: tea.ModCtrl})
		host.Paint(buf)
		if control := form.Field("path").Control(); control.Bounds() != start || control.Value() != "" {
			t.Fatalf("undo did not restore the original box and value: %+v %q", control.Bounds(), control.Value())
		}
	}
}

func TestFormHideDescriptionsPreservesTextareaAndErrors(t *testing.T) {
	tokens := NewTokenSet(theme.DefaultDark())
	model := NewFormModel()
	name := TextFieldState("name", "Name", "", "Helpful but too wide on narrow terminals")
	name.Errors = []string{"Name required"}
	model.AddField(name)
	area := TextAreaFieldState("body", "Extra JSON", "{}", "The request body is merged with template fields")
	area.Rows = 3
	model.AddField(area)
	form := NewForm("form", model, "", "", tokens)
	form.SetFieldGap(1)
	form.Layout(LayoutContext{}, Rect{W: 40, H: 12})
	withDescriptions := form.Scroll().Content()
	form.SetHideDescriptions(true)
	form.SetFieldGap(0)
	form.Layout(LayoutContext{}, Rect{W: 40, H: 12})
	if form.Scroll().Content() >= withDescriptions || form.Field("body").Bounds().H < 3 {
		t.Fatal("hiding help rows collapsed the textarea or kept clipped height")
	}
	buf := surface.NewCellBuffer(40, 12)
	form.Paint(buf, 0, 0, PaintContext{})
	var painted strings.Builder
	for y := range 12 {
		for x := range 40 {
			painted.WriteRune(buf.Get(x, y).Char)
		}
	}
	if strings.Contains(painted.String(), "Helpful but too wide") || !strings.Contains(painted.String(), "Name required") {
		t.Fatalf("help leaked or validation disappeared in narrow form: %q", painted.String())
	}
	if model.Field("name").Description == "" {
		t.Fatal("hidden visual help was removed from semantic field state")
	}
}

func TestImportantDescriptionSurvivesNarrowHelpPolicyWithoutBlockingSave(t *testing.T) {
	model := NewFormModel()
	field := ToggleFieldState("image", "Images", false, "Inconsistent: override no; card yes.")
	field.DescriptionImportant = true
	model.AddField(field)
	form := NewForm("form", model, "", "", NewTokenSet(theme.DefaultDark()))
	form.SetHideDescriptions(true)
	form.Layout(LayoutContext{}, Rect{W: 38, H: 5})
	buf := surface.NewCellBuffer(38, 5)
	form.Paint(buf, 0, 0, PaintContext{})
	var painted strings.Builder
	for y := range 5 {
		for x := range 38 {
			painted.WriteRune(buf.Get(x, y).Char)
		}
	}
	model.ValidateAll()
	if !strings.Contains(painted.String(), "Inconsistent") || field.HasErrors() {
		t.Fatal("capability warning was hidden or became a blocking validation error")
	}
}

func TestActionBarPaintsSemanticVariants(t *testing.T) {
	tokens := NewTokenSet(theme.DefaultDark())
	bar := NewActionBar("actions", tokens,
		ActionBarButton{Label: "Save", Action: "save", Variant: VariantPrimary, Enabled: true},
		ActionBarButton{Label: "Delete", Action: "delete", Variant: VariantDanger, Enabled: true},
	)
	bar.SetAlignEnd(false)
	bar.SetSurfaceBackground(ColorPopupBg)
	bar.Layout(LayoutContext{Theme: theme.DefaultDark()}, Rect{W: 40, H: 1})
	buf := surface.NewCellBuffer(40, 1)
	bar.Paint(buf, 0, 0, PaintContext{Theme: theme.DefaultDark()})
	surfaceBG := tokens.Color(ColorPopupBg)
	if got := buf.Get(1, 0).BG; !got.Equal(surfaceBG) {
		t.Fatalf("idle primary background=%v, want surface %v", got, surfaceBG)
	}
	if got, want := buf.Get(1, 0).FG, tokens.Color(ColorAccent); !got.Equal(want) {
		t.Fatalf("idle primary fg=%v, want accent %v", got, want)
	}
	deleteX := bar.buttons[1].button.Bounds().X + 1
	if got, want := buf.Get(deleteX, 0).FG, tokens.Color(ColorError); !got.Equal(want) {
		t.Fatalf("idle danger fg=%v, want error %v", got, want)
	}
	bar.Paint(buf, 0, 0, PaintContext{Theme: theme.DefaultDark(), Focused: true})
	wantFill := tokens.Color(ColorAccent)
	if got := buf.Get(1, 0).BG; !got.Equal(wantFill) {
		t.Fatalf("focused button background=%v, want variant fill %v", got, wantFill)
	}
	if got, want := buf.Get(1, 0).FG, cell.ContrastColor(wantFill); !got.Equal(want) {
		t.Fatalf("focused button fg=%v, want contrast %v", got, want)
	}
}

func TestFormFieldPaintsDirtyMarkerOnModifiedLabel(t *testing.T) {
	tokens := NewTokenSet(theme.DefaultDark())
	model := NewFormModel()
	value := StringValue("4")
	model.AddField(&FieldState{ID: "tab-size", Label: "Tab size", Type: FieldText, Value: value, Initial: value})
	form := NewForm("form", model, "Form", "Dirty tracking", tokens)
	host := NewHost(theme.DefaultDark(), form)
	host.Resize(60, 8)
	host.Layout()

	paint := func() string {
		buf := surface.NewCellBuffer(60, 8)
		host.Paint(buf)
		var b strings.Builder
		for y := range 8 {
			for x := range 60 {
				if c := buf.Get(x, y); c.Char != 0 {
					b.WriteRune(c.Char)
				}
			}
			b.WriteByte('\n')
		}
		return b.String()
	}

	if plain := paint(); strings.Contains(plain, "Tab size ●") {
		t.Fatalf("unmodified field must not paint dirty marker:\n%s", plain)
	}
	model.SetValue("tab-size", StringValue("8"))
	if !model.Field("tab-size").Dirty {
		t.Fatal("field must be dirty after SetValue diverges from Initial")
	}
	if plain := paint(); !strings.Contains(plain, "Tab size ●") {
		t.Fatalf("dirty field must paint ● marker on the label:\n%s", plain)
	}
	model.Commit()
	if plain := paint(); strings.Contains(plain, "Tab size ●") {
		t.Fatalf("committed field must drop the dirty marker:\n%s", plain)
	}
}

// Spacious rows are never filled: every label stays on the surface while
// focused, and the focus fill belongs to the control's own box, which starts
// on the label row in the shared value column, multi-line editors included.
func TestSpaciousLabelsStayOnSurfaceWhileControlBoxesTakeFocus(t *testing.T) {
	tokens := NewTokenSet(theme.DefaultDark())
	for _, tc := range []struct {
		name  string
		field *FieldState
	}{
		{"textarea", TextAreaFieldState("value", "Instructions", "line one\nline two", "")},
		{"key-values", KeyValuesFieldState("value", "Headers", "Name: value", "")},
		{"single-line", TextFieldState("value", "Name", "short", "")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := NewFormModel()
			model.AddField(tc.field)
			form := NewForm("form", model, "", "", tokens)
			form.Layout(LayoutContext{}, Rect{W: 55, H: 12})
			form.FocusField(tc.field.ID)
			buf := surface.NewCellBuffer(55, 12)
			form.Paint(buf, 0, 0, PaintContext{Focused: true})
			field := form.Field(tc.field.ID)
			label := field.Bounds()
			if got := buf.Get(2, label.Y).BG; !got.Equal(tokens.Color(ColorPopupBg)) {
				t.Fatalf("focused %s label background = %v, want the surface", tc.name, got)
			}
			if got := buf.Get(field.valueX(label.W), label.Y).BG; !got.Equal(fieldFill(tokens, ColorPopupBg, true)) {
				t.Fatalf("focused %s control box = %v, want the focus fill", tc.name, got)
			}
		})
	}
}

func TestFormMultiSelectTogglesChoicesWithoutLosingCursor(t *testing.T) {
	tokens := NewTokenSet(theme.DefaultDark())
	model := NewFormModel()
	value := StringsValue(nil)
	model.AddField(&FieldState{
		ID: "choices", Label: "Choices", Type: FieldMultiSelect, Value: value, Initial: value, Required: true,
		Options: []FormOption{{ID: "one", Label: "One"}, {ID: "two", Label: "Two"}},
	})
	form := NewForm("form", model, "Form", "Multiple answers", tokens)
	host := NewHost(theme.DefaultDark(), form)
	host.Resize(60, 10)
	host.Layout()
	host.Focus(form.ID())

	host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	host.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
	host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	values := model.Field("choices").Value.Strings()
	if len(values) != 2 || values[0] != "one" || values[1] != "two" {
		t.Fatalf("multi-select values=%v", values)
	}
	if selected, ok := form.Field("choices").selectList.Selected(); !ok || selected.ID != "two" {
		t.Fatalf("multi-select cursor=%#v", selected)
	}
}

func TestFormSubsectionLabelsIndentFromSectionTitles(t *testing.T) {
	tokens := NewTokenSet(theme.DefaultDark())
	model := NewFormModel()
	on := BoolValue(true)
	model.AddField(&FieldState{ID: "features", Label: "Features", Type: FieldSeparator})
	model.AddField(&FieldState{ID: "diagnostics", Label: "Diagnostics", Type: FieldToggle, Value: on, Initial: on})
	form := NewForm("form", model, "", "", tokens)
	form.Layout(LayoutContext{}, Rect{W: 40, H: 6})
	buf := surface.NewCellBuffer(40, 6)
	form.Paint(buf, 0, 0, PaintContext{})

	titleX, fieldX := -1, -1
	for y := 0; y < buf.Height(); y++ {
		for x := 0; x < buf.Width(); x++ {
			if titleX < 0 && buf.Get(x, y).Char == 'F' && x+7 < buf.Width() && buf.Get(x+1, y).Char == 'e' {
				titleX = x
			}
			if fieldX < 0 && buf.Get(x, y).Char == '[' { // its check box
				fieldX = x
			}
		}
	}
	if titleX != 0 {
		t.Fatalf("section title x=%d want 0", titleX)
	}
	if fieldX != tokens.FormIndent() {
		t.Fatalf("field label x=%d want FormIndent %d", fieldX, tokens.FormIndent())
	}
}

func TestFormPaintClipsFieldsToViewport(t *testing.T) {
	tokens := NewTokenSet(theme.DefaultDark())
	on := BoolValue(true)
	model := NewFormModel()
	for i := range 8 {
		model.AddField(&FieldState{
			ID:          fmt.Sprintf("f%d", i),
			Label:       fmt.Sprintf("Field %d", i),
			Description: "description that must not leak",
			Type:        FieldToggle,
			Value:       on,
			Initial:     on,
		})
	}
	form := NewForm("form", model, "", "", tokens)
	const formX, formY, formW, formH = 2, 2, 40, 5
	form.Layout(LayoutContext{}, Rect{X: formX, Y: formY, W: formW, H: formH})

	assertClipped := func(t *testing.T, buf *surface.CellBuffer) {
		t.Helper()
		for y := 0; y < buf.Height(); y++ {
			for x := 0; x < buf.Width(); x++ {
				inside := x >= formX && x < formX+formW && y >= formY && y < formY+formH
				if inside {
					continue
				}
				if buf.Get(x, y).Char != '#' {
					t.Fatalf("form leaked %q at (%d,%d) outside viewport", string(buf.Get(x, y).Char), x, y)
				}
			}
		}
		found := false
		for y := formY; y < formY+formH; y++ {
			for x := formX; x < formX+formW; x++ {
				if buf.Get(x, y).Char != '#' && buf.Get(x, y).Char != 0 && buf.Get(x, y).Char != ' ' {
					found = true
				}
			}
		}
		if !found {
			t.Fatal("viewport is empty after paint")
		}
	}

	paint := func() *surface.CellBuffer {
		buf := surface.NewCellBuffer(50, 16)
		sentinel := cell.Cell{Char: '#', Width: 1}
		for y := 0; y < buf.Height(); y++ {
			for x := 0; x < buf.Width(); x++ {
				buf.Set(x, y, sentinel)
			}
		}
		form.Paint(buf, 0, 0, PaintContext{})
		return buf
	}

	t.Run("bottom straddle", func(t *testing.T) {
		assertClipped(t, paint())
	})
	t.Run("top straddle", func(t *testing.T) {
		form.Scroll().ScrollTo(1)
		form.Layout(LayoutContext{}, Rect{X: formX, Y: formY, W: formW, H: formH})
		assertClipped(t, paint())
	})
	t.Run("mid scroll", func(t *testing.T) {
		form.Scroll().ScrollTo(3)
		form.Layout(LayoutContext{}, Rect{X: formX, Y: formY, W: formW, H: formH})
		assertClipped(t, paint())
	})
}

func TestFormArrowsClampAtEdgesByDefault(t *testing.T) {
	tokens := NewTokenSet(theme.DefaultDark())
	model := NewFormModel()
	empty := StringValue("")
	model.AddField(&FieldState{ID: "a", Label: "A", Type: FieldText, Value: empty, Initial: empty})
	model.AddField(&FieldState{ID: "b", Label: "B", Type: FieldText, Value: empty, Initial: empty})
	form := NewForm("form", model, "", "", tokens)
	form.Layout(LayoutContext{}, Rect{W: 40, H: 6})
	form.FocusFirst()

	res := form.Handle(EventContext{Focused: true}, KeyEvent(tea.KeyPressMsg{Code: tea.KeyUp}))
	if res.Action != nil {
		t.Fatalf("Up at first field emitted %v", res.Action)
	}

	form.FocusLast()
	res = form.Handle(EventContext{Focused: true}, KeyEvent(tea.KeyPressMsg{Code: tea.KeyDown}))
	if res.Action != nil {
		t.Fatalf("Down at last field emitted %v", res.Action)
	}

	res = form.Handle(EventContext{Focused: true}, KeyEvent(tea.KeyPressMsg{Code: tea.KeyTab}))
	if res.Action == nil || res.Action.ID != "form.exit.forward" {
		t.Fatalf("Tab at last field result=%#v", res)
	}

	form.FocusFirst()
	form.SetArrowExitsForm(true)
	res = form.Handle(EventContext{Focused: true}, KeyEvent(tea.KeyPressMsg{Code: tea.KeyUp}))
	if res.Action == nil || res.Action.ID != "form.exit.backward" {
		t.Fatalf("SetArrowExitsForm Up result=%#v", res)
	}
	form.FocusLast()
	res = form.Handle(EventContext{Focused: true}, KeyEvent(tea.KeyPressMsg{Code: tea.KeyDown}))
	if res.Action == nil || res.Action.ID != "form.exit.forward" {
		t.Fatalf("SetArrowExitsForm Down result=%#v", res)
	}
}

func TestDockedFormIsSingleLineRows(t *testing.T) {
	tokens := NewTokenSet(theme.DefaultDark())
	model := NewFormModel()
	model.AddField(&FieldState{
		ID: "multi", Label: "Multi-agent", Type: FieldCycle, Value: StringValue("off"),
		Description: "Allow this session to spawn researcher, crafter, and errand sub-agents.",
		Options:     []FormOption{{ID: "on", Label: "on"}, {ID: "off", Label: "off"}},
	})
	model.AddField(&FieldState{
		ID: "default", Label: "Main Agent", Description: "deepseek  ·  deepseek",
		Type: FieldNav, Inherited: true, InheritedFrom: "workspace",
	})
	form := NewDockedForm("form", model, "Session AI Settings", "", tokens)
	if got := form.PreferredHeight(40); got != 4 {
		t.Fatalf("compact dock height=%d, want title+rule+2 single-line fields", got)
	}
	form.Layout(LayoutContext{}, Rect{W: 72, H: 4})
	buf := surface.NewCellBuffer(72, 4)
	form.Paint(buf, 0, 0, PaintContext{Focused: true})
	var rows []string
	for y := range 4 {
		var b strings.Builder
		for x := range 72 {
			if c := buf.Get(x, y); c.Char != 0 {
				b.WriteRune(c.Char)
			}
		}
		rows = append(rows, b.String())
	}
	if strings.Contains(rows[1], "subtitle") {
		t.Fatalf("compact header painted the subtitle on the rule row: %q", rows[1])
	}
	if strings.Contains(strings.Join(rows, "\n"), "Allow this session") {
		t.Fatal("compact dock painted the multi-agent description as its own row")
	}
	if !strings.Contains(rows[3], "Main Agent") || !strings.Contains(rows[3], "deepseek") || !strings.Contains(rows[3], "inherited from workspace") {
		t.Fatalf("nav row must keep label, detail, and inheritance on one line: %q", rows[3])
	}
}

func TestDockedFormUsesShellBackground(t *testing.T) {
	th := theme.DefaultDark()
	tokens := NewTokenSet(th)
	shell := tokens.Color(ColorBg)
	popup := tokens.Color(ColorPopupBg)
	if shell.Equal(popup) {
		t.Fatal("dark theme must distinguish shell bg from popup bg")
	}
	model := NewFormModel()
	model.AddField(&FieldState{ID: "name", Label: "Name", Type: FieldText, Value: StringValue("hello")})
	form := NewDockedForm("form", model, "Docked", "Shares the chat surface", tokens)
	form.Layout(LayoutContext{}, Rect{W: 40, H: 6})
	buf := surface.NewCellBuffer(40, 6)
	form.Paint(buf, 0, 0, PaintContext{})
	if got := buf.Get(0, 0).BG; !got.Equal(shell) {
		t.Fatalf("docked form title bg=%v want shell %v", got, shell)
	}
	if got := buf.Get(0, 0).BG; got.Equal(popup) {
		t.Fatal("docked form used popup background")
	}
}

func TestFormCommandIsAButtonNotNavigation(t *testing.T) {
	for _, width := range []int{32, 90} {
		tokens := NewTokenSet(theme.DefaultDark())
		model := NewFormModel()
		field := ActionFieldState("pair", "Pair a device", "start", "")
		model.AddField(field)
		model.AddField(ReadOnlyFieldState("status", "Status", "Ready", ""))
		form := NewForm("form", model, "", "", tokens)
		form.Layout(LayoutContext{}, Rect{W: width, H: 8})
		buf := surface.NewCellBuffer(width, 8)
		form.Paint(buf, 0, 0, PaintContext{Focused: true})
		line := formRowText(buf, 0)
		x := strings.Index(line, "[ Pair a device ]")
		if x < 0 || strings.Contains(line, "▸") {
			t.Fatalf("command at width %d: %q", width, line)
		}
		for _, point := range []int{x + 2, width - 1} {
			r := form.Handle(EventContext{LocalX: point}, MouseClickEvent(tea.MouseClickMsg{X: point, Button: tea.MouseLeft}))
			if (r.Action != nil && r.Action.ID == "start") != (point == x+2) {
				t.Fatalf("button hit at %d: %+v", point, r.Action)
			}
		}
		for _, key := range []rune{tea.KeyRight, tea.KeyEnter, tea.KeySpace} {
			r := form.Handle(EventContext{}, KeyEvent(tea.KeyPressMsg{Code: key}))
			if (r.Action != nil && r.Action.ID == "start") != (key != tea.KeyRight) {
				t.Fatalf("unexpected command on key %d", key)
			}
		}
		if len(form.Field("status").ControlActions()) != 0 {
			t.Fatal("a text value offered an action")
		}
	}
}

func TestFormNavRowPaintsChevronNotPrompt(t *testing.T) {
	tokens := NewTokenSet(theme.DefaultDark())
	model := NewFormModel()
	model.AddField(&FieldState{
		ID: "default", Label: "Main Agent", Description: "openrouter  ·  gpt-5",
		Type: FieldNav, Inherited: true, InheritedFrom: "workspace",
	})
	form := NewForm("form", model, "", "", tokens)
	form.Layout(LayoutContext{}, Rect{W: 80, H: 4})
	buf := surface.NewCellBuffer(80, 4)
	form.Paint(buf, 0, 0, PaintContext{Focused: true})
	var b strings.Builder
	for y := range 4 {
		for x := range 80 {
			if c := buf.Get(x, y); c.Char != 0 {
				b.WriteRune(c.Char)
			}
		}
		b.WriteByte('\n')
	}
	plain := b.String()
	if strings.Contains(plain, "❯") {
		t.Fatalf("nav row must not use the chat prompt glyph:\n%s", plain)
	}
	if strings.Contains(plain, ") )") || strings.Contains(plain, "(inherited") {
		t.Fatalf("nav row must not wrap inherited text in parentheses:\n%s", plain)
	}
	if !strings.Contains(plain, theme.DefaultGlyphs().TreeCollapsed) {
		t.Fatalf("nav row missing TreeCollapsed chevron:\n%s", plain)
	}
	if !strings.Contains(plain, "inherited from workspace") {
		t.Fatalf("nav row missing inherited detail:\n%s", plain)
	}
}

func TestCompactTableUsesSharedInkAndDynamicGaps(t *testing.T) {
	tokens := NewTokenSet(theme.DefaultDark())
	model := NewFormModel()
	model.AddField(&FieldState{
		ID: "default", Label: "Main Agent", Type: FieldNav,
		Columns:   []string{"deepseek-v4-flash", "deepseek"},
		Inherited: true, InheritedFrom: "workspace",
	})
	model.AddField(&FieldState{
		ID: "crafter", Label: "Crafter", Type: FieldNav,
		Columns:   []string{"glm-5.1-precision", "mistral"},
		Inherited: true, InheritedFrom: "workspace",
	})
	form := NewDockedForm("form", model, "Session Settings", "", tokens)
	form.Layout(LayoutContext{}, Rect{W: 80, H: 6})
	buf := surface.NewCellBuffer(80, 6)
	form.Paint(buf, 0, 0, PaintContext{})

	mainY, craftY := -1, -1
	for y := range 6 {
		row := formRowText(buf, y)
		if strings.Contains(row, "Main Agent") {
			mainY = y
		}
		if strings.Contains(row, "Crafter") {
			craftY = y
		}
	}
	if mainY < 0 || craftY < 0 {
		t.Fatalf("missing table rows:\n%s", formBufferPlain(buf))
	}
	mainModel := formColOf(buf, mainY, "deepseek-v4-flash")
	craftModel := formColOf(buf, craftY, "glm-5.1-precision")
	if mainModel < 0 || mainModel != craftModel {
		t.Fatalf("model columns misaligned: main=%d crafter=%d", mainModel, craftModel)
	}
	labelEnd := formColOf(buf, mainY, "Main Agent") + rendering.VisibleWidth("Main Agent")
	if mainModel-labelEnd < TableMinGap {
		t.Fatalf("label/value gap=%d, want at least %d", mainModel-labelEnd, TableMinGap)
	}
	if got := buf.Get(formColOf(buf, mainY, "Main Agent"), mainY).FG; !got.Equal(tokens.Color(ColorFg)) {
		t.Fatalf("idle label fg=%v, want ColorFg", got)
	}
	if got := buf.Get(mainModel, mainY).FG; !got.Equal(tokens.Color(ColorFg)) {
		t.Fatalf("idle value fg=%v, want ColorFg", got)
	}
	inh := formColOf(buf, mainY, "inherited from workspace")
	if inh < 0 {
		t.Fatal("missing inherited text")
	}
	if got := buf.Get(inh, mainY).FG; !got.Equal(tokens.Color(ColorMuted)) {
		t.Fatalf("inherited fg=%v, want ColorMuted", got)
	}
	// The trailing meta column must leave a gutter before the nav chevron
	// (and the focused row's right edge) instead of painting flush against it.
	chevron := []rune(theme.DefaultGlyphs().TreeCollapsed)[0]
	chevronX := -1
	for x := 0; x < buf.Width(); x++ {
		if buf.Get(x, mainY).Char == chevron {
			chevronX = x
		}
	}
	if chevronX < 0 {
		t.Fatal("nav row missing chevron")
	}
	if gap := chevronX - (inh + rendering.VisibleWidth("inherited from workspace")); gap < 1 {
		t.Fatalf("gap between inherited text and chevron=%d, want at least 1", gap)
	}
}

func TestDockedFormRuleFullBleedSpansParentRow(t *testing.T) {
	tokens := NewTokenSet(theme.DefaultDark())
	model := NewFormModel()
	model.AddField(&FieldState{ID: "name", Label: "Name", Type: FieldText, Value: StringValue("x")})
	form := NewDockedForm("form", model, "Session Settings", "", tokens)
	form.SetRuleBleed(0, 100)
	form.Layout(LayoutContext{}, Rect{W: 40, H: 4})
	buf := surface.NewCellBuffer(100, 4)
	form.Paint(buf, 0, 0, PaintContext{})
	// Compact header: title on row 0, rule on row 1.
	if got := buf.Get(99, 1).Char; got != '─' {
		t.Fatalf("full-bleed header rule stopped before the parent row end: cell=%q", got)
	}

	form.SetRuleFullBleed(false)
	form.Layout(LayoutContext{}, Rect{W: 40, H: 4})
	buf = surface.NewCellBuffer(100, 4)
	form.Paint(buf, 0, 0, PaintContext{})
	if got := buf.Get(41, 1).Char; got == '─' {
		t.Fatal("header rule expanded despite SetRuleFullBleed(false)")
	}
}

func TestFormSeparatorFieldUsesBleedWidth(t *testing.T) {
	tokens := NewTokenSet(theme.DefaultDark())
	model := NewFormModel()
	model.AddField(&FieldState{ID: "sep", Label: "Advanced", Type: FieldSeparator})
	form := NewDockedForm("form", model, "Settings", "", tokens)
	form.SetRuleBleed(4, 100)
	form.Layout(LayoutContext{}, Rect{W: 40, H: 5})
	if b := form.Field("sep").Bounds(); b.W != 100 || b.X != -4 {
		t.Fatalf("separator field bounds=%+v, want X=-4 W=100 (parent row)", b)
	}
	form.SetRuleBleed(0, 0)
	form.Layout(LayoutContext{}, Rect{W: 40, H: 5})
	if b := form.Field("sep").Bounds(); b.W != 40 || b.X != 0 {
		t.Fatalf("cleared bleed must bound the separator to the form, got %+v", b)
	}
}

func TestFormHoverDoesNotMoveFocus(t *testing.T) {
	tokens := NewTokenSet(theme.DefaultDark())
	model := NewFormModel()
	model.AddField(&FieldState{ID: "a", Label: "Alpha", Type: FieldNav, Target: "open.a"})
	model.AddField(&FieldState{ID: "b", Label: "Beta", Type: FieldNav, Target: "open.b"})
	model.AddField(&FieldState{ID: "gap", Label: "", Type: FieldSpacer})
	model.AddField(&FieldState{ID: "c", Label: "Gamma", Type: FieldNav, Target: "open.c"})
	form := NewDockedForm("form", model, "Settings", "", tokens)
	host := NewHost(theme.DefaultDark(), form)
	host.Resize(60, 8)
	host.Layout()
	host.Focus(form.ID())
	paint := func() *surface.CellBuffer {
		buf := surface.NewCellBuffer(60, 8)
		host.Paint(buf)
		return buf
	}
	// Compact form: header rows 0-1, fields at rows 2..4 (spacer included).
	res := host.Handle(tea.MouseMotionMsg{X: 5, Y: 3})
	if !res.Handled || res.Action != nil || form.focused != 0 {
		t.Fatalf("motion over Beta: result=%+v focus=%d, want unchanged focus 0", res, form.focused)
	}
	if res.Invalidate&InvalidatePaint == 0 {
		t.Fatal("hover change must invalidate paint")
	}
	buf := paint()
	if got, want := buf.Get(1, 3).BG, tokens.Color(ColorHover); !got.Equal(want) {
		t.Fatalf("hovered Beta background=%v, want %v", got, want)
	}
	if got, want := buf.Get(0, 3).FG, tokens.Color(ColorFg); !got.Equal(want) {
		t.Fatalf("hovered Beta label=%v, want plain %v (not focus accent)", got, want)
	}
	if got, want := buf.Get(0, 2).FG, tokens.Color(ColorAccent); !got.Equal(want) {
		t.Fatalf("focused Alpha label=%v, want accent %v", got, want)
	}
	res = host.Handle(tea.MouseMotionMsg{X: 5, Y: 4})
	if form.focused != 0 || res.Invalidate&InvalidatePaint == 0 {
		t.Fatalf("decorative spacer should clear hover, not focus: focus=%d result=%+v", form.focused, res)
	}
	if got, want := paint().Get(1, 3).BG, tokens.Color(ColorBg); !got.Equal(want) {
		t.Fatalf("hover persisted on Beta after leaving: background=%v want %v", got, want)
	}
	res = host.Handle(tea.MouseMotionMsg{X: 5, Y: 5})
	if form.focused != 0 || res.Invalidate&InvalidatePaint == 0 {
		t.Fatalf("motion over Gamma: focus=%d result=%+v", form.focused, res)
	}
	if got, want := paint().Get(1, 5).BG, tokens.Color(ColorHover); !got.Equal(want) {
		t.Fatalf("Gamma hover=%v, want %v", got, want)
	}
	// Keyboard activation still targets Alpha, not the last hovered row.
	res = host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	if res.Action == nil || res.Action.ID != "open.a" {
		t.Fatalf("Enter after hover activated %+v, want open.a", res.Action)
	}
	res = host.Handle(tea.MouseClickMsg{X: 5, Y: 3, Button: tea.MouseLeft})
	if form.focused != 1 || res.Action == nil || res.Action.ID != "open.b" {
		t.Fatalf("click Beta: focus=%d action=%+v, want focus 1 / open.b", form.focused, res.Action)
	}
}

func TestCompactTextEditorAlignsWithSharedValueColumn(t *testing.T) {
	tokens := NewTokenSet(theme.DefaultDark())
	model := NewFormModel()
	model.AddField(&FieldState{
		ID: "default", Label: "Main Agent", Type: FieldNav,
		Columns: []string{"glm-5.3-flash", "Ollama Cloud"},
	})
	model.AddField(ThinkingFieldState("thinking", "max", ""))
	model.AddField(TextFieldState("compact-at", "Summarize a chat at", "85", "Percent of this agent's context window."))
	form := NewDockedForm("form", model, "Session Settings · Main Agent", "", tokens)
	form.Layout(LayoutContext{}, Rect{W: 80, H: 8})
	buf := surface.NewCellBuffer(80, 8)
	form.Paint(buf, 0, 0, PaintContext{})

	navY, thinkY, textY := -1, -1, -1
	for y := range 8 {
		row := formRowText(buf, y)
		if strings.Contains(row, "Main Agent") {
			navY = y
		}
		if strings.Contains(row, "Thinking level") {
			thinkY = y
		}
		if strings.Contains(row, "Summarize a chat at") {
			textY = y
		}
	}
	if navY < 0 || thinkY < 0 || textY < 0 {
		t.Fatalf("missing rows:\n%s", formBufferPlain(buf))
	}
	// Every second-column value on the docked form shares one column: the
	// nav row's model, the cycle control, and the text editor's value.
	value := formColOf(buf, navY, "glm-5.3-flash")
	cycle := formColOf(buf, thinkY, "‹ max ›")
	text := formColOf(buf, textY, "85")
	if value < 0 || cycle < 0 || text < 0 {
		t.Fatalf("missing value cells: nav=%d cycle=%d text=%d\n%s", value, cycle, text, formBufferPlain(buf))
	}
	if text != value || cycle != value {
		t.Fatalf("second column misaligned: nav=%d cycle=%d text=%d\n%s", value, cycle, text, formBufferPlain(buf))
	}
	labelEnd := formColOf(buf, textY, "Summarize a chat at") + rendering.VisibleWidth("Summarize a chat at")
	if text-labelEnd < TableMinGap {
		t.Fatalf("label/value gap=%d, want at least %d", text-labelEnd, TableMinGap)
	}
	// The editor control must span from the shared column to the row edge so
	// typing and pointer hits map correctly inside it.
	field := form.Field("compact-at")
	if field.Control() == nil || field.Control().Bounds().X != value {
		bx := -1
		if field.Control() != nil {
			bx = field.Control().Bounds().X
		}
		t.Fatalf("editor control bounds.X=%d, want %d", bx, value)
	}
}

func TestCycleControlAlignsWithSharedValueColumn(t *testing.T) {
	tokens := NewTokenSet(theme.DefaultDark())
	model := NewFormModel()
	model.AddField(&FieldState{
		ID: "default", Label: "Main Agent", Type: FieldNav,
		Columns: []string{"", "openrouter"}, Inherited: true, InheritedFrom: "workspace",
	})
	multi := BoolFieldState("multi", "Multi Agent", true, "")
	multi.Columns = []string{""}
	multi.Inherited = true
	multi.InheritedFrom = "workspace"
	model.AddField(multi)
	form := NewDockedForm("form", model, "Session Settings", "", tokens)
	form.Layout(LayoutContext{}, Rect{W: 80, H: 8})
	buf := surface.NewCellBuffer(80, 8)
	form.Paint(buf, 0, 0, PaintContext{})
	navY, cycleY := -1, -1
	for y := range 8 {
		row := formRowText(buf, y)
		if strings.Contains(row, "Main Agent") {
			navY = y
		}
		if strings.Contains(row, "Multi Agent") {
			cycleY = y
		}
	}
	if navY < 0 || cycleY < 0 {
		t.Fatalf("missing rows:\n%s", formBufferPlain(buf))
	}
	provider := formColOf(buf, navY, "openrouter")
	cycle := formColOf(buf, cycleY, "‹ On ›")
	if provider < 0 || cycle < 0 {
		t.Fatalf("missing value cells: provider=%d cycle=%d\n%s", provider, cycle, formBufferPlain(buf))
	}
	if provider != cycle {
		t.Fatalf("cycle control at col %d, want aligned with · provider at %d\n%s", cycle, provider, formBufferPlain(buf))
	}
}

func formRowText(buf *surface.CellBuffer, y int) string {
	var b strings.Builder
	for x := 0; x < buf.Width(); x++ {
		if c := buf.Get(x, y); c.Char != 0 {
			b.WriteRune(c.Char)
		} else {
			b.WriteByte(' ')
		}
	}
	return b.String()
}

func formColOf(buf *surface.CellBuffer, y int, needle string) int {
	runes := []rune(needle)
	for x := 0; x <= buf.Width()-len(runes); x++ {
		ok := true
		for i, r := range runes {
			if buf.Get(x+i, y).Char != r {
				ok = false
				break
			}
		}
		if ok {
			return x
		}
	}
	return -1
}

func formBufferPlain(buf *surface.CellBuffer) string {
	var b strings.Builder
	for y := 0; y < buf.Height(); y++ {
		b.WriteString(formRowText(buf, y))
		b.WriteByte('\n')
	}
	return b.String()
}

func TestTitleBreadcrumbJoinsHierarchy(t *testing.T) {
	if got := TitleBreadcrumb("Session Settings"); got != "Session Settings" {
		t.Fatalf("root=%q", got)
	}
	if got := TitleBreadcrumb("Session Settings", "Main Agent", "Model"); got != "Session Settings · Main Agent · Model" {
		t.Fatalf("nested=%q", got)
	}
	if got := TitleBreadcrumb("Session Settings", "", "Provider"); got != "Session Settings · Provider" {
		t.Fatalf("empty part=%q", got)
	}
}

func TestBreadcrumbIndexUsesColumnsAndSkipsSeparators(t *testing.T) {
	parts := []string{"Root", "界", "Leaf"}
	separator := TitleBreadcrumbSeparator
	parentX := rendering.VisibleWidth(parts[0] + separator)
	leafX := rendering.VisibleWidth(parts[0] + separator + parts[1] + separator)
	for _, tc := range []struct{ x, width, want int }{
		{0, 40, 0}, {4, 40, -1}, {parentX, 40, 1}, {parentX + 1, 40, 1},
		{leafX, 40, 2}, {leafX, leafX, -1}, {-1, 40, -1}, {39, 40, -1},
	} {
		if got := BreadcrumbIndex(parts, separator, tc.x, tc.width); got != tc.want {
			t.Fatalf("breadcrumb at %d/%d = %d, want %d", tc.x, tc.width, got, tc.want)
		}
	}
}

// A search is a row of what it stands on: a fill of its own would touch the line
// below it.
func TestFilterFieldHasTheFillOfItsSurface(t *testing.T) {
	tokens := NewTokenSet(theme.DefaultDark())
	field := NewFilterField("filter", tokens)
	field.Layout(LayoutContext{}, Rect{W: 20, H: 1})
	buf := surface.NewCellBuffer(20, 1)
	field.Paint(buf, 0, 0, PaintContext{})
	if got := buf.Get(0, 0).BG; !got.Equal(tokens.Color(ColorBg)) {
		t.Fatalf("the search of a panel has fill %v, want %v", got, tokens.Color(ColorBg))
	}
	field.SetFlat()
	field.Paint(buf, 0, 0, PaintContext{})
	if got := buf.Get(0, 0).BG; !got.Equal(tokens.Color(ColorPopupBg)) {
		t.Fatalf("the search of a window has fill %v, want %v", got, tokens.Color(ColorPopupBg))
	}
}

// A read-only field with a measurement paints the shared ProgressBar at the
// start of its value box, and its text follows the bar; a changed
// measurement repaints the bar on the retained field.
func TestReadOnlyFieldPaintsSharedProgressBar(t *testing.T) {
	tokens := NewTokenSet(theme.DefaultDark())
	model := NewFormModel()
	usage := TextFieldState("usage", "5-hour limit", "50% used", "")
	usage.ReadOnly = true
	usage.Progress = &FieldProgress{Done: 50, Total: 100}
	model.AddField(usage)
	form := NewForm("form", model, "", "", tokens)
	form.Layout(LayoutContext{}, Rect{W: 80, H: 4})
	paint := func() (string, int, int) {
		buf := surface.NewCellBuffer(80, 4)
		form.Paint(buf, 0, 0, PaintContext{})
		bar := FirstRune(tokens.Glyphs().ProgressBar, '━')
		for y := range 4 {
			row := []rune{}
			filled, track := 0, 0
			for x := range 80 {
				c := buf.Get(x, y)
				row = append(row, c.Char)
				if c.Char == bar {
					if c.FG == tokens.Color(ColorAccent) {
						filled++
					} else {
						track++
					}
				}
			}
			if text := string(row); strings.Contains(text, "50% used") || strings.Contains(text, "90% used") {
				return text, filled, track
			}
		}
		return "", 0, 0
	}
	text, filled, track := paint()
	if filled != fieldMeterW/2 || track != fieldMeterW/2 {
		t.Fatalf("bar cells = %d filled, %d track; want %d each: %q", filled, track, fieldMeterW/2, text)
	}
	if strings.Index(text, "━") > strings.Index(text, "50% used") {
		t.Fatalf("value text is not after the bar: %q", text)
	}
	usage.Value, usage.Progress = StringValue("90% used"), &FieldProgress{Done: 90, Total: 100}
	form.SetForm(model, "", "")
	if _, filled, _ := paint(); filled <= fieldMeterW/2 {
		t.Fatalf("the bar did not follow the new measurement: %d filled", filled)
	}
}

func TestDisclosureClickDoesNotLeaveKeyboardInk(t *testing.T) {
	th := theme.DefaultDark()
	tokens := NewTokenSet(th)
	model := NewFormModel()
	model.AddField(&FieldState{ID: "a", Type: FieldNav, Target: ActionToggleSection, Label: "Advanced", Expanded: true})
	model.AddField(BoolFieldState("b", "Feature", false, ""))
	form := NewForm("form", model, "", "", tokens)
	host := NewHost(th, form)
	host.Resize(40, 8)
	host.Layout()
	host.Focus(form.ID())
	res := host.Handle(tea.MouseClickMsg{X: 4, Y: 0, Button: tea.MouseLeft})
	if res.Action == nil || res.Action.ID != ActionToggleSection {
		t.Fatal("missed disclosure")
	}
	form.ToggleSection("a")
	host.MarkLayout()
	host.Handle(tea.MouseMotionMsg{X: 4, Y: 6})
	buf := surface.NewCellBuffer(40, 8)
	host.Paint(buf)
	if c := buf.Get(0, 0); c.Char != 'A' || c.FG != tokens.Color(ColorFg) {
		t.Fatalf("sticky disclosure accent: %v", c)
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	host.Paint(buf)
	if buf.Get(0, 0).FG != tokens.Color(ColorAccent) {
		t.Fatal("no keyboard cue")
	}
}

func TestQRUsesDarkMarksAndLightQuietZone(t *testing.T) {
	code, err := qrcode.EncodeCompact("https://studio.example/#pair=abcdefghijklmnopqrstuvwxyz234567")
	if err != nil {
		t.Fatal(err)
	}
	field := NewFormField("code", QRFieldState("scan", code), nil)
	field.SetSurfaceBackground(ColorBg)
	width := code.Size() + 8
	height := (width + 1) / 2
	for _, th := range theme.AllPresets() {
		tokens := NewTokenSet(th)
		field.SetTokens(tokens)
		field.Layout(LayoutContext{Theme: th}, Rect{W: width, H: height})
		buf := surface.NewCellBuffer(width, height)
		field.Paint(buf, 0, 0, PaintContext{Theme: th})
		for y := range height * 2 {
			for x := range width {
				c := buf.Get(x, y/2)
				got := c.BG
				if c.Char == '█' || c.Char == '▀' && y%2 == 0 || c.Char == '▄' && y%2 == 1 {
					got = c.FG
				}
				paper, ink := tokens.Color(ColorBg), tokens.Color(ColorFg)
				if cell.RelativeLuminance(paper) < cell.RelativeLuminance(ink) {
					paper, ink = ink, paper
				}
				want := paper
				if code.Dark(x-4, y-4) {
					want = ink
				}
				if got != want {
					t.Fatalf("module %d,%d: got %v, want %v", x, y, got, want)
				}
			}
		}
	}
}
