package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/theme"
)

// keyValuesFormHarness mounts a spacious form whose table sits between two
// text fields, in a Host, so tests drive the same pointer and key path as the
// Settings window: the table is never at the origin of its parent.
type keyValuesFormHarness struct {
	t     *testing.T
	model *FormModel
	form  *Form
	host  *Host
	grid  *KeyValueGrid
}

func newKeyValuesFormHarness(t *testing.T, value string) *keyValuesFormHarness {
	t.Helper()
	tokens := NewTokenSet(theme.DefaultDark())
	model := NewFormModel()
	model.AddField(&FieldState{ID: "before", Label: "Endpoint", Type: FieldText, Value: StringValue("https://example.test"), Initial: StringValue("https://example.test")})
	headers := KeyValuesFieldState("headers", "Extra headers", value, "Sent with every request.")
	headers.Placeholder, headers.Columns = "Add header", []string{"Header", "Value"}
	model.AddField(headers)
	model.AddField(&FieldState{ID: "after", Label: "Protocol", Type: FieldText, Value: StringValue("chat"), Initial: StringValue("chat")})
	form := NewForm("form", model, "Account", "Editing", tokens)
	host := NewHost(theme.DefaultDark(), form)
	host.Resize(100, 20)
	host.Layout()
	host.Focus(form.ID())
	form.FocusField("before")
	h := &keyValuesFormHarness{t: t, model: model, form: form, host: host, grid: form.Field("headers").Grid()}
	h.paint()
	return h
}

func (h *keyValuesFormHarness) paint() string {
	buf := surface.NewCellBuffer(100, 20)
	h.host.MarkLayout()
	h.host.Layout()
	h.host.Paint(buf)
	return plainGrid(buf, 100, 20)
}

func (h *keyValuesFormHarness) paintBuffer() *surface.CellBuffer {
	buf := surface.NewCellBuffer(100, 20)
	h.host.MarkLayout()
	h.host.Layout()
	h.host.Paint(buf)
	return buf
}

// at finds painted text and returns its first cell.
func (h *keyValuesFormHarness) at(text string) (int, int) {
	h.t.Helper()
	for y, line := range strings.Split(h.paint(), "\n") {
		if before, _, ok := strings.Cut(line, text); ok {
			return len([]rune(before)), y
		}
	}
	h.t.Fatalf("%q is not painted:\n%s", text, h.paint())
	return 0, 0
}

func (h *keyValuesFormHarness) click(x, y int) EventResult {
	res := h.host.Handle(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	h.host.Handle(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
	h.paint()
	return res
}

func (h *keyValuesFormHarness) key(code rune, mod tea.KeyMod) EventResult {
	res := h.host.Handle(tea.KeyPressMsg{Code: code, Mod: mod})
	h.paint()
	return res
}

func (h *keyValuesFormHarness) typeText(text string) {
	for _, r := range text {
		h.host.Handle(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	h.paint()
}

func (h *keyValuesFormHarness) value() string { return h.model.Field("headers").Value.String() }

func (h *keyValuesFormHarness) focusedField() string {
	if h.form.focused < 0 {
		return ""
	}
	return h.form.fields[h.form.focused].FieldState().ID
}

// A click on a painted cell opens that cell with the caret under the
// pointer; a click on the add row starts a new pair. The table lives in the
// form's value column, so this guards against testing it only at the origin.
func TestKeyValuesTableClicksOpenTheCellUnderThePointer(t *testing.T) {
	h := newKeyValuesFormHarness(t, "X-Tenant: acme\nX-Trace: enabled")
	x, y := h.at("acme")
	if res := h.click(x+len("acme"), y); !res.Handled {
		t.Fatal("a click on a value cell was not handled")
	}
	if h.focusedField() != "headers" || !h.grid.Editing() || h.grid.FocusedRow() != 0 || h.grid.FocusedColumn() != 1 {
		t.Fatalf("click opened field=%q editing=%v row=%d col=%d", h.focusedField(), h.grid.Editing(), h.grid.FocusedRow(), h.grid.FocusedColumn())
	}
	h.typeText("-eu")
	if got := h.value(); got != "X-Tenant: acme-eu\nX-Trace: enabled" {
		t.Fatalf("typing after the click = %q", got)
	}
	// The open editor paints in the clicked cell, not at an old position.
	if _, cy := h.at("acme-eu"); cy != y {
		t.Fatalf("edited text painted on row %d, want %d", cy, y)
	}

	ax, ay := h.at("Add header")
	h.click(ax, ay)
	if h.grid.Count() != 3 || !h.grid.Editing() || h.grid.FocusedColumn() != 0 {
		t.Fatalf("Add header click: rows=%d editing=%v col=%d", h.grid.Count(), h.grid.Editing(), h.grid.FocusedColumn())
	}
	h.typeText("X-Region")
	if got := h.value(); !strings.HasSuffix(got, "\nX-Region") {
		t.Fatalf("new row name = %q", got)
	}

	// The remove glyph removes its own row.
	_, ry := h.at("X-Trace")
	h.click(h.grid.Bounds().X+h.grid.Bounds().W-2+h.form.Field("headers").Bounds().X, ry)
	if strings.Contains(h.value(), "X-Trace") {
		t.Fatalf("remove click kept the row: %q", h.value())
	}
}

// Tab and Shift+Tab move through the cells in reading order like text
// inputs, select the cell's text, and leave the table after its last stop.
func TestKeyValuesTableTabMovesThroughCells(t *testing.T) {
	h := newKeyValuesFormHarness(t, "X-Tenant: acme")
	h.key(tea.KeyTab, 0)
	if h.focusedField() != "headers" || !h.grid.Editing() || h.grid.FocusedRow() != 0 || h.grid.FocusedColumn() != 0 {
		t.Fatalf("Tab into the table: field=%q editing=%v row=%d col=%d", h.focusedField(), h.grid.Editing(), h.grid.FocusedRow(), h.grid.FocusedColumn())
	}
	// The cell's text is selected, so typing replaces it.
	h.typeText("X-Org")
	if got := h.value(); got != "X-Org: acme" {
		t.Fatalf("typing after Tab = %q", got)
	}
	h.key(tea.KeyTab, 0)
	if !h.grid.Editing() || h.grid.FocusedColumn() != 1 {
		t.Fatalf("Tab from the name did not open the value: editing=%v col=%d", h.grid.Editing(), h.grid.FocusedColumn())
	}
	h.typeText("beta")
	if got := h.value(); got != "X-Org: beta" {
		t.Fatalf("typing in the value = %q", got)
	}
	h.key(tea.KeyTab, 0)
	if h.grid.Editing() || h.grid.FocusedRow() != 1 || h.focusedField() != "headers" {
		t.Fatalf("Tab from the last value must stop on Add header: editing=%v row=%d field=%q", h.grid.Editing(), h.grid.FocusedRow(), h.focusedField())
	}
	h.key(tea.KeyTab, 0)
	if h.focusedField() != "after" {
		t.Fatalf("Tab from Add header must leave the table, focus=%q", h.focusedField())
	}
	h.key(tea.KeyTab, tea.ModShift)
	if h.focusedField() != "headers" || h.grid.FocusedRow() != 1 || h.grid.Editing() {
		t.Fatalf("Shift+Tab must enter at Add header: field=%q row=%d", h.focusedField(), h.grid.FocusedRow())
	}
	h.key(tea.KeyTab, tea.ModShift)
	if !h.grid.Editing() || h.grid.FocusedRow() != 0 || h.grid.FocusedColumn() != 1 {
		t.Fatalf("Shift+Tab must reach the last value: row=%d col=%d", h.grid.FocusedRow(), h.grid.FocusedColumn())
	}
	h.key(tea.KeyTab, tea.ModShift)
	h.key(tea.KeyTab, tea.ModShift)
	if h.focusedField() != "before" || h.grid.Editing() {
		t.Fatalf("Shift+Tab from the first cell must leave the table: field=%q editing=%v", h.focusedField(), h.grid.Editing())
	}
}

// Esc first cancels the open cell edit and only then goes back; arrows move
// between rows and leave the table at its ends; a row left empty is removed.
func TestKeyValuesTableEscapeArrowsAndEmptyRows(t *testing.T) {
	h := newKeyValuesFormHarness(t, "X-Tenant: acme")
	x, y := h.at("acme")
	h.click(x+len("acme"), y)
	h.typeText("-typo")
	res := h.key(tea.KeyEsc, 0)
	if res.Action != nil && res.Action.ID == "form.cancel" {
		t.Fatal("Esc in an open cell left the page")
	}
	if h.grid.Editing() || h.value() != "X-Tenant: acme" {
		t.Fatalf("Esc must cancel the cell edit: editing=%v value=%q", h.grid.Editing(), h.value())
	}
	if res := h.key(tea.KeyEsc, 0); res.Action == nil || res.Action.ID != "form.cancel" {
		t.Fatalf("Esc without an open cell must go back, got %+v", res.Action)
	}

	h.key(tea.KeyUp, 0)
	if h.focusedField() != "before" {
		t.Fatalf("Up on the first row must leave the table, focus=%q", h.focusedField())
	}
	h.key(tea.KeyDown, 0)
	if h.focusedField() != "headers" || h.grid.FocusedRow() != 0 || h.grid.Editing() {
		t.Fatalf("Down must enter the table on its first row: field=%q row=%d", h.focusedField(), h.grid.FocusedRow())
	}
	h.key(tea.KeyDown, 0)
	h.key(tea.KeyDown, 0)
	if h.focusedField() != "after" {
		t.Fatalf("Down on Add header must leave the table, focus=%q", h.focusedField())
	}

	ax, ay := h.at("Add header")
	h.click(ax, ay)
	if h.grid.Count() != 2 {
		t.Fatalf("Add header did not add a row: %d", h.grid.Count())
	}
	px, py := h.at("chat")
	h.click(px, py)
	if h.grid.Count() != 1 || h.value() != "X-Tenant: acme" || h.model.Field("headers").Dirty {
		t.Fatalf("an abandoned empty row must disappear: rows=%d value=%q", h.grid.Count(), h.value())
	}
}

// The table lights like every other control box, marks the focused cell with
// the form's accent edge, and turns the remove glyph red under the pointer.
func TestKeyValuesTableStyleFollowsTheFormBox(t *testing.T) {
	h := newKeyValuesFormHarness(t, "X-Tenant: acme\nX-Trace: enabled")
	tokens := NewTokenSet(theme.DefaultDark())
	bx, by := h.at("Header")
	if got := h.paintBuffer().Get(bx, by).BG; got != tokens.Color(ColorPopupSubtleBg) {
		t.Fatalf("idle table box=%v want %v", got, tokens.Color(ColorPopupSubtleBg))
	}
	// Hovering the table lights its box and the hovered row's remove glyph.
	_, ty := h.at("X-Trace")
	right := h.form.Field("headers").Bounds().X + h.grid.Bounds().X + h.grid.Bounds().W - 2
	h.host.Handle(tea.MouseMotionMsg{X: right, Y: ty})
	buf := h.paintBuffer()
	if got := buf.Get(bx, by).BG; got != tokens.Color(ColorHover) {
		t.Fatalf("hovered table box=%v want %v", got, tokens.Color(ColorHover))
	}
	if got := buf.Get(right, ty).FG; got != tokens.Color(ColorError) {
		t.Fatalf("hovered remove glyph=%v want %v", got, tokens.Color(ColorError))
	}
	x, y := h.at("acme")
	h.click(x, y)
	buf = h.paintBuffer()
	if got := buf.Get(x, y).BG; got != tokens.Color(ColorSelection) {
		t.Fatalf("focused row fill=%v want the selection fill", got)
	}
	if edge := buf.Get(x-1, y); edge.FG != tokens.Color(ColorAccent) || string(edge.Char) != DefaultGlyphsFromTokens(tokens).FocusEdge {
		t.Fatalf("focused cell has no accent edge: %q %v", string(edge.Char), edge.FG)
	}
}

// Pasting header lines adds one row per line; a single "Name: value" line
// fills an empty row; other text goes into the focused cell.
func TestKeyValuesTablePastesHeaderLines(t *testing.T) {
	h := newKeyValuesFormHarness(t, "")
	ax, ay := h.at("Add header")
	h.click(ax, ay)
	h.form.Handle(EventContext{Focused: true}, CustomEvent(tea.PasteMsg{Content: "X-One: 1\r\nX-Two: 2\n"}))
	if got := h.value(); got != "X-One: 1\nX-Two: 2" {
		t.Fatalf("pasted lines = %q", got)
	}
	ax, ay = h.at("Add header")
	h.click(ax, ay)
	h.form.Handle(EventContext{Focused: true}, CustomEvent(tea.PasteMsg{Content: "X-Three: 3"}))
	if got := h.value(); got != "X-One: 1\nX-Two: 2\nX-Three: 3" {
		t.Fatalf("pasted pair = %q", got)
	}
}

// A stored value is masked, an empty edit keeps it, a new value replaces it,
// and renaming its row asks for the value again.
func TestKeyValuesTableStoredValues(t *testing.T) {
	const stored = "\u2063stored\u2063"
	g := NewKeyValueGrid("grid", NewTokenSet(theme.DefaultDark()))
	g.SetStoredValue(stored)
	g.SetValue("X-Key: " + stored)
	g.Layout(LayoutContext{}, Rect{W: 50, H: 4})
	buf := surface.NewCellBuffer(50, 4)
	g.Paint(buf, 0, 0, PaintContext{Theme: theme.DefaultDark()})
	if out := gridText(buf); strings.Contains(out, "stored") || !strings.Contains(out, keyValueStoredMask) {
		t.Fatalf("stored value is not masked:\n%s", out)
	}
	gridPress(g, tea.KeyRight, "")
	gridPress(g, tea.KeyEnter, "")
	if ed := g.ActiveEditor(); ed == nil || ed.Value() != "" {
		t.Fatal("a stored value must open empty")
	}
	gridPress(g, tea.KeyEnter, "")
	if got := g.Rows()[0].Value; got != stored {
		t.Fatalf("an empty edit must keep the stored value, got %q", got)
	}
	gridPress(g, tea.KeyUp, "")
	g.Enter(true, false)
	gridPress(g, tea.KeyRight, "")
	gridPress(g, tea.KeyEnter, "")
	for _, r := range "new" {
		gridPress(g, r, string(r))
	}
	gridPress(g, tea.KeyEsc, "")
	if got := g.Rows()[0].Value; got != stored {
		t.Fatalf("Esc must restore the stored value, got %q", got)
	}
	gridPress(g, tea.KeyLeft, "")
	gridPress(g, tea.KeyEnter, "")
	gridPress(g, 'X', "X")
	gridPress(g, tea.KeyEnter, "")
	if got := g.Rows()[0]; got.Value != "" || got.Key != "X-KeyX" {
		t.Fatalf("renaming a stored row must ask for its value again: %+v", got)
	}
}
