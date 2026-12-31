package ui

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
)

// FormField renders and edits one FieldState. Its value is committed through
// FormModel so dirty state, validation, and screen-level change handling share
// one source of truth.
type FormField struct {
	Base
	model   *FormModel
	field   *FieldState
	section []*FieldState
	tokens  *TokenSet
	control *TextField
	area    *TextArea
	grid    *KeyValueGrid
	labelW  int

	selectOpen      bool
	selectList      *List
	selectFilter    *FilterField
	selectQuery     string
	overlay         Rect
	selectBefore    string // the value when the list opened
	overlayTight    bool   // layoutOverlay left out the space around the choices
	optionWidth     int
	optionProfile   uint64
	surfaceRole     SemanticColor
	surfaceSet      bool
	darkQR          bool
	compact         bool
	hideDescription bool
	hideModified    bool
	fillWidth       bool
	colWidths       []int
	fitReader       bool
	stacked         bool
	// phone lays the field out as a native settings row (form_phone.go).
	// phoneRoom is the rows the form has for a card of choices; typing is a
	// finger in the card's search bar.
	phone     bool
	phoneRoom int
	typing    bool
	// meter paints FieldState.Progress before a read-only value.
	meter *ProgressBar
}

// Spacious control geometry. Every control is a box that starts on the form's
// value column; text inside a box starts one cell in. Inputs, dropdowns,
// steppers, drill-ins, tables and text areas start at one reading measure.
// Grow data that would otherwise be clipped, not switches or short inputs.
const (
	wideControlW  = 60
	shortControlW = 12
	leastListW    = 18
	// fieldMeterW is the width of a read-only field's progress bar; the
	// value text follows it after one blank cell.
	fieldMeterW = 12
)

// An open list of choices is a small menu: a blank row, the search, a line, the
// choices and a blank row. Its text stands below the text of its control.
const (
	choiceHead = 3 // the blank row, the search and the line
	choiceFoot = 1
)

func NewFormField(id ComponentID, f *FieldState, tokens *TokenSet) *FormField {
	return NewBoundFormField(id, nil, f, tokens)
}

// NewBoundFormField binds a control to the supplied form model.
func NewBoundFormField(id ComponentID, model *FormModel, f *FieldState, tokens *TokenSet) *FormField {
	ff := &FormField{Base: NewBase(id), model: model, field: f, tokens: tokens}
	// Read-only hex colour reflections paint as swatches, not a text editor.
	if (f.Type == FieldText || f.Type == FieldPassword) && (!f.ReadOnly || !isHexColor(f.Value.String())) {
		ff.control = NewTextField(NewID(id, "input"), tokens)
		ff.control.SetValue(f.Value.String())
		ff.control.SetPlaceholder(f.Placeholder)
		ff.control.SetPassword(f.Type == FieldPassword)
		ff.control.SetReadOnly(f.ReadOnly)
		ff.control.SetDisabled(f.Disabled)
		submitAction := f.SubmitAction
		if submitAction == "" {
			submitAction = "form.next"
		}
		ff.control.SetSubmitAction(submitAction)
	}
	if f.ReadOnly && f.Progress != nil && (ff.control != nil || f.FitValue) {
		ff.meter = NewProgressBar(NewID(id, "meter"), tokens)
		ff.meter.SetMeasurement(f.Progress.Done, f.Progress.Total)
	}
	if f.Type == FieldTextArea {
		ff.area = NewTextArea(NewID(id, "input"), tokens, true)
		ff.area.SetValue(f.Value.String())
		ff.area.SetPlaceholder(f.Placeholder)
		ff.area.SetReadOnly(f.ReadOnly)
		if f.ReadOnly {
			ff.area.SetCursorFlat(0)
		}
	}
	if f.Type == FieldKeyValues {
		ff.grid = NewKeyValueGrid(NewID(id, "grid"), tokens)
		ff.grid.SetTitle(f.Label, f.Description)
		ff.grid.SetStoredValue(f.StoredValue)
		ff.grid.SetValue(f.Value.String())
		ff.grid.SetReadOnly(f.ReadOnly || f.Disabled)
		// A key/value field's placeholder names its append row.
		ff.grid.SetAddLabel(f.Placeholder)
		// Two Columns name the table's columns.
		if len(f.Columns) == 2 {
			ff.grid.SetCaptions(f.Columns[0], f.Columns[1])
		}
	}
	if f.Type == FieldSelect || f.Type == FieldMultiSelect {
		ff.newChoices()
	}
	return ff
}

// newChoices builds the list of choices and its filter.
func (ff *FormField) newChoices() {
	ff.selectList = NewList(NewID(ff.ID(), "options"), ff.tokens)
	ff.selectList.SetActivateAction("form.select.commit")
	ff.selectList.SetActivateOnClick(true)
	ff.selectList.SetDetailColumn(true)
	ff.selectList.leads = true // the search above it has the keys
	ff.selectList.SetDefaultRowBackground(ColorPopupBg)
	ff.selectFilter = NewFilterField(NewID(ff.ID(), "filter"), ff.tokens)
	ff.selectFilter.SetPrompt(SearchGlyphEnd(ff.tokens))
	ff.selectFilter.SetPromptPlacement(PromptEnd)
	ff.selectFilter.SetSubmitAction("form.select.commit")
	ff.selectFilter.OnChanged(func(q string) { ff.applySelectFilter(q) })
	ff.syncSelectItems(false)
}

func (ff *FormField) SetSurfaceBackground(role SemanticColor) {
	ff.surfaceRole = role
	ff.surfaceSet = true
}

func (ff *FormField) SetCompact(v bool) { ff.compact = v }

func (ff *FormField) SetHideDescription(v bool) { ff.hideDescription = v }

func (ff *FormField) SetFillWidth(v bool) { ff.fillWidth = v }

func (ff *FormField) SetColumnWidths(w []int) { ff.colWidths = w }

func (ff *FormField) surfaceBg() cell.Color {
	if ff.tokens == nil {
		return cell.NoColor
	}
	if ff.surfaceSet {
		return ff.tokens.Color(ff.surfaceRole)
	}
	return ff.tokens.Color(ColorPopupBg)
}

func (ff *FormField) SetTokens(ts *TokenSet) {
	ff.tokens = ts
	if ff.control != nil {
		ff.control.SetTokens(ts)
	}
	if ff.area != nil {
		ff.area.SetTokens(ts)
	}
	if ff.grid != nil {
		ff.grid.SetTokens(ts)
	}
	if ff.meter != nil {
		ff.meter.SetTokens(ts)
	}
	if ff.selectList != nil {
		ff.selectList.SetTokens(ts)
	}
	if ff.selectFilter != nil {
		ff.selectFilter.SetTokens(ts)
	}
}

func (ff *FormField) FieldState() *FieldState { return ff.field }
func (ff *FormField) SetLabelWidth(w int)     { ff.labelW = w }
func (ff *FormField) SelectOpen() bool        { return ff.selectOpen }

// Control returns the retained text control for text/password fields, or nil.
func (ff *FormField) Control() *TextField {
	if ff.control == nil {
		return nil
	}
	return ff.control
}

// Area returns the retained multi-line editor for FieldTextArea fields, or nil.
func (ff *FormField) Area() *TextArea { return ff.area }

// hasTextSelection reports whether the field's text control has selected text.
func (ff *FormField) hasTextSelection() bool {
	if ff.area != nil {
		return ff.area.HasActiveSelection()
	}
	return ff.control != nil && ff.control.HasSelection()
}

// Grid returns the retained key/value table for FieldKeyValues fields, or nil.
func (ff *FormField) Grid() *KeyValueGrid { return ff.grid }

// TextEditor returns the editor this field owns so context menus can copy or
// cut the field's text (TextEditorProvider). Nil for non-text fields.
func (ff *FormField) TextEditor() TextClipboardTarget {
	if ff.grid != nil {
		// A nil *TextField in the interface is not nil: callers ask it.
		if editor := ff.grid.ActiveEditor(); editor != nil {
			return editor
		}
		return nil
	}
	if ff.area != nil {
		return ff.area
	}
	if ff.control != nil {
		return ff.control
	}
	return nil
}

// MultiLine reports whether the field owns a multi-row editor, so form-level
// Up/Down focus movement must reach the caret inside it first.
func (ff *FormField) MultiLine() bool {
	if ff.field == nil {
		return false
	}
	return ff.field.Type == FieldTextArea && !ff.field.FitValue || ff.field.Type == FieldKeyValues
}

// areaRows returns the visible editor rows for the multi-line field.
func (ff *FormField) areaRows() int {
	if ff.field.Rows > 0 {
		return ff.field.Rows
	}
	return 4
}

// Sync reflects programmatic FormModel changes without replacing the retained
// editor or losing its selection/cursor when the value is unchanged.
func (ff *FormField) Sync() {
	if ff.control != nil && ff.control.Value() != ff.field.Value.String() {
		ff.control.SetValue(ff.field.Value.String())
	}
	if ff.control != nil {
		ff.control.SetPlaceholder(ff.field.Placeholder)
		ff.control.SetReadOnly(ff.field.ReadOnly)
		ff.control.SetDisabled(ff.field.Disabled)
	}
	if ff.meter != nil && ff.field.Progress != nil {
		ff.meter.SetMeasurement(ff.field.Progress.Done, ff.field.Progress.Total)
	}
	if ff.area != nil && ff.area.Value() != ff.field.Value.String() {
		ff.area.SetValue(ff.field.Value.String())
		if ff.field.ReadOnly {
			ff.area.SetCursorFlat(0)
		}
	}
	if ff.area != nil {
		ff.area.SetPlaceholder(ff.field.Placeholder)
		ff.area.SetReadOnly(ff.field.ReadOnly)
	}
	if ff.grid != nil {
		if ff.grid.Value() != ff.field.Value.String() {
			ff.grid.SetValue(ff.field.Value.String())
		}
		ff.grid.SetTitle(ff.field.Label, ff.field.Description)
		ff.grid.SetStoredValue(ff.field.StoredValue)
		ff.grid.SetReadOnly(ff.field.ReadOnly || ff.field.Disabled)
	}
	ff.syncSelectItems(ff.selectOpen)
}

// keyValuesHeight reports the rows the key/value table occupies below the
// label: the column header, the live rows (capped), and the add row when the
// set is editable. An inherited table drops the add row so the panel ends with
// the last inherited pair.
func (ff *FormField) keyValuesHeight() int {
	rows := len(ff.grid.Rows())
	if ff.compact {
		rows = min(rows, compactKeyValueRows)
	} else {
		rows = min(rows, maxKeyValueRows)
	}
	height := ff.grid.headerRows() + rows
	if !ff.grid.ReadOnly() {
		height++
	}
	return height
}

// Blur ends any in-progress cell edit so a field that lost focus never keeps a
// caret blinking or holds text the row has not absorbed yet.
func (ff *FormField) Blur() {
	if ff.grid != nil {
		ff.grid.BlurCell()
	}
}

// Enter tells a field that keyboard focus arrived from a neighbouring field,
// forward or backward, by Tab or by an arrow key. A table starts at its
// first or last stop.
func (ff *FormField) Enter(forward, tab bool) {
	if ff.grid != nil {
		ff.grid.Enter(forward, tab)
	}
}

// ownsTab reports whether Tab moves inside the field before it leaves it.
func (ff *FormField) ownsTab() bool { return ff.grid != nil && !ff.grid.ReadOnly() }

// consumesEscape reports whether Esc first closes something inside the field:
// a text selection or an open table cell. Otherwise Esc goes back.
func (ff *FormField) consumesEscape() bool {
	return ff.hasTextSelection() || ff.grid != nil && ff.grid.Editing()
}

// HoverAt follows the pointer inside the field at a field-local point.
func (ff *FormField) HoverAt(x, y int) EventResult {
	if ff.grid == nil || ff.field.Disabled {
		return EventResult{}
	}
	r := ff.grid.Bounds()
	return ff.grid.HoverAt(x-r.X, y-r.Y)
}

// PointerLeft clears pointer state when the pointer leaves the field.
func (ff *FormField) PointerLeft() {
	if ff.grid != nil {
		ff.grid.PointerLeft()
	}
}

// scrollsAt reports whether a wheel at a field-local point scrolls content
// inside the field before the form scrolls.
func (ff *FormField) scrollsAt(x, y int) bool {
	if ff.field.Disabled {
		return false
	}
	if ff.area != nil {
		return ff.area.Bounds().Contains(x, y)
	}
	return ff.grid != nil && ff.grid.Bounds().Contains(x, y)
}

// Children is intentionally empty. FormField retains its input/list controls
// so the enclosing FormBody owns one form focus scope and action route.
func (ff *FormField) Children() []Component { return nil }

func (ff *FormField) CancelPointerCapture() {
	if ff.control != nil {
		ff.control.CancelPointerCapture()
	}
	if ff.area != nil {
		ff.area.CancelPointerCapture()
	}
	if ff.grid != nil {
		if editor := ff.grid.ActiveEditor(); editor != nil {
			editor.CancelPointerCapture()
		}
	}
}

func (ff *FormField) Measure(_ LayoutContext, cs Constraints) Size {
	return cs.ClampSize(Size{W: cs.MaxW, H: ff.heightIn(cs.MaxW, cs.MaxH) + ff.valueRow()})
}

func (ff *FormField) canStack() bool {
	return !ff.fitReader && !ff.checkRow() && ff.field.Label != "" && ff.field.Type != FieldSeparator && ff.field.Type != FieldSpacer && ff.field.Type != FieldAction && !ff.field.IsSection()
}

func (ff *FormField) valueRow() int {
	if ff.stacked {
		return 1
	}
	return 0
}

// compactReader is the place of a read-only value that shows whole in a docked
// form: beside its label, on as many rows as it needs.
func (ff *FormField) compactReader(width int) (Rect, bool) {
	if !ff.compact || ff.area == nil || !ff.field.ReadOnly || !ff.field.FitValue {
		return Rect{}, false
	}
	x := min(ff.labelIndent()+ff.labelWidth()+TableMinGap, width/2)
	value := Rect{X: x, W: max(1, width-x)}
	value.H = max(1, ff.area.VisualLineCount(value.W))
	return value, true
}

// fittedValue keeps a meter inline if the full value fits. In a stacked
// form it can share the label row instead. Never hide part of a reset time.
func (ff *FormField) fittedValue(width int) (value, meter Rect) {
	value = Rect{X: ff.valueX(width) + 1, Y: ff.valueRow(), W: max(1, ff.boxWidth(width)-2)}
	if ff.loadingMark(width) {
		value.X += loadingMarkW()
		value.W -= loadingMarkW()
	}
	if ff.meter != nil {
		meter = Rect{X: value.X, Y: value.Y, W: min(fieldMeterW, value.W), H: 1}
		switch {
		case rendering.VisibleWidth(ff.field.Value.String())+fieldMeterW+1 <= value.W:
			value.X += fieldMeterW + 1
			value.W -= fieldMeterW + 1
		case ff.stacked && value.W >= rendering.VisibleWidth(ff.field.Label)+fieldMeterW+1:
			meter.X = value.X + value.W - fieldMeterW
			meter.Y = 0
		default:
			value.Y++
		}
	}
	value.H = max(1, ff.area.VisualLineCount(value.W))
	return value, meter
}

// loadingMark reports a read-only value that its owner is reading again.
// The shared activity dot sits in front of the value, and the value stays
// visible until the new one replaces it.
func (ff *FormField) loadingMark(width int) bool {
	return ff.field.Loading && ff.field.ReadOnly && ff.field.FitValue && ff.area != nil &&
		ff.boxWidth(width)-2 > loadingMarkW()+1
}

// loadingMarkW is the room of the activity dot and its gap.
func loadingMarkW() int { return rendering.VisibleWidth(ActivityDot(0)) + 1 }

// Keep validation and important guidance readable at the actual value width.
func (ff *FormField) notes(width int, draw func(int, string, SemanticColor)) int {
	n := 0
	emit := func(text string, role SemanticColor) {
		if text == "" {
			return
		}
		add := func(line string) {
			if draw != nil {
				draw(n, line, role)
			}
			n++
		}
		if width <= 0 || rendering.VisibleWidth(text) <= width {
			add(text)
			return
		}
		for _, line := range rendering.WrapText(text, width) {
			if rendering.VisibleWidth(line) <= width {
				add(line)
				continue
			}
			for _, part := range rendering.HardWrap(line, width) {
				add(part)
			}
		}
	}
	if ff.field.IsSection() {
		if !ff.field.Expanded {
			for _, child := range ff.section {
				if !child.Disabled && child.HasErrors() {
					emit(child.Label+": "+child.Errors[0], ColorError)
					break
				}
			}
		}
	} else if ff.field.Type == FieldNav {
		emit(ff.navDetail(width), ColorMuted)
	} else if !ff.hideDescription || ff.field.DescriptionImportant {
		role := ColorMuted
		if ff.field.DescriptionRisk {
			role = ColorWarning
		}
		emit(ff.field.Description, role)
	}
	for _, msg := range ff.field.Errors {
		emit(msg, ColorError)
	}
	return n
}

func (ff *FormField) heightIn(width, viewport int) int {
	if ff.phone && !ff.fitReader {
		return ff.phoneShapeAt(width, viewport).h
	}
	if ff.field.Type == FieldQR {
		return ff.qrRows(width, viewport)
	}
	return ff.heightAt(width)
}

// qrRows is the height of a QR code, or of the line that asks for room.
func (ff *FormField) qrRows(width, viewport int) int {
	if width < ff.field.Width || viewport < ff.field.Rows {
		return 1
	}
	return ff.field.Rows
}

func (ff *FormField) heightAt(width int) int {
	if ff.field.Type == FieldAction {
		return 1 + ff.notes(width-ff.labelIndent(), nil)
	}
	if ff.field.IsSection() {
		return 1 + ff.notes(width, nil)
	}
	if ff.field.Type == FieldSeparator || ff.field.Type == FieldSpacer {
		return 1
	}
	if ff.compact {
		if value, ok := ff.compactReader(width); ok {
			return value.H + len(ff.field.Errors)
		}
		h := 1 + len(ff.field.Errors)
		if ff.field.Type == FieldKeyValues {
			h += ff.keyValuesHeight()
		}
		return h
	}
	if ff.checkRow() {
		return 1 + ff.notes(max(1, width-ff.checkTextX()), nil)
	}
	h := 1
	switch ff.field.Type {
	case FieldKeyValues:
		h = ff.keyValuesHeight()
	case FieldTextArea:
		h = ff.areaRows()
		if ff.field.FitValue && ff.field.ReadOnly {
			value, _ := ff.fittedValue(width)
			h = value.Y - ff.valueRow() + value.H
		}
	}
	return h + ff.notes(width-ff.valueX(width)-1, nil)
}

func (ff *FormField) Layout(ctx LayoutContext, r Rect) {
	ff.SetBounds(r)
	if ff.fitReader {
		width := r.W
		if width > 1 && ff.area.VisualLineCount(width) > r.H {
			width--
		}
		ff.area.Layout(ctx, Rect{W: width, H: r.H})
		return
	}
	if ff.phone {
		ff.layoutPhone(ctx, r)
		return
	}
	if !ff.compact {
		ff.layoutSpacious(ctx, r)
		return
	}
	controlX, controlW := ff.controlX(r.W), ff.controlWidth(r.W)
	if ff.control != nil {
		if editorX := ff.compactEditorX(r.W); editorX >= 0 {
			// Compact editor rows sit flush at the shared value column:
			// TextField paints its value at its own bounds with no inset,
			// so the first glyph lands on the table's second column.
			ff.control.Layout(ctx, Rect{X: editorX, Y: 0, W: ff.compactInputWidth(max(1, r.W-editorX)), H: 1})
		} else {
			controlW = ff.inputWidth(controlW)
			ff.layoutValue(ctx, controlX+1, 0, max(1, controlW-2))
		}
	}
	if value, ok := ff.compactReader(r.W); ok {
		ff.area.Layout(ctx, value)
	} else if ff.area != nil {
		// Multi-line editor sits below the label row and spans the form width.
		indent := ff.labelIndent()
		ff.area.Layout(ctx, Rect{X: indent + 1, Y: 1, W: max(1, r.W-indent-2), H: ff.areaRows()})
	}
	if ff.grid != nil {
		// The key/value table uses the same body geometry as the multi-line
		// editor so both editors share one left edge and width.
		indent := ff.labelIndent()
		ff.grid.Layout(ctx, Rect{X: indent + 1, Y: 1, W: max(1, r.W-indent-2), H: ff.keyValuesHeight()})
	}
}

// layoutSpacious places the retained editors inside their value-column boxes.
func (ff *FormField) layoutSpacious(ctx LayoutContext, r Rect) {
	vx, boxW := ff.valueX(r.W), ff.boxWidth(r.W)
	y := ff.valueRow()
	if ff.control != nil {
		ff.layoutValue(ctx, vx+1, y, max(1, boxW-2))
	}
	if ff.area != nil {
		value := Rect{X: vx + 1, Y: y, W: max(1, boxW-2), H: ff.areaRows()}
		if ff.field.FitValue && ff.field.ReadOnly {
			var meter Rect
			value, meter = ff.fittedValue(r.W)
			if ff.meter != nil {
				ff.meter.Layout(ctx, meter)
			}
		}
		ff.area.Layout(ctx, value)
	}
	if ff.grid != nil {
		ff.grid.Layout(ctx, Rect{X: vx, Y: y, W: max(1, boxW), H: ff.keyValuesHeight()})
	}
}

// layoutValue places a single-line value, after its progress bar when the
// field has one. Bounds are local to the field.
func (ff *FormField) layoutValue(ctx LayoutContext, x, y, width int) {
	if ff.meter != nil && width > fieldMeterW+1 {
		ff.meter.Layout(ctx, Rect{X: x, Y: y, W: fieldMeterW, H: 1})
		x, width = x+fieldMeterW+1, width-fieldMeterW-1
	} else if ff.meter != nil {
		ff.meter.Layout(ctx, Rect{})
	}
	ff.control.Layout(ctx, Rect{X: x, Y: y, W: width, H: 1})
}

// valueX is the spacious value column: every control's box starts here.
func (ff *FormField) valueX(width int) int {
	if ff.stacked {
		return ff.labelIndent()
	}
	return ff.controlX(width) + 1
}

// boxWidth is the spacious control width by kind: short boxes for numbers
// with units, content-sized switches and segments, and a shared reading
// measure that can grow for long values.
func (ff *FormField) boxWidth(width int) int {
	available := max(1, width-ff.valueX(width))
	switch {
	case (ff.field.Unit != "" || ff.field.Numeric) && (ff.field.Type == FieldText || ff.field.Type == FieldPassword):
		digits := rendering.VisibleWidth(ff.field.Value.String())
		// The unit yields before the value and the caret. A box with only
		// one content cell scrolls a single-digit value out of view.
		return ff.unitInputWidth(available, max(shortControlW, digits+4), max(4, digits+3))
	case ff.field.Type == FieldCycle && ff.field.Style == StyleSwitch:
		// A check box and its widest state, with a blank column at both ends.
		if ff.plainSwitch() {
			return min(available, CheckboxWidth(ff.tokens)+2)
		}
		return min(available, CheckboxWidth(ff.tokens)+ff.maxOptionWidth()+3)
	case ff.field.Type == FieldToggle || ff.field.Type == FieldCheckbox:
		return min(available, CheckboxWidth(ff.tokens)+2)
	case ff.field.Type == FieldCycle && ff.cycleSegments(available) != nil:
		segments := ff.cycleSegments(available)
		last := segments[len(segments)-1]
		return last.x + last.w
	case ff.fillWidth && (ff.field.Type == FieldText || ff.field.Type == FieldTextArea):
		return available
	case ff.field.Width > 0:
		return min(available, ff.field.Width)
	}
	if ff.field.Type == FieldSelect && len(ff.field.Options) > 0 {
		// A list is as wide as its longest choice, so that the mark at its end
		// stands beside the words.
		want := max(min(ff.maxOptionWidth(), wideControlW), rendering.VisibleWidth(ff.selectionText()))
		return min(available, max(leastListW, want+5))
	}
	if ff.field.Type == FieldKeyValues && ff.keyValuesHeight() == 1 && !ff.grid.ReadOnly() {
		return min(available, ff.grid.addWidth()) // nothing but its button
	}
	if available <= wideControlW {
		return available
	}
	want := wideControlW
	switch ff.field.Type {
	case FieldText:
		// Two insets and room for the caret at the end of the value.
		want = rendering.VisibleWidth(ff.field.Value.String()) + 3
	case FieldSelect, FieldMultiSelect:
		want = rendering.VisibleWidth(ff.selectionText()) + 4
	case FieldNav:
		want = rendering.VisibleWidth(ff.navigationSummary()) + 4
	case FieldCycle:
		want = ff.maxOptionWidth() + 6
	case FieldKeyValues:
		return available
	case FieldTextArea:
		if ff.field.FitValue && ff.field.ReadOnly {
			return available
		}
	}
	return min(available, max(wideControlW, want))
}

func (ff *FormField) maxOptionWidth() int {
	w := rendering.VisibleWidth(ff.field.Placeholder)
	for _, option := range ff.field.Options {
		w = max(w, rendering.VisibleWidth(option.Label))
	}
	if w == 0 {
		w = rendering.VisibleWidth("Not set")
	}
	return w
}

// isStepper reports whether a spacious cycle paints as the ‹ value › box.
func (ff *FormField) isStepper(width int) bool {
	if ff.field.Type != FieldCycle || ff.field.Style == StyleSwitch {
		return false
	}
	return ff.cycleSegments(max(1, width-ff.valueX(width))) == nil
}

// Size the popup from the unfiltered choices. Moving it left over the
// label column is preferable to clipping values or losing a detail column.
func (ff *FormField) selectPanel(width, content int) (int, int) {
	x, box := ff.valueX(width), ff.boxWidth(width)
	if ff.compact {
		x, box = ff.controlX(width), ff.controlWidth(width)
	}
	if content == 0 {
		if generation := rendering.WidthProfileGeneration(); ff.optionWidth == 0 || ff.optionProfile != generation {
			ff.optionWidth, ff.optionProfile = 1, generation
			var columns detailColumns
			for _, o := range ff.field.Options {
				if o.Detail == "" {
					ff.optionWidth = max(ff.optionWidth, rendering.VisibleWidth(o.Label))
				} else {
					columns.include(o.Label, o.Detail)
				}
			}
			ff.optionWidth = max(ff.optionWidth, columns.width())
		}
		content = ff.optionWidth
	}
	if ff.field.Type == FieldMultiSelect {
		content += rendering.VisibleWidth(ff.selectIcon("") + iconGap(ff.tokens))
	}
	// The panel starts one column before the control, so that the texts of both
	// start in one column. Its own inset takes that column.
	panel := min(width, max(box+2, content+ff.selectList.itemIndent()+2*WindowInset))
	return max(0, min(x-1, width-panel)), panel
}

// layoutOverlay places an open dropdown inside the form-local row range
// [top, bottom). It opens below the control when it fits, otherwise above.
func (ff *FormField) layoutOverlay(ctx LayoutContext, top, bottom int) {
	if ff.selectList == nil || !ff.selectOpen {
		return
	}
	if ff.phone {
		ff.layoutPhoneCard(ctx, top, bottom)
		return
	}
	ff.selectList.SetDefaultRowBackground(ColorPopupBg)
	ff.selectList.SetInset(WindowInset - 1) // beside the border
	ff.selectList.flushRows = true
	r := ff.Bounds()
	modelWidth := ModelPickerWidth(ff.field.Options, ff.tokens)
	x, width := ff.selectPanel(r.W, modelWidth)
	// A short form gives the space around the search to the choices.
	head, foot := choiceHead, choiceFoot
	if ff.overlayTight = bottom-top < 14; ff.overlayTight {
		head, foot = 1, 0
	} else if ff.fewChoices() {
		head = 1 // the blank row above them
	}
	chrome := head + foot
	available := max(1, bottom-top-chrome)
	stride, header := ff.selectList.ModelRowLayout(max(1, width-2*WindowInset), available, modelWidth > 0 && ctx.Touch)
	fixed := chrome
	if header {
		fixed++
	}
	// Use whole choices on the roomier side of the control. Only cover it
	// when neither side has room for a useful comparison. Anchor the filter
	// to the full catalog, so typing does not move it across the field.
	row := r.Y + ff.valueRow()
	below, above := bottom-row-1, row-top
	count := max(1, len(ff.field.Options), len(ff.selectList.Items()))
	room := max(above, below)
	if room < fixed+min(count, 5)*stride {
		room = bottom - top
	}
	capacity := max(1, (room-fixed)/stride)
	full := fixed + min(count, capacity)*stride
	height := fixed + max(1, min(len(ff.selectList.Items()), capacity))*stride
	y := row + 1
	if full > below {
		y = row - full
		if full > above {
			y = bottom - full
		}
	}
	ff.overlay = Rect{X: x, Y: max(top, y) - r.Y, W: width, H: height}
	filter := WindowFieldRect(width, ff.overlay.Y+min(1, head-1))
	filter.X += x
	if ff.fewChoices() && !ff.overlayTight {
		filter = Rect{}
	}
	ff.selectFilter.Layout(ctx, filter)
	previous := ff.selectList.Scroll().Viewport()
	ff.selectList.Layout(ctx, Rect{X: x + 1, Y: ff.overlay.Y + fixed - foot, W: width - 2, H: height - fixed})
	if previous != ff.selectList.Scroll().Viewport() {
		ff.selectList.ensureVisible(ff.selectList.SelectedIndex())
	}
}

// fewChoices reports a list that a person reads at a glance. Its search comes
// with the first letter that they type.
func (ff *FormField) fewChoices() bool {
	return len(ff.field.Options) > 0 && len(ff.field.Options) <= 8 && !ff.field.Loading && ff.selectFilter.Value() == ""
}

func (ff *FormField) labelIndent() int {
	// Spacious drill-ins are ordinary rows: their label shares the field
	// indent and their box the value column.
	if ff.compact || (ff.field != nil && (ff.field.Type == FieldSeparator || ff.field.Type == FieldSpacer)) {
		return 0
	}
	if ff.tokens == nil {
		return 1
	}
	return max(0, ff.tokens.FormIndent())
}

// controlX returns the label→control boundary: labels start FormIndent columns
// in from section titles, and a 2-cell gap separates the longest label from
// its control.
func (ff *FormField) controlX(width int) int {
	lw := ff.labelWidth() + ff.labelIndent()
	if width-lw-1 < 10 {
		return min(lw, width)
	}
	return lw + 1
}

// editorControlX resolves where the row's editor control starts. Compact
// single-line rows join the shared compact table: their editor starts at the
// plan's first value cell so the value lines up with the nav/cycle value
// column around it (TableMinGap after the longest label) instead of hugging
// its own label. Spacious forms and every other field type keep controlX.
// compactEditorX returns -1 when the row cannot hold the table (narrow
// dock), falling back to the label-hugging geometry.
func (ff *FormField) editorControlX(width int) int {
	if x := ff.compactEditorX(width); x >= 0 {
		return x
	}
	return ff.controlX(width)
}

func (ff *FormField) controlWidth(width int) int {
	w := width - ff.controlX(width)
	if w < 1 {
		return 1
	}
	return w
}

func (ff *FormField) labelWidth() int {
	if ff.labelW > 0 {
		return ff.labelW
	}
	return 16
}

// ActionQRColors switches the visible code between theme and scanner colors.
const ActionQRColors = "qr.colors"

func qrInk(fg, bg cell.Color) cell.Color {
	if !bg.IsDefault() && cell.ContrastRatio(fg, bg) < 4.5 {
		return cell.ContrastInk(bg)
	}
	return fg
}

// QRColorButton offers reversed polarity on dark surfaces. The default
// code has dark marks and a light quiet zone. The choice lives only as long as this code.
func (ff *FormField) QRColorButton() (ActionBarButton, bool) {
	if ff == nil || ff.field.Type != FieldQR || ff.tokens == nil {
		return ActionBarButton{}, false
	}
	bg := ff.surfaceBg()
	if cell.RelativeLuminance(qrInk(ff.tokens.Color(ColorFg), bg)) <= cell.RelativeLuminance(bg) {
		return ActionBarButton{}, false
	}
	label := "Dark QR"
	if ff.darkQR {
		label = "Light QR"
	}
	return ActionBarButton{ID: NewID(ff.ID(), "colors"), Label: label, Action: ActionQRColors, Variant: VariantSecondary, Enabled: true}, true
}

// ToggleQRColors changes only the presentation, never the encoded data.
func (ff *FormField) ToggleQRColors(bar *ActionBar) EventResult {
	if ff == nil || ff.Bounds().Empty() || !bar.ActionEnabled(ActionQRColors) {
		return EventResult{Handled: true}
	}
	ff.darkQR = !ff.darkQR
	button, _ := ff.QRColorButton()
	bar.SetLabel(ActionQRColors, button.Label)
	return EventResult{Handled: true, Invalidate: InvalidateLayout | InvalidatePaint}
}

func (ff *FormField) Paint(buf *surface.CellBuffer, originX, originY int, ctx PaintContext) {
	r := ff.Bounds()
	if r.Empty() {
		return
	}
	bg := cell.NoColor
	labelFG := cell.NoColor
	valueFG := cell.NoColor
	mutedFG := cell.NoColor
	errorFG := cell.NoColor
	dividerFG := cell.NoColor
	if ff.tokens != nil {
		bg = ff.surfaceBg()
		labelFG = ff.tokens.Color(ColorFg)
		valueFG = ff.tokens.Color(ColorFg)
		mutedFG = ff.tokens.Color(ColorMuted)
		errorFG = ff.tokens.Color(ColorError)
		dividerFG = ff.tokens.Color(ColorPopupDivider)
	}
	// Hover tints a row without moving its keyboard focus. Only the focused
	// field gets accent ink and bold; values and meta keep their usual ink.
	focusedRow := ctx.Focused && !ff.field.skipFocus()
	hoveredRow := ctx.Hovered && !ff.field.skipFocus() && !focusedRow
	rowBG := bg
	if focusedRow || hoveredRow {
		rowBG = ff.tokensColor(ColorHover, bg)
	}
	if focusedRow {
		labelFG = ff.tokensColor(ColorAccent, labelFG)
		valueFG = ff.tokensColor(ColorFg, valueFG)
		mutedFG = ff.tokensColor(ColorMuted, mutedFG)
	}
	FillRect(buf, originX, originY, r, cell.BlankCell(bg))
	x, y := originX+r.X, originY+r.Y
	if ff.fitReader {
		ff.area.SetBackgroundColor(bg)
		ff.area.Paint(buf, x, y, ctx)
		if r.W > ff.area.Bounds().W {
			for row := range r.H {
				PaintScrollbarCell(buf, x+r.W-1, y+row, ff.area.Scroll(), r.H, row, ff.tokens, bg)
			}
		}
		return
	}
	if ff.field.Type == FieldQR {
		// Code.String draws the paper with blocks and the marks with
		// spaces. The four-module quiet zone belongs to the paper.
		if r.W < ff.field.Width || r.H < ff.field.Rows {
			buf.WriteString(x, y, rendering.TruncateVisual("Enlarge the window to scan.", r.W, "…"), mutedFG, bg, 0)
			return
		}
		paper, ink := bg, qrInk(valueFG, bg)
		if !ff.darkQR && cell.RelativeLuminance(ink) > cell.RelativeLuminance(paper) {
			paper, ink = ink, paper
		}
		for i, line := range ff.field.Columns {
			buf.WriteString(x+(r.W-ff.field.Width)/2, y+i, line, paper, ink, 0)
		}
		return
	}
	if ff.phone {
		ff.paintPhone(buf, originX, originY, ctx, bg)
		return
	}
	if ff.field.Type == FieldAction {
		button := ff.rowButton(r.W)
		button.Paint(buf, x, y, ff.tokens, bg, ResolveControlState(button.Disabled, focusedRow, false, false, hoveredRow))
		ff.notes(r.W-button.X, func(i int, text string, role SemanticColor) {
			if i+1 < r.H && r.W > button.X {
				buf.WriteString(x+button.X, y+i+1, text, ff.tokensColor(role, mutedFG), bg, 0)
			}
		})
		return
	}
	if ff.field.Type == FieldSpacer {
		return
	}
	if ff.field.IsSection() {
		state := StateDefault
		if focusedRow {
			state = StateFocused
		} else if hoveredRow {
			state = StateHovered
		}
		row := DisclosureRow{W: r.W, H: 1, Label: ff.field.Label, Expanded: ff.field.Expanded}
		row.Paint(buf, x, y, ff.tokens, state)
		// Notes start under the title, which starts at the field's edge.
		ff.notes(r.W, func(i int, text string, role SemanticColor) {
			if i+1 < r.H {
				buf.WriteString(x, y+i+1, text, ff.tokensColor(role, errorFG), bg, 0)
			}
		})
		return
	}
	if ff.field.Type == FieldSeparator {
		ff.paintSeparator(buf, x, y, r.W, mutedFG, dividerFG, bg)
		return
	}
	if !ff.compact {
		ff.paintSpacious(buf, originX, originY, ctx, focusedRow, hoveredRow, bg)
		return
	}
	// Compact docks: one table row per field on the chat surface.
	if ff.field.Type == FieldNav || ff.field.Type == FieldCycle {
		ff.paintCompactRow(buf, x, y, r.W, ctx, labelFG, valueFG, mutedFG, bg)
		return
	}

	multiline := ff.field.Type == FieldTextArea || ff.field.Type == FieldKeyValues
	if (focusedRow || hoveredRow) && !multiline {
		FillRect(buf, 0, 0, Rect{X: x, Y: y, W: r.W, H: 1}, cell.BlankCell(rowBG))
	}
	labelBG := rowBG
	if multiline {
		labelBG = bg
	}
	labelX := x + ff.labelIndent()
	label := rendering.TruncateVisual(ff.field.Label, max(1, ff.labelWidth()), "")
	// Markers are appended after truncation so they are never clipped; they
	// borrow up to 2 cells from the 2-cell label→control gap (controlX =
	// labelW+1) and can never overlap the control itself.
	if ff.field.Required && ff.field.Label != "" {
		label += " *"
	}
	if ff.field.Dirty && ff.field.Label != "" && !ff.hideModified {
		label += " •"
	}
	if (ff.field.Disabled || ff.field.ReadOnly) && !focusedRow {
		labelFG = mutedFG
	}
	labelAttr := cell.Attrs(0)
	if focusedRow {
		labelAttr = cell.AttrBold
	}
	buf.WriteString(labelX, y, label, labelFG, labelBG, labelAttr)

	if _, ok := ff.compactReader(r.W); ok {
		ff.area.SetBackgroundColor(bg)
		ff.area.Paint(buf, x, y, ctx)
		return
	}
	if ff.field.Type == FieldTextArea {
		ff.paintTextAreaBody(buf, x, y, r, ctx, mutedFG, errorFG, focusedRow, rowBG, bg)
		return
	}
	if ff.field.Type == FieldKeyValues {
		ff.paintKeyValuesBody(buf, x, y, r, ctx, mutedFG, errorFG, focusedRow, rowBG, bg)
		return
	}

	// Compact editor rows align at the shared table column; every other row
	// keeps the label-hugging control with a one-cell inset.
	editorX := ff.compactEditorX(r.W)
	controlX := x + ff.editorControlX(r.W)
	controlW := ff.controlWidth(r.W)
	if editorX >= 0 {
		controlW = ff.compactInputWidth(max(1, r.W-editorX))
	}
	contentX := controlX + 1
	if editorX >= 0 {
		contentX = controlX
	}
	contentW := max(1, controlW-2)
	// Compact docks keep the chat surface beneath idle rows.
	controlBG := rowBG
	if editorX < 0 && (ff.field.Type == FieldText || ff.field.Type == FieldPassword) {
		controlW = ff.inputWidth(controlW)
	}

	if ff.field.ReadOnly && isHexColor(ff.field.Value.String()) {
		ff.paintColorValue(buf, contentX, y, contentW, valueFG, mutedFG, controlBG)
	} else if ff.field.Type == FieldText || ff.field.Type == FieldPassword {
		if ff.control != nil {
			fieldCtx := ctx
			fieldCtx.Focused = ctx.Focused
			ff.control.SetBackgroundColor(controlBG)
			ff.control.Paint(buf, originX+r.X, originY+r.Y, fieldCtx)
			if ff.meter != nil {
				ff.meter.Paint(buf, originX+r.X, originY+r.Y, fieldCtx)
			}
			if ff.unitShown() {
				unitX := controlX + controlW + 1
				buf.WriteString(unitX, y, rendering.TruncateVisual(ff.field.Unit, max(0, x+r.W-unitX), "…"), mutedFG, rowBG, 0)
			}
		} else {
			text := ff.field.Value.String()
			if text == "" {
				text = "-"
			}
			buf.WriteString(contentX, y, rendering.TruncateVisual(text, contentW, "…"), valueFG, controlBG, 0)
		}
	} else {
		ff.paintChoice(buf, contentX, y, contentW, valueFG, mutedFG, controlBG)
	}

	line := 1
	for _, err := range ff.field.Errors {
		if line >= r.H {
			break
		}
		buf.WriteString(contentX, y+line, rendering.TruncateVisual(err, contentW, "…"), errorFG, bg, 0)
		line++
	}
}

// paintSpacious renders one settings row. The row itself is never filled:
// focus is a bold label and the fill of its control, and each control is its
// own box on the shared value column, so stacked rows never fuse into one slab
// and text stays aligned when a long value needs extra space.
func (ff *FormField) paintSpacious(buf *surface.CellBuffer, originX, originY int, ctx PaintContext, focused, hovered bool, bg cell.Color) {
	r := ff.Bounds()
	x, y := originX+r.X, originY+r.Y
	fg, muted, accent := ff.tokensColor(ColorFg, cell.NoColor), ff.tokensColor(ColorMuted, cell.NoColor), ff.tokensColor(ColorAccent, cell.NoColor)
	inactive := ff.field.Disabled || ff.field.ReadOnly
	if ff.checkRow() {
		ff.paintCheckRow(buf, x, y, r, focused, hovered, fg, muted, bg)
		return
	}

	indent := ff.labelIndent()
	labelFG, labelAttr := fg, cell.Attrs(0)
	switch {
	case focused:
		labelAttr = cell.AttrBold
		if ff.tokens.Lines() {
			labelFG = accent // the fill of the control does not show with 16 colors
		}
	case inactive:
		labelFG = muted
	}
	labelW := ff.labelWidth() - 1
	if ff.stacked {
		labelW = r.W - indent - 2
	}
	label := rendering.TruncateVisual(ff.field.Label, max(1, labelW), "…")
	if ff.field.Required && ff.field.Label != "" {
		label += " *"
	}
	if ff.field.Dirty && ff.field.Label != "" && !ff.hideModified {
		label += " " + DefaultGlyphsFromTokens(ff.tokens).Modified
	}
	buf.WriteString(x+indent, y, label, labelFG, bg, labelAttr)
	if source := ff.stackedSource(r.W - indent - 1); source != "" {
		buf.WriteString(x+r.W-1-rendering.VisibleWidth(source), y, source, muted, bg, 0)
	}

	fieldY := y
	y += ff.valueRow()
	vx, boxW := x+ff.valueX(r.W), ff.boxWidth(r.W)
	box := ff.boxBG(focused, hovered, bg)
	valueFG := fg
	if ff.field.Disabled {
		valueFG = muted
	}
	rows := 1
	switch ff.field.Type {
	case FieldText, FieldPassword:
		if ff.field.ReadOnly && isHexColor(ff.field.Value.String()) {
			ff.paintColorValue(buf, vx+1, y, boxW-1, valueFG, muted, bg)
			break
		}
		if ff.field.ReadOnly {
			box = bg
		}
		ff.paintRound(buf, vx, y, boxW, box, bg)
		if ff.control != nil {
			ff.control.SetBackgroundColor(box)
			ff.control.Paint(buf, x, fieldY, ctx)
		}
		if ff.meter != nil {
			ff.meter.Paint(buf, x, fieldY, ctx)
		}
		if ff.unitShown() {
			buf.WriteString(vx+boxW+1, y, rendering.TruncateVisual(ff.field.Unit, max(0, x+r.W-vx-boxW-1), "…"), muted, bg, 0)
		}
	case FieldTextArea:
		rows = ff.area.Bounds().Y - ff.valueRow() + ff.area.Bounds().H
		if ff.field.ReadOnly {
			box = bg
		}
		FillRect(buf, 0, 0, Rect{X: vx, Y: y, W: boxW, H: rows}, cell.BlankCell(box))
		if ff.area != nil {
			ff.area.SetBackgroundColor(box)
			ff.area.Paint(buf, x, fieldY, ctx)
		}
		if !ff.field.ReadOnly {
			roundCorners(buf, Rect{X: vx, Y: y, W: boxW, H: rows}, box, ff.tokens)
		}
		if ff.meter != nil {
			ff.meter.Paint(buf, x, fieldY, ctx)
		}
		if ff.loadingMark(r.W) {
			buf.WriteString(vx+1, y, ActivityDot(ctx.Frame), ff.tokensColor(ColorAccent, valueFG), box, 0)
		}
	case FieldKeyValues:
		rows = ff.keyValuesHeight()
		if ff.grid != nil {
			if ff.grid.ReadOnly() {
				box = ff.tokensColor(ColorPopupSubtleBg, bg)
			}
			ff.grid.SetFill(box)
			ff.grid.Paint(buf, x, fieldY, ctx)
			if rows == 1 {
				ff.paintEnds(buf, vx, y, boxW, box, bg)
			} else {
				roundCorners(buf, Rect{X: vx, Y: y, W: boxW, H: rows}, box, ff.tokens)
			}
		}
	case FieldSelect, FieldMultiSelect:
		ff.paintSelectBox(buf, vx, y, boxW, valueFG, muted, box, bg)
	case FieldCycle:
		ff.paintSpaciousCycle(buf, vx, y, boxW, r.W, focused, hovered, valueFG, muted, bg)
	case FieldToggle, FieldCheckbox:
		ff.paintSwitch(buf, vx, y, boxW, focused, hovered, valueFG, muted, bg)
	case FieldNav:
		ff.paintNavigation(buf, vx, y, boxW, focused || hovered, valueFG, muted, bg)
	}

	contentX, contentW := vx+1, max(1, r.W-ff.valueX(r.W)-1)
	ff.notes(contentW, func(i int, text string, role SemanticColor) {
		if rows+i+ff.valueRow() < r.H {
			buf.WriteString(contentX, y+rows+i, text, ff.tokensColor(role, muted), bg, 0)
		}
	})
}

// boxBG is the fill of a spacious control: raised while idle, the hover fill
// while the pointer rests on it or it owns focus.
func (ff *FormField) boxBG(focused, hovered bool, bg cell.Color) cell.Color {
	switch {
	case ff.field.Disabled:
	case focused && ff.control == nil && ff.area == nil && ff.grid == nil:
		return ff.tokensColor(ColorSelection, bg) // no caret shows where the keys go
	}
	role := ColorPopupBg
	if ff.surfaceSet {
		role = ff.surfaceRole
	}
	return fieldFill(ff.tokens, role, (focused || hovered) && !ff.field.Disabled)
}

// fieldFill is the fill of a field that stands on surface, at rest or with the
// pointer or the keys on it. A window is lighter than a page, and the fill of a
// field on a page would hardly show there.
func fieldFill(tokens *TokenSet, surface SemanticColor, active bool) cell.Color {
	switch {
	case surface == ColorPopupBg && active:
		return tokens.Color(surface).Blend(tokens.Color(ColorFg), .13)
	case surface == ColorPopupBg:
		return tokens.Color(surface).Blend(tokens.Color(ColorFg), .07)
	case active:
		return tokens.Color(ColorHover)
	}
	return tokens.Color(ColorPopupSubtleBg)
}

// switchOn reports the state of a control that is on or off.
func (ff *FormField) switchOn() bool {
	if ff.field.Type == FieldCycle {
		return ff.selectedIndex() == 0 // On and Yes come first (BoolFieldState)
	}
	return ff.field.Value.Bool()
}

// unitShown reports a value that has a unit. An empty box says "No limit", and
// that has none.
func (ff *FormField) unitShown() bool {
	return ff.field.Unit != "" && ff.field.Value.String() != ""
}

// switchText is the state of a check box in words, when it says more than the
// mark does.
func (ff *FormField) switchText() string {
	if ff.field.Type != FieldCycle || ff.plainSwitch() {
		return ""
	}
	return ff.cycleLabel()
}

// plainSwitch reports a choice of on and off, which the check box says alone.
func (ff *FormField) plainSwitch() bool {
	first := ff.field.Options[0].Label
	return first == "On" || first == "Yes"
}

// paintSwitch draws a check box. It is no box of its own: a fill comes with the
// pointer or the keys.
func (ff *FormField) paintSwitch(buf *surface.CellBuffer, x, y, w int, focused, hovered bool, fg, muted, bg cell.Color) {
	fill := bg
	if (focused || hovered) && !ff.field.Disabled {
		fill = ff.boxBG(focused, hovered, bg)
		ff.paintRound(buf, x, y, w, fill, bg)
	}
	text := ff.switchText()
	ink := muted
	if ff.switchOn() && !ff.field.Disabled {
		ink = legible(ff.tokensColor(ColorPopupButtonBg, fg), fill)
	}
	lead := checkboxLead(ff.tokens, ff.switchOn(), false)
	buf.WriteString(x+1, y, strings.TrimRight(lead, " "), ink, fill, 0)
	at := x + 1 + rendering.VisibleWidth(lead)
	buf.WriteString(at, y, rendering.TruncateVisual(text, max(0, x+w-at), ""), fg, fill, 0)
}

func (ff *FormField) paintRound(buf *surface.CellBuffer, x, y, w int, fill, behind cell.Color) {
	paintRound(buf, x, y, w, fill, behind, ff.tokens)
}

// paintEnds rounds the ends of a row that is filled already.
func (ff *FormField) paintEnds(buf *surface.CellBuffer, x, y, w int, fill, behind cell.Color) {
	if ff.tokens.Chips() && w > 2 {
		buf.Set(x, y, cell.NewCell(roundLeft, fill, behind, 0))
		buf.Set(x+w-1, y, cell.NewCell(roundRight, fill, behind, 0))
	}
}

// paintSegment writes one choice of a track that is w wide at x. The chosen one
// lies on the track with a fill of its own.
func paintSegment(buf *surface.CellBuffer, x, y, w int, segment cycleSegment, label string, selected bool, ink, chosen, box, bg cell.Color, tokens *TokenSet) {
	fill, attr := box, cell.Attrs(0)
	if selected {
		fill, attr = chosen, cell.AttrBold
		behind := box
		if segment.x == 0 || segment.x+segment.w == w {
			behind = bg
		}
		paintRound(buf, x+segment.x, y, segment.w, fill, behind, tokens)
		if segment.x == 0 && tokens.Chips() {
			buf.Set(x+segment.w-1, y, cell.NewCell(roundRight, fill, box, 0))
		} else if behind == bg && tokens.Chips() {
			buf.Set(x+segment.x, y, cell.NewCell(roundLeft, fill, box, 0))
		}
	}
	text := rendering.TruncateVisual(label, max(0, segment.w-2), "…")
	buf.WriteString(x+segment.x+(segment.w-rendering.VisibleWidth(text))/2, y, text, ink, fill, attr)
}

// PaintSegments draws a track of choices of the given widths, as a form does.
// The focus of the keys makes the chosen one strong.
func PaintSegments(buf *surface.CellBuffer, x, y int, labels []string, widths []int, selected int, focused bool, disabled func(int) bool, tokens *TokenSet, bg cell.Color) {
	total := 0
	for _, w := range widths {
		total += w
	}
	fg, muted, box, chosen := tokens.Color(ColorFg), tokens.Color(ColorMuted), tokens.Color(ColorPopupSubtleBg), tokens.Color(ColorSelection)
	if focused {
		chosen = tokens.Color(ColorPopupButtonBg)
	}
	paintRound(buf, x, y, total, box, bg, tokens)
	at := 0
	for i, label := range labels {
		ink := muted
		switch {
		case i == selected:
			ink = legible(fg, chosen)
		case disabled != nil && disabled(i):
			ink = box.Blend(muted, .5)
		}
		paintSegment(buf, x, y, total, cycleSegment{x: at, w: widths[i], index: i}, label, i == selected, ink, chosen, box, bg, tokens)
		at += widths[i]
	}
}

// paintRound fills one row of a control that is pressed, not typed into. Its
// ends are half circles, as those of a button (Button.paintChip).
func paintRound(buf *surface.CellBuffer, x, y, w int, fill, behind cell.Color, tokens *TokenSet) {
	FillRect(buf, 0, 0, Rect{X: x, Y: y, W: w, H: 1}, cell.BlankCell(fill))
	if tokens.Chips() && w > 2 {
		buf.Set(x, y, cell.NewCell(roundLeft, fill, behind, 0))
		buf.Set(x+w-1, y, cell.NewCell(roundRight, fill, behind, 0))
	}
}

func (ff *FormField) paintSelectBox(buf *surface.CellBuffer, x, y, w int, fg, muted, box, bg cell.Color) {
	ff.paintRound(buf, x, y, w, box, bg)
	// The same down/up mark as accordion headers: a codicon with a Nerd Font.
	indicator := AccordionChevron(ff.tokens, ff.selectOpen)
	text, ink, attr := ff.selectionText(), fg, cell.Attrs(0)
	if text == "" {
		text, ink, attr = ff.field.Placeholder, muted, 0
		if text == "" {
			text = "Not set"
		}
		if ff.field.Loading {
			text = mapNonEmpty(ff.field.LoadMessage, "Loading…")
		}
	}
	buf.WriteString(x+1, y, rendering.TruncateMiddleVisual(text, max(1, w-4), "…"), ink, box, attr)
	if w >= 4 {
		buf.WriteString(x+w-3, y, indicator, muted, box, 0)
	}
}

func (ff *FormField) selectionText() string {
	if ff.field.Type == FieldMultiSelect {
		labels := make([]string, 0, len(ff.field.Value.Strings()))
		for _, id := range ff.field.Value.Strings() {
			labels = append(labels, ff.optionLabel(id))
		}
		return strings.Join(labels, ", ")
	}
	if value := ff.field.Value.String(); value != "" || ff.field.stepped {
		return ff.optionLabel(value)
	}
	return ""
}

func (ff *FormField) optionLabel(id string) string {
	for _, option := range ff.field.Options {
		if option.ID == id {
			return option.Label
		}
	}
	return id
}

func mapNonEmpty(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

func (ff *FormField) rowButton(width int) RowButton {
	x := ff.labelIndent()
	return RowButton{X: x, W: min(ButtonWidth(ff.field.Label), max(0, width-x)), H: 1,
		Label: ff.field.Label, Action: ff.field.Target, Variant: ff.field.Variant, Disabled: ff.field.Disabled || ff.field.ReadOnly}
}

func (ff *FormField) navigationSummary() string {
	if len(ff.field.Columns) == 0 {
		return strings.TrimSpace(ff.field.Value.String())
	}
	sep := "  "
	if ff.stacked || ff.phone {
		sep = TableSep
	}
	return strings.Join(ff.field.Columns, sep)
}

// Only a destination gets a chevron. Its summary is text, not an input.
func (ff *FormField) paintNavigation(buf *surface.CellBuffer, x, y, w int, active bool, fg, muted, bg cell.Color) {
	summary := ff.navigationSummary()
	arrow := muted
	if active {
		arrow = fg
	}
	if w > 4 {
		buf.WriteString(x+1, y, rendering.TruncateMiddleVisual(summary, w-4, "…"), muted, bg, 0)
	}
	if w >= 3 && !ff.field.ReadOnly && !ff.field.Disabled {
		buf.WriteString(x+w-2, y, ff.navigationGlyph(), arrow, bg, 0)
	}
}

// paintSpaciousCycle draws a switch, a segmented pill, or a fixed-width
// ‹ value › stepper whose arrows hold their columns as values change.
func (ff *FormField) paintSpaciousCycle(buf *surface.CellBuffer, x, y, w, rowW int, focused, hovered bool, fg, muted, bg cell.Color) {
	box := ff.boxBG(focused, hovered, bg)
	switch {
	case ff.field.Style == StyleSwitch:
		ff.paintSwitch(buf, x, y, w, focused, hovered, fg, muted, bg)
		return
	case !ff.isStepper(rowW):
		// One track holds every choice, and the chosen one lies on it.
		selected := ff.selectedIndex()
		idle, chosen := muted, ff.tokensColor(ColorSelection, box)
		if hovered && !ff.field.Disabled {
			idle = fg
		}
		box = ff.boxBG(false, hovered, bg)
		if focused && !ff.field.Disabled {
			chosen = ff.tokensColor(ColorPopupButtonBg, chosen)
		}
		paintRound(buf, x, y, w, box, bg, ff.tokens)
		for _, segment := range ff.cycleSegments(max(1, rowW-ff.valueX(rowW))) {
			option := ff.field.Options[segment.index]
			ink := idle
			if segment.index == selected {
				ink = legible(fg, chosen)
			}
			if option.Disabled {
				ink = muted
			}
			paintSegment(buf, x, y, w, segment, option.Label, segment.index == selected, ink, chosen, box, bg, ff.tokens)
		}
		return
	}
	arrow := fg
	if ff.field.Disabled {
		arrow = muted
	}
	// An arrow with nowhere left to go dims: the scale ends there.
	index, last := ff.selectedIndex(), len(ff.field.Options)-1
	leftInk, rightInk := arrow, arrow
	if index <= 0 {
		leftInk = muted
	}
	if index >= last {
		rightInk = muted
	}
	ff.paintArrowBox(buf, x, y, w, ff.cycleLabel(), leftInk, rightInk, fg, box)
}

// paintArrowBox is the ‹ value › box of a stepper: arrows on fixed columns at both ends, the value centered between them.
func (ff *FormField) paintArrowBox(buf *surface.CellBuffer, x, y, w int, value string, leftInk, rightInk, fg, box cell.Color) {
	ff.paintRound(buf, x, y, w, box, ff.surfaceBg())
	g := DefaultGlyphsFromTokens(ff.tokens)
	buf.WriteString(x+1, y, g.CycleLeft, leftInk, box, cell.AttrBold)
	if w >= 4 {
		buf.WriteString(x+w-2, y, g.CycleRight, rightInk, box, cell.AttrBold)
	}
	label := rendering.TruncateVisual(value, max(1, w-6), "…")
	buf.WriteString(x+max(3, (w-rendering.VisibleWidth(label))/2), y, label, fg, box, 0)
}

// paintTextAreaBody renders the multi-line editor below the label row plus
// the description and validation errors underneath it.
func (ff *FormField) paintTextAreaBody(buf *surface.CellBuffer, x, y int, r Rect, ctx PaintContext, mutedFG, errorFG cell.Color, focusedRow bool, rowBG, bg cell.Color) {
	if ff.area == nil {
		return
	}
	indent := ff.labelIndent()
	editorX := x + indent + 1
	editorW := max(1, r.W-indent-2)
	// Unfocused editors keep the raised field fill; focused editors keep the
	// row highlight so the whole field reads as one surface.
	editorBG := rowBG
	if !focusedRow {
		editorBG = ff.tokensColor(ColorPopupSubtleBg, bg)
	}
	FillRect(buf, 0, 0, Rect{X: editorX - 1, Y: y + 1, W: editorW + 2, H: ff.areaRows()}, cell.BlankCell(editorBG))
	ff.area.SetBackgroundColor(editorBG)
	// TextArea bounds are FormField-local and already carry Y=1. Pass the
	// field's paint origin unchanged; pre-adding one row double-translates the
	// editor fill and overwrites the description row below it.
	ff.area.Paint(buf, x, y, ctx)

	line := 1 + ff.areaRows()
	if (!ff.hideDescription || ff.field.DescriptionImportant) && ff.field.Description != "" && line < r.H {
		buf.WriteString(editorX, y+line, rendering.TruncateVisual(ff.field.Description, editorW, "…"), mutedFG, bg, 0)
		line++
	}
	for _, err := range ff.field.Errors {
		if line >= r.H {
			break
		}
		buf.WriteString(editorX, y+line, rendering.TruncateVisual(err, editorW, "…"), errorFG, bg, 0)
		line++
	}
}

// paintKeyValuesBody renders the key/value table below the label row plus the
// description and validation errors underneath it. It shares the multi-line
// editor's body geometry and surface treatment.
func (ff *FormField) paintKeyValuesBody(buf *surface.CellBuffer, x, y int, r Rect, ctx PaintContext, mutedFG, errorFG cell.Color, focusedRow bool, rowBG, bg cell.Color) {
	if ff.grid == nil {
		return
	}
	indent := ff.labelIndent()
	editorX := x + indent + 1
	editorW := max(1, r.W-indent-2)
	gridH := ff.keyValuesHeight()
	// Unfocused editors keep the raised field fill; the focused editor keeps
	// the row highlight so the whole field reads as one surface.
	editorBG := rowBG
	if !focusedRow {
		editorBG = ff.tokensColor(ColorPopupSubtleBg, bg)
	}
	FillRect(buf, 0, 0, Rect{X: editorX - 1, Y: y + 1, W: editorW + 2, H: gridH}, cell.BlankCell(editorBG))
	ff.grid.SetFill(editorBG)
	// Grid bounds already carry Y=1: pass the field's paint origin unchanged.
	ff.grid.Paint(buf, x, y, ctx)

	line := 1 + gridH
	if !ff.compact && (!ff.hideDescription || ff.field.DescriptionImportant) && ff.field.Description != "" && line < r.H {
		buf.WriteString(editorX, y+line, rendering.TruncateVisual(ff.field.Description, editorW, "…"), mutedFG, bg, 0)
		line++
	}
	for _, err := range ff.field.Errors {
		if line >= r.H {
			break
		}
		buf.WriteString(editorX, y+line, rendering.TruncateVisual(err, editorW, "…"), errorFG, bg, 0)
		line++
	}
}

func (ff *FormField) paintSeparator(buf *surface.CellBuffer, x, y, width int, labelFG, lineFG, bg cell.Color) {
	if width < 1 {
		return
	}
	ruleY := y
	label := strings.TrimSpace(ff.field.Label)
	border := string(FirstRune(DefaultGlyphsFromTokens(ff.tokens).BorderH, '-'))
	if label == "" {
		buf.WriteString(x, ruleY, strings.Repeat(border, width), lineFG, bg, 0)
		return
	}
	labelWidth := rendering.VisibleWidth(label)
	if labelWidth+3 >= width {
		buf.WriteString(x, ruleY, rendering.TruncateVisual(label, width, ""), labelFG, bg, 0)
		return
	}
	buf.WriteString(x, ruleY, label, labelFG, bg, 0)
	lineX := x + labelWidth + 2
	lineW := width - labelWidth - 2
	buf.WriteString(lineX, ruleY, strings.Repeat(border, lineW), lineFG, bg, 0)
}

func (ff *FormField) PaintOverlay(buf *surface.CellBuffer, originX, originY int, ctx PaintContext, form Rect) {
	if !ff.selectOpen || ff.selectList == nil {
		return
	}
	if ff.phone {
		ff.paintPhoneCard(buf, originX, originY, ctx, form)
		return
	}
	r := ff.Bounds()
	x, y := originX+r.X, originY+r.Y
	panelBG := ff.tokensColor(ColorPopupBg, cell.NoColor)
	mutedFG := ff.tokensColor(ColorMuted, cell.NoColor)
	panel := ff.overlay
	panel.X, panel.Y = x+panel.X, y+panel.Y
	contentX, contentW := panel.X+WindowInset, max(1, panel.W-2*WindowInset)
	FillRect(buf, 0, 0, panel, cell.BlankCell(panelBG))
	head, few := 1, !ff.overlayTight && ff.fewChoices()
	if !ff.overlayTight && !few {
		head = choiceHead
	}
	rule := cell.NewCell(FirstRune(DefaultGlyphsFromTokens(ff.tokens).BorderH, '─'), ff.tokensColor(ColorPopupDivider, mutedFG), panelBG, 0)
	if !ff.overlayTight && !few {
		for i := range panel.W {
			buf.Set(panel.X+i, panel.Y+head-1, rule)
		}
	}
	if !few {
		ff.selectFilter.SetBackgroundColor(panelBG)
		ff.selectFilter.Paint(buf, originX+r.X, originY+r.Y, ctx)
	}
	if len(ff.field.Options) == 0 && len(ff.selectList.Items()) == 0 {
		message := "No options available"
		if ff.field.Loading {
			message = ff.field.LoadMessage
			if message == "" {
				message = "Loading..."
			}
		}
		buf.WriteString(contentX, panel.Y+head, rendering.TruncateVisual(message, contentW, "…"), mutedFG, panelBG, 0)
	} else {
		ff.selectList.PaintModelHeader(buf, panel.X, y+ff.selectList.Bounds().Y-1)
		ff.selectList.Paint(buf, originX+r.X, originY+r.Y, ctx)
	}
	// The rim comes last, over the ends of the rows and the line.
	if ff.overlayTight {
		paintEdgeSides(buf, panel, ff.tokensColor(ColorPopupBorder, mutedFG))
	} else if ff.tokens.Lines() {
		PaintOutline(buf, panel, ff.tokens, ff.tokensColor(ColorPopupBorder, mutedFG), panelBG)
	} else {
		PaintEdge(buf, panel, ff.tokensColor(ColorPopupBorder, mutedFG), panelBG, false)
	}
	_ = form
}

func (ff *FormField) paintChoice(buf *surface.CellBuffer, x, y, width int, fg, muted, bg cell.Color) {
	if width < 1 {
		return
	}
	value := ff.field.Value.String()
	text := value
	indicator := ""
	switch ff.field.Type {
	case FieldSelect:
		for _, option := range ff.field.Options {
			if option.ID == value {
				text = option.Label
				break
			}
		}
		indicator = AccordionChevron(ff.tokens, ff.selectOpen)
	case FieldMultiSelect:
		labels := make([]string, 0, len(ff.field.Value.Strings()))
		for _, selectedID := range ff.field.Value.Strings() {
			for _, option := range ff.field.Options {
				if option.ID == selectedID {
					labels = append(labels, option.Label)
					break
				}
			}
		}
		text = strings.Join(labels, ", ")
		indicator = AccordionChevron(ff.tokens, ff.selectOpen)
	case FieldCycle:
		text = ff.cycleDisplay()
	case FieldToggle, FieldCheckbox:
		text = checkboxMark(ff.tokens, ff.field.Value.Bool(), false)
	case FieldNav:
		text = ff.field.Label
		if ff.field.Description != "" {
			text += "  " + ff.field.Description
		}
		text += "  >"
	}
	if text == "" {
		text = ff.field.Placeholder
	}
	if text == "" {
		text = "Not configured"
		fg = muted
	}
	if ff.compact {
		buf.WriteString(x, y, rendering.TruncateVisual(text, max(1, width-rendering.VisibleWidth(indicator)-1), "…"), fg, bg, 0)
		if indicator != "" {
			buf.WriteString(x+width-rendering.VisibleWidth(indicator), y, indicator, muted, bg, 0)
		}
		return
	}
	FillRect(buf, 0, 0, Rect{X: x, Y: y, W: width, H: 1}, cell.BlankCell(bg))
	textX, textW := x, width
	if indicator != "" {
		borderFG := ff.tokensColor(ColorPopupBorder, muted)
		if ff.selectOpen {
			borderFG = ff.tokensColor(ColorPopupBorderFocused, borderFG)
		}
		vBorder := FirstRune(DefaultGlyphsFromTokens(ff.tokens).BorderV, '│')
		buf.Set(x, y, cell.NewCell(vBorder, borderFG, bg, 0))
		if width >= 2 {
			buf.Set(x+width-1, y, cell.NewCell(vBorder, borderFG, bg, 0))
		}
		textX = x + 1
		textW = max(1, width-2)
	}
	if indicator == "" {
		buf.WriteString(x, y, rendering.TruncateVisual(text, width, "…"), fg, bg, 0)
		return
	}
	indicatorW := rendering.VisibleWidth(indicator)
	labelW := max(1, textW-indicatorW-1)
	buf.WriteString(textX, y, rendering.TruncateVisual(text, labelW, "…"), fg, bg, 0)
	buf.WriteString(textX+textW-indicatorW, y, indicator, muted, bg, 0)
}

func (ff *FormField) paintColorValue(buf *surface.CellBuffer, x, y, width int, fg, muted, bg cell.Color) {
	if width < 1 {
		return
	}
	hex := ff.field.Value.String()
	swatchFG := rendering.LipglossColorToCell(hex)
	if swatchFG.IsDefault() {
		swatchFG = fg
	}
	swatch := "██"
	rest := " " + hex + "  (preset)"
	used := rendering.VisibleWidth(swatch)
	buf.WriteString(x, y, rendering.TruncateVisual(swatch, width, ""), swatchFG, bg, 0)
	if used < width {
		buf.WriteString(x+used, y, rendering.TruncateVisual(rest, width-used, ""), muted, bg, 0)
	}
}

func isHexColor(s string) bool {
	if len(s) != 7 || s[0] != '#' {
		return false
	}
	for i := 1; i < 7; i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}

func (ff *FormField) tokensColor(role SemanticColor, fallback cell.Color) cell.Color {
	if ff.tokens == nil {
		return fallback
	}
	return ff.tokens.Color(role)
}

func (ff *FormField) Handle(ctx EventContext, evt Event) EventResult {
	if ff.field.Disabled {
		return EventResult{}
	}
	// Read-only text controls remain readers: they own navigation, selection
	// and copy, while the control itself rejects every mutation.
	if ff.field.ReadOnly && ff.area == nil && ff.control == nil {
		return EventResult{}
	}
	if ff.phone {
		if result, handled := ff.handlePhone(ctx, evt); handled {
			return result
		}
	}
	switch ff.field.Type {
	case FieldText, FieldPassword:
		if ff.control == nil {
			return EventResult{}
		}
		before := ff.control.Value()
		result := ff.control.Handle(ff.controlContext(ctx), evt)
		if ff.control.Value() != before {
			ff.setValue(StringValue(ff.control.Value()))
			if ff.field.Live {
				// Live fields preview per keystroke: every value change
				// emits form.changed so hosts can apply it immediately.
				result.Action = &Action{ID: "form.changed", Payload: ff.field.ID}
				result.Invalidate |= InvalidateLayout | InvalidatePaint
			}
		}
		return result
	case FieldTextArea:
		if ff.area == nil {
			return EventResult{}
		}
		before := ff.area.Value()
		result := ff.area.Handle(ff.controlContext(ctx), evt)
		if ff.area.Value() != before {
			ff.setValue(StringValue(ff.area.Value()))
		}
		return result
	case FieldKeyValues:
		if ff.grid == nil {
			return EventResult{}
		}
		before := ff.grid.Value()
		result := ff.grid.Handle(ChildEventContext(ctx, ff.grid.Bounds()), evt)
		if ff.grid.Value() != before {
			// Row count can change, so the field re-measures.
			ff.setValue(StringValue(ff.grid.Value()))
			result.Handled = true
			result.Invalidate |= InvalidateLayout | InvalidatePaint
		}
		return result
	case FieldSelect, FieldMultiSelect:
		return ff.handleSelect(ctx, evt)
	case FieldCycle:
		return ff.handleCycle(ctx, evt)
	case FieldToggle, FieldCheckbox:
		return ff.handleToggle(ctx, evt)
	case FieldAction:
		if evt.IsKey() && (evt.Key.Code == tea.KeyEnter || evt.Key.Code == tea.KeySpace) ||
			evt.Kind == EventMouseClick && evt.MouseClick.Button == tea.MouseLeft && ff.rowButton(ff.Bounds().W).ActionAt(ctx.LocalX, ctx.LocalY) != "" {
			return EventResult{Handled: true, Action: &Action{ID: ff.field.Target, Payload: ff.field.ID}, Invalidate: InvalidateFocus | InvalidatePaint}
		}
	case FieldNav:
		if ff.field.IsSection() && evt.IsKey() && (evt.Key.Code == tea.KeyLeft || evt.Key.Code == tea.KeyRight) {
			if ff.field.Expanded == (evt.Key.Code == tea.KeyRight) {
				return EventResult{Handled: true}
			}
			return EventResult{Handled: true, Action: &Action{ID: ff.field.Target, Payload: ff.field.ID}}
		}
		if evt.IsKey() && (evt.Key.Code == tea.KeyEnter || evt.Key.Code == tea.KeySpace || evt.Key.Code == tea.KeyRight) {
			return EventResult{Handled: true, Action: &Action{ID: ff.field.Target, Payload: ff.field.ID}}
		}
		if evt.Kind == EventMouseClick && evt.MouseClick.Button == tea.MouseLeft {
			return EventResult{Handled: true, Action: &Action{ID: ff.field.Target, Payload: ff.field.ID}, Invalidate: InvalidateFocus | InvalidatePaint}
		}
	}
	return EventResult{}
}

func (ff *FormField) paintCompactRow(buf *surface.CellBuffer, x, y, width int, ctx PaintContext, labelFG, valueFG, muted, bg cell.Color) {
	if ff.field == nil {
		return
	}
	if ff.field.Disabled {
		labelFG = muted
		valueFG = muted
	}
	focused := ctx.Focused && !ff.field.Disabled && !ff.field.skipFocus()
	hovered := ctx.Hovered && !ff.field.Disabled && !ff.field.skipFocus() && !focused
	rowBG := bg
	if focused || hovered {
		rowBG = ff.tokensColor(ColorHover, bg)
		FillRect(buf, 0, 0, Rect{X: x, Y: y, W: width, H: 1}, cell.BlankCell(rowBG))
	}
	if focused {
		labelFG = ff.tokensColor(ColorAccent, labelFG)
	}
	chevron := ff.navigationGlyph()
	chevronW := rendering.VisibleWidth(chevron)
	if ff.field.Type == FieldNav && !ff.field.ReadOnly && !ff.field.Disabled && chevronW > 0 && chevronW <= width {
		chevronFG := muted
		if focused {
			chevronFG = labelFG
		}
		buf.WriteString(x+width-chevronW, y, chevron, chevronFG, rowBG, 0)
	}
	label := rendering.TruncateVisual(ff.field.Label, max(1, ff.labelWidth()), "…")
	labelAttr := cell.Attrs(0)
	if focused {
		labelAttr = cell.AttrBold
	}
	buf.WriteString(x, y, label, labelFG, rowBG, labelAttr)
	raw := ff.compactColumnsRaw()
	if len(raw) == 0 {
		return
	}
	cells, colMins := ff.compactCellMins(raw)
	inherited := ff.field.Inherited
	// Reserve the nav chevron plus a small gutter on every compact row so
	// Multi Agent's inherited column lands on the same cells as the agent
	// rows and the trailing meta text ("inherited from workspace") never
	// hugs the chevron or the focused row's right edge.
	trailerW := chevronW + TableMinGap
	plan := planCompactTable(width, ff.labelWidth(), trailerW, colMins)
	ff.paintTableCells(buf, x, y, width-trailerW, plan, cells, inherited, valueFG, muted, rowBG)
}

func (ff *FormField) paintTableCells(buf *surface.CellBuffer, x, y, width int, plan compactTablePlan, cells []string, inherited bool, valueFG, muted, bg cell.Color) {
	if len(cells) == 0 {
		return
	}
	sepW := rendering.VisibleWidth(TableSep)
	col := plan.labelW + plan.gapL
	last := len(cells) - 1
	for i, text := range cells {
		if i > 0 {
			if col+sepW > width {
				return
			}
			if strings.TrimSpace(text) != "" {
				buf.WriteString(x+col, y, TableSep, muted, bg, 0)
			}
			col += sepW
		}
		w := plan.colW[i]
		if strings.TrimSpace(text) == "" {
			col += w
			continue
		}
		if w < 1 || col >= width {
			return
		}
		fg := valueFG
		if inherited && i == last {
			fg = muted
		}
		truncate := rendering.TruncateVisual
		if ff.field.Type == FieldNav && (!inherited || i != last) {
			truncate = rendering.TruncateMiddleVisual
		}
		buf.WriteString(x+col, y, truncate(text, min(w, width-col), "…"), fg, bg, 0)
		col += w
	}
}

func (ff *FormField) compactColumnsRaw() []string {
	if ff.field == nil {
		return nil
	}
	switch ff.field.Type {
	case FieldNav:
		if cols := ff.field.tableColumns(); len(cols) > 0 {
			return cols
		}
		text := strings.TrimSpace(ff.field.Description)
		if text == "" {
			text = strings.TrimSpace(ff.field.Value.String())
		}
		cols := make([]string, 0, 2)
		if text != "" {
			cols = append(cols, text)
		}
		if text != "" && ff.field.Inherited {
			if suffix := ff.inheritedSuffix(); suffix != "" {
				cols = append(cols, suffix)
			}
		}
		return cols
	case FieldCycle:
		// Columns act as spacer slots before the cycle control so the
		// control can align with a specific shared table column (e.g. the
		// · provider column) instead of hugging the label.
		cols := append(append([]string(nil), ff.field.Columns...), ff.cycleDisplay())
		if ff.field.Inherited {
			if suffix := ff.inheritedSuffix(); suffix != "" {
				cols = append(cols, suffix)
			}
		}
		return cols
	case FieldText, FieldPassword:
		// Single-line editor rows join the shared compact table with one
		// value cell so their editors start at the same label→value boundary
		// as the nav/cycle rows around them (e.g. "Summarize a chat at  85").
		// Inheritance meta stays off editor rows; the editor paints the value
		// alone. The cell feeds Form.tableColumnWidths so a long value widens
		// the shared column for every row instead of clipping.
		return []string{ff.field.Value.String()}
	default:
		return nil
	}
}

// compactCellMins pads one row's cells to the form's shared column count and
// merges their widths into the form-wide minimums, mirroring what
// Form.tableColumnWidths measured for the whole form. Every compact row plans
// against the same merged widths so a column never drifts between rows.
func (ff *FormField) compactCellMins(raw []string) ([]string, []int) {
	inherited := ff.field != nil && ff.field.Inherited
	cells := padInheritedColumns(raw, inherited, max(len(ff.colWidths), len(raw)))
	colMins := append([]int(nil), ff.colWidths...)
	for len(colMins) < len(cells) {
		colMins = append(colMins, 0)
	}
	for i, text := range cells {
		colMins[i] = max(colMins[i], rendering.VisibleWidth(text))
	}
	return cells, colMins
}

// compactEditorX returns the field-relative x where a compact single-line
// editor row (text/password) must place its control so the value lands in the
// form's shared second column: exactly the first cell of the compact-table
// plan every nav/cycle row paints. It returns -1 for rows that do not
// participate (other form densities or field types, or rows too narrow to
// hold the table) so callers fall back to the label-hugging control geometry.
func (ff *FormField) compactEditorX(width int) int {
	if !ff.compact || ff.field == nil {
		return -1
	}
	if ff.field.Type != FieldText && ff.field.Type != FieldPassword {
		return -1
	}
	_, colMins := ff.compactCellMins(ff.compactColumnsRaw())
	chevronW := rendering.VisibleWidth(string(FirstRune(DefaultGlyphsFromTokens(ff.tokens).TreeCollapsed, '▸')))
	plan := planCompactTable(width, ff.labelWidth(), chevronW+TableMinGap, colMins)
	if x0 := plan.labelW + plan.gapL; x0 < width-1 {
		return x0
	}
	return -1
}

func (ff *FormField) cycleDisplay() string {
	if ff.field == nil {
		return ""
	}
	text := ff.field.Value.String()
	for _, option := range ff.field.Options {
		if option.ID == text {
			text = option.Label
			break
		}
	}
	if text == "" {
		text = ff.field.Placeholder
	}
	if text == "" {
		text = "Not set"
	}
	g := DefaultGlyphsFromTokens(ff.tokens)
	return g.CycleLeft + " " + text + " " + g.CycleRight
}

// inputWidth sizes a spacious single-line input to its content class instead
// of stretching every box across the pane: numbers and unit fields get a
// short box, other text a readable line, so adjacent inputs never fuse into
// one slab and the eye finds each value.
func (ff *FormField) inputWidth(available int) int {
	value := strings.TrimSpace(ff.field.Value.String())
	if ff.field.Unit != "" || (value != "" && isNumeric(value)) {
		return ff.unitInputWidth(available, max(12, rendering.VisibleWidth(value)+4), 3)
	}
	return min(available, 56)
}

// Reserve the suffix in the same geometry used for paint and text input.
// Below the minimum usable editor width the painter elides the unit explicitly.
func (ff *FormField) unitInputWidth(available, preferred, minimum int) int {
	if ff.field.Unit != "" {
		available = min(available, max(minimum, available-1-rendering.VisibleWidth(ff.field.Unit)))
	}
	return min(available, preferred)
}
func (ff *FormField) compactInputWidth(available int) int {
	if ff.field.Unit != "" || ff.field.Numeric {
		return ff.unitInputWidth(available, max(10, rendering.VisibleWidth(ff.field.Value.String())+2), 1)
	}
	return available
}

func isNumeric(value string) bool {
	digits := 0
	for index, r := range value {
		switch {
		case r >= '0' && r <= '9':
			digits++
		case r == '.' || (index == 0 && r == '-'):
		default:
			return false
		}
	}
	return digits > 0
}

type cycleSegment struct {
	x, w  int
	index int
}

// cycleSegments lays out every option of a segmented field inline, relative
// to the control's content x. It returns nil when the options cannot all fit,
// in which case the control falls back to the ‹ value › cycle.
func (ff *FormField) cycleSegments(width int) []cycleSegment {
	if ff.field.Style != StyleSegmented || len(ff.field.Options) < 2 {
		return nil
	}
	// Segments touch: together they read as one pill-shaped control.
	const gap = 0
	segments := make([]cycleSegment, 0, len(ff.field.Options))
	x := 0
	for index, option := range ff.field.Options {
		w := rendering.VisibleWidth(option.Label) + 2
		if index > 0 {
			x += gap
		}
		segments = append(segments, cycleSegment{x: x, w: w, index: index})
		x += w
	}
	if x > width {
		return nil
	}
	return segments
}

// cycleClickTarget resolves a pointer click on a cycle control to the option
// it selects. Segments select themselves; the ‹ half of a stepper steps back
// and the › half steps forward; a switch flips from anywhere on its row. ok
// is false for a click beside a stepper or segments (the label column or past
// the control's end): that click only focuses the row, never guessing a
// direction.
func (ff *FormField) cycleClickTarget(localX int) (int, bool) {
	n := len(ff.field.Options)
	current := ff.selectedIndex()
	next, previous := (current+1)%n, (current-1+n)%n
	width := ff.Bounds().W
	if !ff.compact {
		// A switch's whole row is its label: any click flips it.
		if ff.field.Style == StyleSwitch {
			return next, !ff.checkRow() || localX < ff.checkWidth(width)
		}
		x0, w := ff.valueX(width), ff.boxWidth(width)
		if localX < x0 || localX >= x0+w {
			return current, false
		}
		switch {
		case !ff.isStepper(width):
			for _, segment := range ff.cycleSegments(max(1, width-x0)) {
				if localX >= x0+segment.x && localX < x0+segment.x+segment.w {
					return segment.index, true
				}
			}
			return current, false
		case localX < x0+w/2:
			return max(0, current-1), true
		default:
			return min(n-1, current+1), true
		}
	}
	x0, spanW := ff.cycleSpan(width)
	if ff.field.Style == StyleSwitch || x0 < 0 {
		return next, true
	}
	g := DefaultGlyphsFromTokens(ff.tokens)
	leftW := rendering.VisibleWidth(g.CycleLeft)
	switch {
	case localX < x0 || localX >= x0+spanW:
		return current, false
	case localX < x0+leftW+1:
		return previous, true
	}
	return next, true
}

// cycleSpan returns the field-relative x and painted width of the ‹ value ›
// stepper, for both spacious and compact (table) rows; x is -1 when the row
// cannot place it.
func (ff *FormField) cycleSpan(width int) (int, int) {
	g := DefaultGlyphsFromTokens(ff.tokens)
	raw := ff.compactColumnsRaw()
	if len(raw) == 0 {
		return -1, 0
	}
	cells, colMins := ff.compactCellMins(raw)
	chevronW := rendering.VisibleWidth(string(FirstRune(g.TreeCollapsed, '▸')))
	trailerW := chevronW + TableMinGap
	plan := planCompactTable(width, ff.labelWidth(), trailerW, colMins)
	target := len(ff.field.Columns)
	sepW := rendering.VisibleWidth(TableSep)
	col := plan.labelW + plan.gapL
	for i := range cells {
		if i > 0 {
			col += sepW
		}
		if i == target {
			if i >= len(plan.colW) {
				return -1, 0
			}
			return col, min(plan.colW[i], rendering.VisibleWidth(cells[i]))
		}
		if i < len(plan.colW) {
			col += plan.colW[i]
		}
	}
	return -1, 0
}

// cycleLabel resolves the current option's display label.
func (ff *FormField) cycleLabel() string {
	value := ff.field.Value.String()
	for _, option := range ff.field.Options {
		if option.ID == value {
			return option.Label
		}
	}
	if ff.field.Placeholder != "" {
		return ff.field.Placeholder
	}
	if value == "" {
		return "Not set"
	}
	return value
}

func padInheritedColumns(cols []string, inherited bool, width int) []string {
	if len(cols) == 0 {
		return cols
	}
	if width < len(cols) {
		width = len(cols)
	}
	if inherited && len(cols) < width {
		head := append([]string(nil), cols[:len(cols)-1]...)
		for len(head) < width-1 {
			head = append(head, "")
		}
		return append(head, cols[len(cols)-1])
	}
	out := append([]string(nil), cols...)
	for len(out) < width {
		out = append(out, "")
	}
	return out
}

func (ff *FormField) inheritedSuffix() string {
	if ff.field == nil || !ff.field.Inherited {
		return ""
	}
	if ff.field.InheritedFrom != "" {
		return "inherited from " + ff.field.InheritedFrom
	}
	return "inherited"
}

// navigationGlyph is the trailing mark of a link to another page.
func (ff *FormField) navigationGlyph() string {
	g := DefaultGlyphsFromTokens(ff.tokens)
	return string(FirstRune(g.TreeCollapsed, '▸'))
}

// A stacked navigation row can show the source beside its label, leaving
// the second line for the value. Otherwise keep the source in the notes.
func (ff *FormField) stackedSource(width int) string {
	if !ff.stacked || ff.field.Type != FieldNav || !ff.field.Inherited || ff.field.InheritedFrom == "" {
		return ""
	}
	text := "From " + ff.field.InheritedFrom
	if rendering.VisibleWidth(ff.field.Label)+TableMinGap+rendering.VisibleWidth(text) > width {
		return ""
	}
	return text
}

func (ff *FormField) navDetail(width int) string {
	if ff.field == nil {
		return ""
	}
	detail := strings.TrimSpace(ff.field.Description)
	if ff.hideDescription && !ff.field.DescriptionImportant {
		detail = ""
	}
	suffix := ff.inheritedSuffix()
	if suffix == "" || ff.stackedSource(width) != "" {
		return detail
	}
	if detail == "" {
		return suffix
	}
	return detail + "  ·  " + suffix
}

func (ff *FormField) handleSelect(ctx EventContext, evt Event) EventResult {
	if evt.IsKey() {
		key := evt.Key
		if key.Code == tea.KeyEsc && ff.selectOpen {
			// Esc clears the filter first (when non-empty) so the user can
			// back out of a narrowed list without closing the dropdown. The
			// FilterField swallows Esc only when it has text; when the
			// filter is empty it returns unhandled and we close here.
			if ff.selectFilter != nil && ff.selectFilter.Value() != "" {
				before := ff.selectFilter.Value()
				result := ff.selectFilter.Handle(ctx, evt)
				if ff.selectFilter.Value() != before {
					return result
				}
			}
			return ff.cancelSelect()
		}
		if !ff.selectOpen && (ff.field.Preview || ff.field.stepped) && (key.Code == tea.KeyLeft || key.Code == tea.KeyRight) && len(ff.field.Options) > 0 {
			index := min(len(ff.field.Options)-1, ff.selectedIndex()+1)
			if key.Code == tea.KeyLeft {
				index = max(0, ff.selectedIndex()-1)
			}
			return ff.applyPreview(ff.field.Options[index].ID)
		}
		if !ff.selectOpen && (key.Code == tea.KeyEnter || key.Code == tea.KeySpace) {
			ff.selectOpen = true
			ff.selectBefore = ff.field.Value.String()
			ff.syncSelectItems(true)
			return EventResult{Handled: true, Action: &Action{ID: "form.select.open", Payload: ff.field.ID}, Invalidate: InvalidateLayout | InvalidatePaint}
		}
	}
	if evt.Kind == EventMouseClick && evt.MouseClick.Button == tea.MouseLeft && !ff.selectOpen {
		ff.selectOpen = true
		ff.selectBefore = ff.field.Value.String()
		ff.syncSelectItems(true)
		return EventResult{Handled: true, Action: &Action{ID: "form.select.open", Payload: ff.field.ID}, Invalidate: InvalidateLayout | InvalidatePaint}
	}
	if !ff.selectOpen || ff.selectList == nil {
		return EventResult{}
	}
	if evt.Kind == EventMouseMotion {
		// Hover only over visible option rows, never the label column.
		lb := ff.selectList.Bounds()
		if ctx.LocalX < lb.X || ctx.LocalX >= lb.X+lb.W || ctx.LocalY < lb.Y || ctx.LocalY >= lb.Y+lb.H {
			return EventResult{Handled: true}
		}
		return ff.selectList.Handle(ff.selectContext(ctx), evt)
	}
	if evt.Kind == EventMouseClick && evt.MouseClick.Button == tea.MouseLeft {
		switch {
		case !ff.selectPanelContains(ctx.LocalX, ctx.LocalY):
			// Outside the dropdown panel: cancel without committing and
			// swallow the click so it cannot act on anything underneath.
			return ff.cancelSelect()
		case ctx.LocalY == ff.valueRow() && !ff.overlay.Contains(ctx.LocalX, ctx.LocalY):
			// Only the uncovered control row toggles the dropdown shut.
			return ff.cancelSelect()
		case ff.selectFilter != nil && ff.filterContains(ctx.LocalX, ctx.LocalY):
			return ff.selectFilter.Handle(ff.filterContext(ctx), evt)
		default:
			lb := ff.selectList.Bounds()
			if ctx.LocalX < lb.X || ctx.LocalX >= lb.X+lb.W || ctx.LocalY < lb.Y || ctx.LocalY >= lb.Y+lb.H {
				// Panel padding below the visible rows is decorative.
				return EventResult{Handled: true}
			}
		}
	}
	if len(ff.field.Options) == 0 && !ff.field.AllowCustomValue {
		if evt.IsKey() && (evt.Key.Code == tea.KeyEnter || evt.Key.Code == tea.KeySpace) && !ff.field.Loading {
			ff.selectOpen = false
			return EventResult{Handled: true, Invalidate: InvalidateLayout | InvalidatePaint}
		}
		// Let non-key/non-mouse events (e.g. asynchronous ModelsMsg) bubble
		// through to the screen-level eventTarget so model.Update can clear
		// the Loading flag and populate options. Claiming Handled here would
		// swallow the result and leave the UI stuck on "Fetching models...".
		if !evt.IsKey() && !evt.IsMouse() {
			return EventResult{}
		}
		return EventResult{Handled: true}
	}
	// Click on the filter row places the filter's text cursor.
	if evt.Kind == EventMouseClick && ff.selectFilter != nil && ff.filterContains(ctx.LocalX, ctx.LocalY) {
		return ff.selectFilter.Handle(ff.filterContext(ctx), evt)
	}
	// Keys go to the filter first; typing narrows the list. Arrow keys,
	// Enter, and Esc-with-empty-filter fall through to the list.
	_, paste := evt.Custom.(tea.PasteMsg)
	if (evt.IsKey() || paste) && ff.selectFilter != nil {
		filterCtx := ctx
		filterCtx.Focused = true
		before := ff.selectFilter.Value()
		result := ff.selectFilter.Handle(filterCtx, evt)
		if result.Action != nil && result.Action.ID == "form.select.commit" {
			return ff.commitSelect()
		}
		if ff.selectFilter.Value() != before {
			return result
		}
		if result.Handled {
			return result
		}
	}
	result := ff.selectList.Handle(ff.selectContext(ctx), evt)
	if result.Action != nil && result.Action.ID == "form.select.commit" {
		return ff.commitSelect()
	}
	if selected, ok := ff.selectList.Selected(); ok && ff.field.Preview && evt.IsKey() {
		if id, _ := selected.Payload.(string); id != "" && id != ff.field.Value.String() {
			return ff.applyPreview(id)
		}
	}
	return result
}

// applyPreview takes a choice while the person still looks for one.
func (ff *FormField) applyPreview(id string) EventResult {
	ff.setValue(StringValue(id))
	return EventResult{Handled: true, Action: &Action{ID: "form.changed", Payload: ff.field.ID}, Invalidate: InvalidatePaint}
}

// cancelSelect closes the list without a choice. A live one takes back what the
// keys tried.
func (ff *FormField) cancelSelect() EventResult {
	ff.closeSelect()
	result := EventResult{Handled: true, Invalidate: InvalidateLayout | InvalidatePaint}
	if ff.field.Preview && ff.field.Value.String() != ff.selectBefore {
		result = ff.applyPreview(ff.selectBefore)
		result.Invalidate |= InvalidateLayout
	}
	return result
}

// commitSelect applies the list's current selection to the field value and
// returns the form.changed action result. For FieldSelect the dropdown closes
// and the filter/preview state resets; for FieldMultiSelect the dropdown stays
// open and the filter is preserved so the user can toggle multiple matching
// items without retyping the query.
func (ff *FormField) commitSelect() EventResult {
	if selected, ok := ff.selectList.Selected(); ok {
		if id, ok := selected.Payload.(string); ok {
			if ff.field.Type == FieldMultiSelect {
				values := append([]string(nil), ff.field.Value.Strings()...)
				found := -1
				for index, value := range values {
					if value == id {
						found = index
						break
					}
				}
				if found >= 0 {
					values = append(values[:found], values[found+1:]...)
				} else {
					values = append(values, id)
				}
				ff.setValue(StringsValue(values))
			} else {
				ff.setValue(StringValue(id))
			}
		}
	}
	// FieldSelect closes after commit. MultiSelect stays open with its filter
	// so several matches can be toggled in one search.
	if ff.field.Type != FieldMultiSelect {
		ff.selectOpen = false
		ff.selectQuery = ""
		if ff.selectFilter != nil {
			ff.selectFilter.SetValue("")
		}
	}
	return EventResult{Handled: true, Action: &Action{ID: "form.changed", Payload: ff.field.ID}, Invalidate: InvalidateLayout | InvalidatePaint}
}

// resetSelectPopup clears the filter query so the next open starts from a
// clean list. Called on Esc-close.
func (ff *FormField) resetSelectPopup() {
	ff.selectQuery = ""
	ff.overlay = Rect{}
	if ff.selectFilter != nil {
		ff.selectFilter.SetValue("")
	}
}

// closeSelect drops the dropdown without committing anything.
func (ff *FormField) closeSelect() {
	ff.selectOpen = false
	ff.resetSelectPopup()
}

// selectPanelContains reports whether field-local (x,y) sits inside the open
// dropdown panel: the control row plus the filter row and the visible option
// rows. Clicks outside this region must cancel, never select.
func (ff *FormField) selectPanelContains(x, y int) bool {
	if !ff.selectOpen {
		return false
	}
	if ff.overlay.Contains(x, y) {
		return true
	}
	if ff.phone || y != ff.valueRow() {
		return false
	}
	width := ff.Bounds().W
	if ff.compact {
		return x >= ff.controlX(width) && x < width
	}
	return x >= ff.valueX(width) && x < ff.valueX(width)+ff.boxWidth(width)
}

func (ff *FormField) filterContains(x, y int) bool {
	if ff.selectFilter == nil {
		return false
	}
	r := ff.selectFilter.Bounds()
	return r.Contains(x, y)
}

func (ff *FormField) filterContext(ctx EventContext) EventContext {
	if ff.selectFilter == nil {
		return ctx
	}
	r := ff.selectFilter.Bounds()
	ctx.LocalX -= r.X
	ctx.LocalY -= r.Y
	return ctx
}

func (ff *FormField) handleCycle(ctx EventContext, evt Event) EventResult {
	if evt.Kind == EventMouseClick && evt.MouseClick.Button == tea.MouseLeft && len(ff.field.Options) > 0 {
		if ff.stacked && ctx.LocalY != ff.valueRow() {
			return EventResult{Handled: true, Invalidate: InvalidatePaint}
		}
		idx, ok := ff.cycleClickTarget(ctx.LocalX)
		if !ok {
			return EventResult{Handled: true, Invalidate: InvalidatePaint}
		}
		ff.setValue(StringValue(ff.field.Options[idx].ID))
		return EventResult{
			Handled:    true,
			Action:     &Action{ID: "form.changed", Payload: ff.field.ID},
			Invalidate: InvalidatePaint,
		}
	}
	if evt.Kind != EventKey {
		return EventResult{}
	}
	key := evt.Key
	if (key.Code != tea.KeyLeft && key.Code != tea.KeyRight && key.Code != tea.KeyEnter && key.Code != tea.KeySpace) || len(ff.field.Options) == 0 {
		return EventResult{}
	}
	idx := ff.selectedIndex()
	n := len(ff.field.Options)
	switch {
	case ff.clamps() && key.Code == tea.KeyLeft:
		// A stepper is an ordered scale: its ends hold instead of wrapping.
		idx = max(0, idx-1)
	case ff.clamps() && key.Code == tea.KeyRight:
		idx = min(n-1, idx+1)
	case key.Code == tea.KeyLeft:
		idx = (idx - 1 + n) % n
	default:
		return ff.stepCycle(1)
	}
	ff.setValue(StringValue(ff.field.Options[idx].ID))
	return EventResult{
		Handled:    true,
		Action:     &Action{ID: "form.changed", Payload: ff.field.ID},
		Invalidate: InvalidatePaint,
	}
}

// stepCycle moves a cycle by delta choices and wraps at its ends.
func (ff *FormField) stepCycle(delta int) EventResult {
	n := len(ff.field.Options)
	ff.setValue(StringValue(ff.field.Options[(ff.selectedIndex()+delta+n)%n].ID))
	return EventResult{Handled: true, Action: &Action{ID: "form.changed", Payload: ff.field.ID}, Invalidate: InvalidatePaint}
}

// clamps reports whether arrow keys hold at the ends of the options: true
// for a spacious ‹ value › stepper, whose arrows read as less and more.
func (ff *FormField) clamps() bool {
	return !ff.compact && ff.isStepper(ff.Bounds().W)
}

func (ff *FormField) handleToggle(ctx EventContext, evt Event) EventResult {
	if evt.Kind == EventMouseClick && evt.MouseClick.Button == tea.MouseLeft {
		if ff.checkRow() && ctx.LocalX >= ff.checkWidth(ff.Bounds().W) {
			return EventResult{Handled: true, Invalidate: InvalidatePaint} // the empty space only takes the focus
		}
		ff.setValue(BoolValue(!ff.field.Value.Bool()))
		return EventResult{Handled: true, Invalidate: InvalidatePaint}
	}
	if evt.Kind != EventKey || (evt.Key.Code != tea.KeyEnter && evt.Key.Code != tea.KeySpace) {
		return EventResult{}
	}
	ff.setValue(BoolValue(!ff.field.Value.Bool()))
	return EventResult{Handled: true, Invalidate: InvalidatePaint}
}

func (ff *FormField) setValue(value FieldValue) {
	if ff.model != nil {
		ff.model.SetValue(ff.field.ID, value)
		return
	}
	ff.field.Value = value
	ff.field.Dirty = !ff.field.Value.Equal(ff.field.Initial)
	ff.field.Validate()
}

func (ff *FormField) selectedIndex() int {
	for i, option := range ff.field.Options {
		if option.ID == ff.field.Value.String() {
			return i
		}
	}
	return 0
}

func (ff *FormField) syncSelectItems(preserveCursor bool) {
	if ff.selectList == nil {
		return
	}
	// The field says what to type here. Its value, or what it inherits,
	// stands in the control above.
	placeholder := "Search"
	switch {
	case ff.field.FilterPlaceholder != "":
		placeholder = ff.field.FilterPlaceholder
	case ff.field.AllowCustomValue && ff.selectList.ModelRows():
		placeholder = "Search, or enter a model ID"
	case ff.field.AllowCustomValue && ff.field.Type == FieldMultiSelect:
		placeholder = "Search, or enter an ID"
	case ff.field.AllowCustomValue:
		placeholder = "Search, or enter a value"
	}
	ff.selectFilter.SetPlaceholder(placeholder)
	selectedID := ""
	if selected, ok := ff.selectList.Selected(); ok && selected.Selectable() {
		selectedID = selected.ID
	} else if ff.selectQuery == "" && ff.field.Type != FieldMultiSelect {
		// A loading/empty placeholder is not a user cursor choice. Anchor the
		// first real response to the selected value, even if it is not row zero.
		selectedID = ff.field.Value.String()
	}
	options := ff.filteredOptions()
	// Compare the published choices before allocating the list and boxing
	// every ID. Forms sync their fields even on a single cursor movement.
	if !ff.sameFormOptions(options) {
		ff.optionWidth = 0
		items := make([]ListItem, len(options))
		for i, option := range options {
			items[i] = option.ListItem()
			items[i].Icon, items[i].Active, items[i].Trailing = ff.choiceMarks(option.ID)
		}
		ff.selectList.SetItems(items)
		for index, item := range items {
			if item.ID == selectedID {
				ff.selectList.SelectIndex(index)
				break
			}
		}
	}
	// Opening and filtering a select must retain its list cursor. Re-anchoring
	// to the persisted field value here would make every filter keystroke jump
	// back to that value and can visually imply an uncommitted selection.
	if ff.field.Type != FieldMultiSelect && !preserveCursor {
		ff.selectList.SelectIndex(ff.selectedIndex())
	}
}

// filteredOptions returns the field's select options narrowed by the active
// filter query. Matching is a case-insensitive substring test against each
// option's ID, Label, and Detail so models can be found by API ID, vendor
// name, or context-window hint.
func (ff *FormField) filteredOptions() []FormOption {
	typed := strings.TrimSpace(ff.selectQuery)
	q := strings.ToLower(typed)
	if q == "" {
		return ff.field.Options
	}
	out := make([]FormOption, 0, len(ff.field.Options))
	offerTyped := ff.field.AllowCustomValue && !strings.ContainsAny(typed, "\r\n")
	for _, o := range ff.field.Options {
		if o.ID == typed {
			offerTyped = false
		}
		if strings.Contains(strings.ToLower(o.ID), q) ||
			strings.Contains(strings.ToLower(o.Label), q) ||
			strings.Contains(strings.ToLower(o.Detail), q) {
			out = append(out, o)
		}
	}
	if offerTyped {
		out = append(out, FormOption{ID: typed, Label: "Use " + typed})
	}
	return out
}

// applySelectFilter is the OnChanged callback for the dropdown's filter field.
// It records the query and re-syncs the list without changing the field value.
func (ff *FormField) applySelectFilter(query string) {
	ff.selectQuery = query
	ff.syncSelectItems(true)
}

func (ff *FormField) selectIcon(id string) string {
	if ff.field.Type != FieldMultiSelect {
		return ""
	}
	return checkboxMark(ff.tokens, slices.Contains(ff.field.Value.Strings(), id), false)
}

// choiceMarks lets a refresh compare the visible marks without creating
// another list item and boxing its ID as a payload.
func (ff *FormField) choiceMarks(id string) (icon string, active bool, trailing RowBadges) {
	if !ff.phone {
		return ff.selectIcon(id), false, RowBadges{}
	}
	if ff.field.Type == FieldMultiSelect {
		active = slices.Contains(ff.field.Value.Strings(), id)
	} else {
		active = id == ff.field.Value.String()
	}
	if active {
		trailing[0] = CheckIcon.ForFont(ff.tokens != nil && ff.tokens.NerdFont())
	}
	return "", active, trailing
}

func (ff *FormField) sameFormOptions(next []FormOption) bool {
	current := ff.selectList.Items()
	if len(current) != len(next) {
		return false
	}
	for i, option := range next {
		item := &current[i]
		if item.ID != option.ID || item.Label != option.Label || item.Detail != option.Detail || item.CompactDetail != option.CompactDetail || item.Disabled != option.Disabled {
			return false
		}
		icon, active, trailing := ff.choiceMarks(option.ID)
		if item.Icon != icon || item.Active != active || item.Trailing != trailing {
			return false
		}
		// An equivalent catalog refresh must not reset the scroll position.
		a, b := item.model, option.model
		if a != b && (a == nil || b == nil || *a.columns != *b.columns) {
			return false
		}
	}
	return true
}

func (ff *FormField) controlContext(ctx EventContext) EventContext {
	var r Rect
	switch {
	case ff.control != nil:
		r = ff.control.Bounds()
	case ff.area != nil:
		r = ff.area.Bounds()
	default:
		return ctx
	}
	ctx.LocalX -= r.X
	ctx.LocalY -= r.Y
	if ff.phone {
		// The label and the box around the text belong to the text.
		ctx.LocalX = min(max(0, ctx.LocalX), max(0, r.W-1))
		ctx.LocalY = min(max(0, ctx.LocalY), max(0, r.H-1))
	}
	return ctx
}

func (ff *FormField) selectContext(ctx EventContext) EventContext {
	r := ff.selectList.Bounds()
	ctx.LocalX -= r.X
	ctx.LocalY -= r.Y
	return ctx
}
