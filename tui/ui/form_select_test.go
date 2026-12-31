package ui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/theme"
	"crude/types/setting"
)

// newSelectForm builds a form with one FieldSelect over the supplied options
// and returns the form and the bound field. Used by the dropdown filter /
// hover-preview / commit tests so each starts from the same shape.
func newSelectForm(t *testing.T, options []FormOption) (*Form, *FormField) {
	t.Helper()
	tokens := NewTokenSet(theme.DefaultDark())
	model := NewFormModel()
	value := StringValue(options[0].ID)
	model.AddField(&FieldState{
		ID: "model", Label: "Model", Type: FieldSelect,
		Value: value, Initial: value, Options: options,
	})
	form := NewForm("form", model, "Form", "Pick a model", tokens)
	form.Layout(LayoutContext{}, Rect{W: 60, H: 12})
	return form, form.Field("model")
}

func TestSelectFilterNarrowsByIDLabelDetail(t *testing.T) {
	options := []FormOption{
		{ID: "anthropic/claude-opus-4-7", Label: "Claude Opus 4.7", Detail: "200K"},
		{ID: "openai/gpt-5", Label: "GPT-5", Detail: "128K"},
		{ID: "google/gemini-2.5-pro", Label: "Gemini 2.5 Pro", Detail: "1M"},
	}
	_, field := newSelectForm(t, options)

	field.selectOpen = true
	field.selectQuery = "claude"
	field.syncSelectItems(false)

	if items := field.selectList.Items(); len(items) != 1 || items[0].ID != "anthropic/claude-opus-4-7" {
		t.Fatalf("filter by ID substring: items=%#v", field.selectList.Items())
	}

	field.selectQuery = "1m"
	field.syncSelectItems(false)
	if items := field.selectList.Items(); len(items) != 1 || items[0].ID != "google/gemini-2.5-pro" {
		t.Fatalf("filter by Detail substring: items=%#v", field.selectList.Items())
	}

	field.selectQuery = "gemini"
	field.syncSelectItems(false)
	if items := field.selectList.Items(); len(items) != 1 || items[0].ID != "google/gemini-2.5-pro" {
		t.Fatalf("filter by Label substring: items=%#v", field.selectList.Items())
	}
}

func TestSelectOpenAndFilterKeepCommittedValue(t *testing.T) {
	options := []FormOption{
		{ID: "a", Label: "Alpha"},
		{ID: "b", Label: "Beta"},
		{ID: "c", Label: "Gamma"},
	}
	form, field := newSelectForm(t, options)
	model := form.model

	field.selectOpen = true
	field.syncSelectItems(false)
	field.applySelectFilter("ga")
	field.selectList.SelectIndex(0)

	if got := model.Field("model").Value.String(); got != "a" {
		t.Fatalf("opening or filtering changed value=%q want a", got)
	}
}

func TestSelectKeyboardArrowThenEnterCommits(t *testing.T) {
	options := []FormOption{
		{ID: "a", Label: "Alpha"},
		{ID: "b", Label: "Beta"},
		{ID: "c", Label: "Gamma"},
	}
	form, field := newSelectForm(t, options)
	model := form.model

	// Open the dropdown.
	field.Handle(EventContext{}, KeyEvent(tea.KeyPressMsg{Code: tea.KeyEnter}))

	// Arrow down once moves the list cursor; Enter commits Beta.
	field.Handle(EventContext{}, KeyEvent(tea.KeyPressMsg{Code: tea.KeyDown}))
	if got := model.Field("model").Value.String(); got != "a" {
		t.Fatalf("arrow navigation changed value=%q want a before commit", got)
	}
	field.Handle(EventContext{}, KeyEvent(tea.KeyPressMsg{Code: tea.KeyEnter}))

	if got := model.Field("model").Value.String(); got != "b" {
		t.Fatalf("committed value=%q want b", got)
	}
	if field.selectOpen {
		t.Fatal("dropdown should close on commit")
	}
	if field.selectQuery != "" {
		t.Fatalf("query should clear on commit: query=%q", field.selectQuery)
	}
}

func TestSelectFilterThenEnterCommitsFilteredSelection(t *testing.T) {
	options := []FormOption{
		{ID: "a", Label: "Alpha"},
		{ID: "b", Label: "Beta"},
		{ID: "c", Label: "Gamma"},
	}
	form, field := newSelectForm(t, options)
	model := form.model

	// Open, then type a query that narrows to one row, then commit it.
	field.Handle(EventContext{}, KeyEvent(tea.KeyPressMsg{Code: tea.KeyEnter}))
	field.Handle(EventContext{}, KeyEvent(tea.KeyPressMsg{Code: 'g', Text: "g"}))
	field.Handle(EventContext{}, KeyEvent(tea.KeyPressMsg{Code: 'a', Text: "a"}))

	if field.selectQuery != "ga" {
		t.Fatalf("selectQuery=%q want ga", field.selectQuery)
	}
	if items := field.selectList.Items(); len(items) != 1 || items[0].ID != "c" {
		t.Fatalf("filtered items=%#v", field.selectList.Items())
	}

	// Enter in the filter emits form.select.commit; commit applies the
	// (only visible) selection.
	field.Handle(EventContext{}, KeyEvent(tea.KeyPressMsg{Code: tea.KeyEnter}))

	if got := model.Field("model").Value.String(); got != "c" {
		t.Fatalf("committed value=%q want c", got)
	}
	if field.selectOpen || field.selectQuery != "" {
		t.Fatalf("dropdown/filter should reset on commit: open=%v query=%q", field.selectOpen, field.selectQuery)
	}
}

func TestSelectEscClearsFilterThenCloses(t *testing.T) {
	options := []FormOption{
		{ID: "a", Label: "Alpha"},
		{ID: "b", Label: "Beta"},
	}
	_, field := newSelectForm(t, options)

	field.Handle(EventContext{}, KeyEvent(tea.KeyPressMsg{Code: tea.KeyEnter}))
	field.Handle(EventContext{}, KeyEvent(tea.KeyPressMsg{Code: 'a', Text: "a"}))
	if field.selectQuery != "a" {
		t.Fatalf("selectQuery=%q want a", field.selectQuery)
	}

	// First Esc clears the filter (FilterField swallows Esc when non-empty).
	field.Handle(EventContext{}, KeyEvent(tea.KeyPressMsg{Code: tea.KeyEsc}))
	if field.selectQuery != "" {
		t.Fatalf("Esc should clear filter first: query=%q", field.selectQuery)
	}
	if !field.selectOpen {
		t.Fatal("dropdown should still be open after Esc cleared the filter")
	}

	// Second Esc closes the dropdown.
	field.Handle(EventContext{}, KeyEvent(tea.KeyPressMsg{Code: tea.KeyEsc}))
	if field.selectOpen {
		t.Fatal("second Esc should close the dropdown")
	}
}

func TestSelectSelectionPreservedAcrossFilter(t *testing.T) {
	options := []FormOption{
		{ID: "a", Label: "Alpha"},
		{ID: "b", Label: "Beta"},
		{ID: "c", Label: "Gamma"},
	}
	_, field := newSelectForm(t, options)

	field.selectOpen = true
	field.selectList.SelectIndex(2) // Gamma
	field.selectQuery = "a"
	field.syncSelectItems(true)

	// "a" matches both Alpha and Gamma. Gamma is the previously selected
	// row; syncSelectItems must preserve it so the cursor doesn't snap back
	// to the first match every time the user types.
	if selected, ok := field.selectList.Selected(); !ok || selected.ID != "c" {
		t.Fatalf("selection should be preserved across filter: %#v", selected)
	}
}

func TestSelectClickOutsidePanelCancelsWithoutCommit(t *testing.T) {
	options := []FormOption{{ID: "a", Label: "Alpha"}, {ID: "b", Label: "Beta"}, {ID: "c", Label: "Gamma"}}
	form, field := newSelectForm(t, options)
	model := form.model

	field.Handle(EventContext{}, KeyEvent(tea.KeyPressMsg{Code: tea.KeyEnter}))
	if !field.SelectOpen() {
		t.Fatal("dropdown did not open")
	}
	// Field is at Y=3 (form header), control column starts at controlX. A
	// click in the label column on an option row is outside the panel.
	form.Handle(EventContext{}, MouseClickEvent(tea.MouseClickMsg{X: 2, Y: 6, Button: tea.MouseLeft}))
	if field.SelectOpen() {
		t.Fatal("click outside the dropdown panel must cancel the dropdown")
	}
	if got := model.Field("model").Value.String(); got != "a" {
		t.Fatalf("cancel must not commit: value=%q want a", got)
	}
}

func TestSelectClickControlRowTogglesClosed(t *testing.T) {
	options := []FormOption{{ID: "a", Label: "Alpha"}, {ID: "b", Label: "Beta"}}
	form, field := newSelectForm(t, options)

	field.Handle(EventContext{}, KeyEvent(tea.KeyPressMsg{Code: tea.KeyEnter}))
	form.Handle(EventContext{}, MouseClickEvent(tea.MouseClickMsg{X: 24, Y: field.Bounds().Y, Button: tea.MouseLeft}))
	if field.SelectOpen() {
		t.Fatal("clicking the control row of an open dropdown must close it")
	}
}

func TestFormClickOtherFieldCancelsOpenSelect(t *testing.T) {
	model := NewFormModel()
	value := StringValue("a")
	model.AddField(&FieldState{ID: "model", Label: "Model", Type: FieldSelect, Value: value, Initial: value, Options: []FormOption{{ID: "a", Label: "Alpha"}, {ID: "b", Label: "Beta"}}})
	text := StringValue("")
	model.AddField(&FieldState{ID: "note", Label: "Note", Type: FieldText, Value: text, Initial: text})
	form := NewForm("form", model, "Form", "Pick", NewTokenSet(theme.DefaultDark()))
	form.Layout(LayoutContext{}, Rect{W: 60, H: 12})
	field := form.Field("model")

	field.Handle(EventContext{}, KeyEvent(tea.KeyPressMsg{Code: tea.KeyEnter}))
	if !field.SelectOpen() {
		t.Fatal("dropdown did not open")
	}
	// Click the other field's row while the dropdown is open: the dropdown
	// cancels and focus does NOT move (the click is swallowed).
	other := form.Field("note")
	form.Handle(EventContext{}, MouseClickEvent(tea.MouseClickMsg{X: 24, Y: other.Bounds().Y, Button: tea.MouseLeft}))
	if field.SelectOpen() {
		t.Fatal("click outside the open dropdown must cancel it")
	}
	if form.fields[form.focused].FieldState().ID != "model" {
		t.Fatalf("focus moved on cancel click: %q", form.fields[form.focused].FieldState().ID)
	}
}

func TestMultiSelectFilterPreservedAfterToggle(t *testing.T) {
	tokens := NewTokenSet(theme.DefaultDark())
	model := NewFormModel()
	value := StringsValue(nil)
	options := []FormOption{
		{ID: "foo-1", Label: "Foo One"},
		{ID: "foo-2", Label: "Foo Two"},
		{ID: "bar-1", Label: "Bar One"},
	}
	model.AddField(&FieldState{
		ID: "choices", Label: "Choices", Type: FieldMultiSelect,
		Value: value, Initial: value, Options: options,
	})
	form := NewForm("form", model, "Form", "Pick many", tokens)
	form.Layout(LayoutContext{}, Rect{W: 60, H: 12})
	field := form.Field("choices")

	field.selectOpen = true
	field.applySelectFilter("foo")
	if items := field.selectList.Items(); len(items) != 2 {
		t.Fatalf("filter should narrow to two foo items: %#v", items)
	}

	// Toggle the first foo item via the existing commit path.
	field.selectList.SelectIndex(0)
	field.commitSelect()

	if got := model.Field("choices").Value.Strings(); len(got) != 1 || got[0] != "foo-1" {
		t.Fatalf("toggled values=%v want [foo-1]", got)
	}
	if !field.selectOpen {
		t.Fatal("multi-select should stay open after toggle")
	}
	if field.selectQuery != "foo" {
		t.Fatalf("filter should be preserved after multi-select toggle: %q", field.selectQuery)
	}
}

func TestSelectOverlayDoesNotGrowFormHeight(t *testing.T) {
	tokens := NewTokenSet(theme.DefaultDark())
	model := NewFormModel()
	selectValue := StringValue("a")
	nextValue := StringValue("next")
	model.AddField(&FieldState{
		ID: "model", Label: "Model", Type: FieldSelect,
		Value: selectValue, Initial: selectValue,
		Options: []FormOption{{ID: "a", Label: "Alpha"}, {ID: "b", Label: "Beta"}, {ID: "c", Label: "Gamma"}},
	})
	model.AddField(&FieldState{ID: "next", Label: "Next", Type: FieldText, Value: nextValue, Initial: nextValue})
	form := NewForm("form", model, "", "", tokens)
	form.Layout(LayoutContext{}, Rect{W: 40, H: 8})
	closed := form.Scroll().Content()

	field := form.Field("model")
	field.selectOpen = true
	field.syncSelectItems(true)
	form.Layout(LayoutContext{}, Rect{W: 40, H: 8})
	if got := form.Scroll().Content(); got != closed {
		t.Fatalf("opening a select grew form content %d → %d", closed, got)
	}
}

func TestSelectOverlayPaintsOverLaterFields(t *testing.T) {
	tokens := NewTokenSet(theme.DefaultDark())
	model := NewFormModel()
	selectValue := StringValue("a")
	nextValue := StringValue("next")
	model.AddField(&FieldState{
		ID: "model", Label: "Model", Type: FieldSelect,
		Value: selectValue, Initial: selectValue,
		Options: []FormOption{{ID: "a", Label: "Alpha"}, {ID: "b", Label: "Beta"}, {ID: "c", Label: "Gamma"}},
	})
	model.AddField(&FieldState{ID: "next", Label: "Next", Type: FieldText, Value: nextValue, Initial: nextValue})
	form := NewForm("form", model, "", "", tokens)
	form.Layout(LayoutContext{}, Rect{W: 40, H: 8})

	buf := surface.NewCellBuffer(40, 8)
	form.Paint(buf, 0, 0, PaintContext{})
	if !bufferHasRunes(buf, "next") {
		t.Fatal("closed form should show the following field value")
	}

	field := form.Field("model")
	field.selectOpen = true
	field.syncSelectItems(true)
	form.Layout(LayoutContext{}, Rect{W: 40, H: 16})
	buf = surface.NewCellBuffer(40, 16)
	form.Paint(buf, 0, 0, PaintContext{})
	if !bufferHasRunes(buf, "Alpha") {
		t.Fatal("open dropdown should paint its options over later fields")
	}
	if bufferHasRunes(buf, "next") {
		t.Fatal("open dropdown must overlay later fields instead of pushing them down")
	}
	// The list has the edge of a window, and its text starts below the text of
	// its control.
	overlay := field.overlay
	top := field.Bounds().Y + overlay.Y
	if buf.Get(overlay.X, top).Char != edgeLeft || buf.Get(overlay.X+3, top).Char != WindowEdgeTop || buf.Get(overlay.X+3, top+overlay.H-1).Char != edgeBottom {
		t.Fatal("the open list has no edge")
	}
	if at := field.valueX(40) + 1; buf.Get(at, top+1).Char != 'A' {
		t.Fatalf("the choices do not start in column %d:\n%s", at, formBufferPlain(buf))
	}
}

func TestSelectOverlayClickDoesNotActivateCoveredField(t *testing.T) {
	tokens := NewTokenSet(theme.DefaultDark())
	model := NewFormModel()
	selectValue := StringValue("a")
	nextValue := StringValue("keep")
	model.AddField(&FieldState{
		ID: "model", Label: "Model", Type: FieldSelect,
		Value: selectValue, Initial: selectValue,
		Options: []FormOption{{ID: "a", Label: "Alpha"}, {ID: "b", Label: "Beta"}, {ID: "c", Label: "Gamma"}},
	})
	model.AddField(&FieldState{ID: "next", Label: "Next", Type: FieldText, Value: nextValue, Initial: nextValue})
	form := NewForm("form", model, "", "", tokens)
	form.Layout(LayoutContext{}, Rect{W: 40, H: 8})
	field := form.Field("model")
	field.selectOpen = true
	field.syncSelectItems(true)
	form.Layout(LayoutContext{}, Rect{W: 40, H: 8})
	form.focused = 0

	overlay := field.Bounds()
	clickX := overlay.X + field.controlX(overlay.W) + field.controlWidth(overlay.W)/2
	clickY := overlay.Y + 2
	result := form.Handle(EventContext{LocalX: clickX, LocalY: clickY}, MouseClickEvent(tea.MouseClickMsg{X: clickX, Y: clickY, Button: tea.MouseLeft}))
	if !result.Handled {
		t.Fatal("click on overlay should be handled by the open select")
	}
	if form.focused != 0 {
		t.Fatalf("overlay click moved focus to %d", form.focused)
	}
}

func bufferHasRunes(buf *surface.CellBuffer, want string) bool {
	runes := []rune(want)
	for y := 0; y < buf.Height(); y++ {
		for x := 0; x <= buf.Width()-len(runes); x++ {
			matched := true
			for i, r := range runes {
				if buf.Get(x+i, y).Char != r {
					matched = false
					break
				}
			}
			if matched {
				return true
			}
		}
	}
	return false
}

func TestModelDropdownAcceptsUnlistedIDWithoutCatalog(t *testing.T) {
	for _, loading := range []bool{false, true} {
		m := NewFormModel()
		f := ModelFieldState("model", "Model", "saved", nil, "")
		f.Loading = loading
		m.AddField(f)
		form := NewForm("form", m, "", "", NewTokenSet(theme.DefaultDark()))
		form.Layout(LayoutContext{}, Rect{W: 60, H: 12})
		field := form.Field("model")
		enter := KeyEvent(tea.KeyPressMsg{Code: tea.KeyEnter})
		field.Handle(EventContext{}, enter)
		field.Handle(EventContext{}, CustomEvent(tea.PasteMsg{Content: "Vendor/Exact:27b"}))
		if f.Value.String() != "saved" {
			t.Fatal("typing committed before Enter")
		}
		field.Handle(EventContext{}, enter)
		if f.Value.String() != "Vendor/Exact:27b" || field.SelectOpen() {
			t.Fatalf("manual ID not committed; loading=%t got %q", loading, f.Value.String())
		}
	}
}

func TestModelDropdownComparesRatesAndCommitsOnDetailTap(t *testing.T) {
	for _, w := range []int{34, 100} {
		options := ModelOptions([]setting.ModelEntry{
			{ID: "saved", Name: "Unpriced model"},
			{ID: "lab/long-preview", Name: "Long Model Preview for Documents and Video", InputPrice: 1.125e-6, OutputPrice: 20e-6, CacheReadPrice: 0.000125e-6, Modalities: []string{"video"}, SupportsTools: true},
		})
		form, field := newSelectForm(t, options)
		ctx := LayoutContext{Touch: w < 40}
		bounds := Rect{W: w, H: 10}
		form.Layout(ctx, bounds)
		field.field.AllowCustomValue = true
		form.Handle(EventContext{}, KeyEvent(tea.KeyPressMsg{Code: tea.KeyEnter}))
		form.Layout(ctx, bounds)
		buf := surface.NewCellBuffer(w, bounds.H)
		form.Paint(buf, 0, 0, PaintContext{})
		text := formBufferPlain(buf)
		if top := field.Bounds().Y + field.overlay.Y; top < 0 || top+field.overlay.H > bounds.H {
			t.Fatalf("width %d: model picker outside the form:\n%s", w, text)
		}
		for _, want := range []string{"Unpriced model", "Long Model", "lab/long-preview", "In/1M", "Out/1M", "Cache/1M", "$1.125", "$20", "$0.000125", "Vid"} {
			if !strings.Contains(text, want) {
				t.Fatalf("width %d: missing %q in\n%s", w, want, text)
			}
		}
		rows := field.selectList.Bounds()
		if text := tableRowText(buf, field.Bounds().Y+rows.Y, rows.X, rows.W); strings.Contains(text, "$") {
			t.Fatalf("width %d: unknown model claims a price: %q", w, text)
		}
		if got := field.field.Value.String(); got != "saved" {
			t.Fatalf("opening changed the model to %q", got)
		}
		// Capabilities and ID share the model's tap target, not a second choice.
		x := field.Bounds().X + rows.X + 2
		y := field.Bounds().Y + rows.Y + 2*field.selectList.stride() - 1
		form.Handle(EventContext{LocalX: x, LocalY: y}, MouseClickEvent(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft}))
		if got := field.field.Value.String(); got != "lab/long-preview" || field.SelectOpen() {
			t.Fatalf("tap committed %q; dropdown still open: %t", got, field.SelectOpen())
		}
	}
}

func TestEndpointMultiSelectKeepsRegionalSuffixBesideRates(t *testing.T) {
	options := EndpointOptions([]EndpointChoice{
		{ID: "baseten/fp4", Detail: "Includes variants", Input: new(0.077e-6), Output: new(0.385e-6), CacheRead: new(0.077e-6)},
		{ID: "baseten/fp4/us", Detail: "100% uptime (5 min)", Input: new(0.077e-6), Output: new(0.385e-6), CacheRead: new(0.077e-6)},
	})
	for _, w := range []int{44, 94} {
		model := NewFormModel()
		model.AddField(&FieldState{ID: "only", Label: "Allowed providers", Type: FieldMultiSelect, Options: options})
		form := NewForm("form", model, "", "", NewTokenSet(theme.DefaultDark()))
		bounds := Rect{W: w, H: 13}
		ctx := LayoutContext{Touch: true}
		form.Layout(ctx, bounds)
		form.Handle(EventContext{}, KeyEvent(tea.KeyPressMsg{Code: tea.KeyEnter}))
		form.Layout(ctx, bounds)
		buf := surface.NewCellBuffer(w, bounds.H)
		form.Paint(buf, 0, 0, PaintContext{})
		text := formBufferPlain(buf)
		for _, want := range []string{"[ ] baseten/fp4/us", "In/1M", "Cache/1M", "$0.077", "$0.385", "100% uptime"} {
			if !strings.Contains(text, want) {
				t.Fatalf("width %d: missing %q:\n%s", w, want, text)
			}
		}
		field := form.Field("only")
		rows := field.selectList.Bounds()
		x := field.Bounds().X + rows.X + 2
		y := field.Bounds().Y + rows.Y + 2*field.selectList.stride() - 1
		form.Handle(EventContext{LocalX: x, LocalY: y}, MouseClickEvent(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft}))
		if got := field.field.Value.Strings(); len(got) != 1 || got[0] != "baseten/fp4/us" || !field.SelectOpen() {
			t.Fatalf("detail tap selected the wrong variant: %v", got)
		}
	}
}

func TestSelectUsesSpareRoomWithoutMovingOnFilter(t *testing.T) {
	long := strings.Repeat("long-", 13) + "regional"
	options := []FormOption{{ID: "saved", Label: long, Detail: "Only this region"}}
	for i := range 12 {
		options = append(options, FormOption{ID: fmt.Sprint(i), Label: fmt.Sprintf("Option %d", i)})
	}
	form, field := newSelectForm(t, options)
	bounds := Rect{W: 120, H: 28}
	paint := func() string {
		form.Layout(LayoutContext{}, bounds)
		buf := surface.NewCellBuffer(bounds.W, bounds.H)
		form.Paint(buf, 0, 0, PaintContext{})
		return formBufferPlain(buf)
	}
	if text := paint(); !strings.Contains(text, long) {
		t.Fatalf("closed select clipped the saved value:\n%s", text)
	}
	form.Handle(EventContext{}, KeyEvent(tea.KeyPressMsg{Code: tea.KeyEnter}))
	if text := paint(); !strings.Contains(text, long) || !strings.Contains(text, "Only this region") || !strings.Contains(text, "Option 8") {
		t.Fatalf("dropdown did not use the available rows and columns:\n%s", text)
	}
	before := field.selectFilter.Bounds()
	form.Handle(EventContext{}, CustomEvent(tea.PasteMsg{Content: "Option 8"}))
	if text := paint(); !strings.Contains(text, "Option 8") || field.selectFilter.Bounds() != before {
		t.Fatalf("filter moved: %+v -> %+v:\n%s", before, field.selectFilter.Bounds(), text)
	}
	row := field.selectList.Bounds()
	x, y := row.X+row.W-2, field.Bounds().Y+row.Y
	form.Handle(EventContext{LocalX: x, LocalY: y}, MouseClickEvent(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft}))
	if got := field.field.Value.String(); got != "8" {
		t.Fatalf("click near expanded edge committed %q", got)
	}
}

func TestModelVariantSuffixReadableWhenNarrow(t *testing.T) {
	var models []setting.ModelEntry
	for _, suffix := range []string{"batch", "tee"} {
		models = append(models, setting.ModelEntry{ID: "example/long-instruct-flash-1214:" + suffix,
			Name: "Example: Long instruct flash 1214 " + suffix, InputPrice: 1e-6, OutputPrice: 2e-6, CacheReadPrice: .02e-6, SupportsTools: true})
	}
	form, field := newSelectForm(t, ModelOptions(models))
	form.Handle(EventContext{}, KeyEvent(tea.KeyPressMsg{Code: tea.KeyEnter}))
	for _, width := range []int{39, 130, 39} {
		form.Layout(LayoutContext{}, Rect{W: width, H: 14})
		buf := surface.NewCellBuffer(width, 14)
		form.Paint(buf, 0, 0, PaintContext{})
		text := formBufferPlain(buf)
		if !strings.Contains(text, ":batch") || !strings.Contains(text, ":tee") || !strings.Contains(text, "$0.02") ||
			width == 130 && (!strings.Contains(text, models[1].Name) || !strings.Contains(text, models[1].ID)) {
			t.Fatalf("indistinguishable options at %d:\n%s", width, text)
		}
	}
	form.Handle(EventContext{}, KeyEvent(tea.KeyPressMsg{Code: tea.KeyDown}))
	form.Handle(EventContext{}, KeyEvent(tea.KeyPressMsg{Code: tea.KeyEnter}))
	if got := field.field.Value.String(); got != models[1].ID {
		t.Fatalf("committed %q instead of exact ID", got)
	}
}

func BenchmarkModelPickerCursor(b *testing.B) {
	benchmarkPickerCursor(b, 92, "Choice %d")
}

func BenchmarkModelPickerNarrowCursor(b *testing.B) {
	benchmarkPickerCursor(b, 46, "Studio: Long instruct preview with vision and tools 2026-12-%d")
}

func benchmarkPickerCursor(b *testing.B, width int, name string) {
	models := make([]setting.ModelEntry, 500)
	for i := range models {
		models[i] = setting.ModelEntry{ID: fmt.Sprintf("models/choice-%d", i), Name: fmt.Sprintf(name, i), InputPrice: 0.4e-6, OutputPrice: 1.6e-6, CacheReadPrice: 0.1e-6, SupportsTools: true}
	}
	model := NewFormModel()
	model.AddField(ModelFieldState("model", "Model", models[0].ID, ModelOptions(models), ""))
	form := NewForm("form", model, "", "", NewTokenSet(theme.DefaultDark()))
	bounds := Rect{W: width, H: 15}
	buf := surface.NewCellBuffer(bounds.W, bounds.H)
	form.Layout(LayoutContext{}, bounds)
	form.Handle(EventContext{}, KeyEvent(tea.KeyPressMsg{Code: tea.KeyEnter}))
	form.Layout(LayoutContext{}, bounds)
	if !form.Field("model").SelectOpen() {
		b.Fatal("model picker is closed")
	}
	moves := [2]Event{KeyEvent(tea.KeyPressMsg{Code: tea.KeyDown}), KeyEvent(tea.KeyPressMsg{Code: tea.KeyUp})}
	b.ReportAllocs()
	n := 0
	for b.Loop() {
		form.Handle(EventContext{}, moves[n%2])
		form.Layout(LayoutContext{}, bounds)
		form.Paint(buf, 0, 0, PaintContext{})
		n++
	}
}

func TestSelectPreviewFollowsKeysAndRestoresOnEscape(t *testing.T) {
	form, field := newSelectForm(t, []FormOption{{ID: "dark", Label: "Dark"}, {ID: "light", Label: "Light"}, {ID: "warm", Label: "Warm"}})
	field.FieldState().Preview = true
	for _, step := range []struct {
		key   rune
		value string
		open  bool
	}{
		{tea.KeyRight, "light", false},
		{tea.KeyEnter, "light", true},
		{tea.KeyDown, "warm", true},
		{tea.KeyEsc, "light", false},
		{tea.KeyEnter, "light", true},
		{tea.KeyUp, "dark", true},
		{tea.KeyEnter, "dark", false},
	} {
		form.Handle(EventContext{}, KeyEvent(tea.KeyPressMsg{Code: step.key}))
		form.Layout(LayoutContext{}, Rect{W: 60, H: 20})
		if got := field.FieldState().Value.String(); got != step.value || field.SelectOpen() != step.open {
			t.Fatalf("after %v: value=%s, open=%t; want %s, open=%t", step.key, got, field.SelectOpen(), step.value, step.open)
		}
	}
}

func TestShortSelectShowsSearchOnlyAfterTyping(t *testing.T) {
	form, field := newSelectForm(t, []FormOption{{ID: "small", Label: "Small"}, {ID: "medium", Label: "Medium"}, {ID: "large", Label: "Large"}})
	paint := func() string {
		form.Layout(LayoutContext{}, Rect{W: 64, H: 22})
		buf := surface.NewCellBuffer(64, 22)
		form.Paint(buf, 0, 0, PaintContext{Focused: true})
		return formBufferPlain(buf)
	}
	paint()
	form.Handle(EventContext{}, KeyEvent(tea.KeyPressMsg{Code: tea.KeyEnter}))
	if text := paint(); !strings.Contains(text, "Medium") || !strings.Contains(text, "Large") || strings.Contains(text, "Search") || !field.selectFilter.Bounds().Empty() {
		t.Fatalf("short list should open without search:\n%s", text)
	}
	form.Handle(EventContext{}, KeyEvent(tea.KeyPressMsg{Code: 'l', Text: "lar"}))
	if text := paint(); !strings.Contains(text, "lar") || !strings.Contains(text, "Large") || strings.Contains(text, "Medium") || field.selectFilter.Bounds().Empty() {
		t.Fatalf("typing did not reveal search and narrow choices:\n%s", text)
	}
}
