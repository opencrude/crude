package ui

import (
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
)

// A phone form is a list of native settings rows (LayoutContext.Phone):
//
//   - a yes/no setting is a row with its switch at the end;
//   - a choice is a row with its value and a chevron; a tap opens the choices
//     as a card over the form;
//   - a destination is a row with its summary and a chevron;
//   - text is a rounded field below its label;
//   - a command is a touch button, and a topic is a quiet title.
//
// The whole row is the target. The fields, their values and their actions are
// the ones a desktop form uses; only the geometry and the paint differ.

// phoneShape places the parts of one field, local to the field.
type phoneShape struct {
	h     int  // the rows of the whole field
	label Rect // the line of the label
	value Rect // a value beside the label, or on the line below it
	box   Rect // a text box, an editor, a table or a button
	meter Rect
	notes int // the first line of the notes
}

const (
	// phoneValueGap separates a label from the value beside it.
	phoneValueGap = 3
	// phoneBoxPad is the space between a text box's edge and its text.
	phoneBoxPad = 2
	// phoneChevronW is a trailing chevron and the space before it.
	phoneChevronW = 2
	// phoneSearchFrom is how many choices a card shows without a search bar.
	phoneSearchFrom = 9
	// phoneCardRows is the least height that a card of choices needs. A
	// shorter form steps to the next choice instead.
	phoneCardRows = 4 + 2*PhoneTargetRows
)

// phoneSwitch reports a field that a phone shows as a switch.
func (ff *FormField) phoneSwitch() bool {
	switch ff.field.Type {
	case FieldToggle, FieldCheckbox:
		return true
	case FieldCycle:
		return ff.field.Style == StyleSwitch && len(ff.field.Options) == 2
	}
	return false
}

// phoneSwitchOn reads the switch. The first option of a two-way choice is
// its on state (BoolFieldState, ToggleFieldState).
func (ff *FormField) phoneSwitchOn() bool {
	if ff.field.Type == FieldCycle {
		return ff.selectedIndex() == 0
	}
	return ff.field.Value.Bool()
}

// phoneChooses reports a field whose choices open as a card.
func (ff *FormField) phoneChooses() bool {
	switch ff.field.Type {
	case FieldSelect, FieldMultiSelect:
		return true
	case FieldCycle:
		return !ff.phoneSwitch() && len(ff.field.Options) > 0
	}
	return false
}

// phoneBoxed reports text that is edited in a box below its label.
func (ff *FormField) phoneBoxed() bool {
	switch ff.field.Type {
	case FieldText, FieldPassword:
		return ff.control != nil && !ff.field.ReadOnly
	case FieldTextArea:
		return !ff.field.ReadOnly || !ff.field.FitValue
	case FieldKeyValues:
		return true
	}
	return false
}

// phoneValue is the text at the end of a row.
func (ff *FormField) phoneValue() string {
	switch ff.field.Type {
	case FieldNav:
		return ff.navigationSummary()
	case FieldCycle:
		return ff.cycleLabel()
	case FieldSelect, FieldMultiSelect:
		if text := ff.selectionText(); text != "" {
			return text
		}
		if ff.field.Loading {
			return mapNonEmpty(ff.field.LoadMessage, "Loading…")
		}
		return mapNonEmpty(ff.field.Placeholder, "Not set")
	case FieldText, FieldPassword:
		return ff.field.Value.String()
	}
	return ""
}

// phoneChevron is the mark at the end of a row that leads somewhere: into
// another page, or to its choices.
func (ff *FormField) phoneChevron() string {
	if ff.field.Disabled || ff.field.ReadOnly {
		return ""
	}
	if ff.phoneChooses() {
		return DropdownChevron(ff.tokens)
	}
	if ff.field.Type == FieldNav && !ff.field.IsSection() {
		return LinkChevron(ff.tokens)
	}
	return ""
}

func (ff *FormField) phoneLabel() string {
	label := ff.field.Label
	if label == "" {
		return ""
	}
	if ff.field.Required {
		label += " *"
	}
	if ff.field.Dirty && !ff.hideModified {
		label += " " + DefaultGlyphsFromTokens(ff.tokens).Modified
	}
	return label
}

// phoneShapeAt lays one field out at width. Every field starts with a blank
// row, so all texts of a page are evenly spaced.
func (ff *FormField) phoneShapeAt(width, viewport int) phoneShape {
	line := Rect{Y: 1, W: width, H: 1}
	notes := func(room int) int { return ff.notes(room, nil) }
	switch {
	case ff.field.Type == FieldSpacer:
		return phoneShape{}
	case ff.field.Type == FieldQR:
		return phoneShape{h: ff.qrRows(width, viewport)}
	case ff.field.Type == FieldSeparator && strings.TrimSpace(ff.field.Label) == "":
		return phoneShape{h: 1}
	case ff.field.Type == FieldSeparator:
		return phoneShape{h: 2, label: line, notes: 2}
	case ff.field.IsSection():
		return phoneShape{h: 3 + notes(width), label: line, notes: 2}
	case ff.field.Type == FieldAction:
		button := Rect{Y: 1, W: min(width, TouchButtonWidth(ff.field.Label)), H: PhoneTargetRows}
		return phoneShape{h: 1 + PhoneTargetRows + notes(width), box: button, notes: 1 + PhoneTargetRows}
	case ff.phoneNumber(width):
		// A number is a small box at the end of its row.
		boxW := ff.phoneNumberW()
		s := phoneShape{label: line, box: Rect{X: width - boxW, W: boxW, H: PhoneTargetRows}, notes: PhoneTargetRows}
		s.label.W = max(0, s.box.X-phoneValueGap)
		s.h = s.notes + notes(width) + 1
		return s
	case ff.phoneBoxed():
		s := phoneShape{label: line}
		top := 2
		if ff.field.Label == "" {
			s.label, top = Rect{}, 1
		}
		rows := PhoneTargetRows
		switch ff.field.Type {
		case FieldTextArea:
			rows = ff.areaRows() + 2
		case FieldKeyValues:
			rows = ff.keyValuesHeight()
		}
		s.box = Rect{Y: top, W: width, H: rows}
		s.notes = top + rows
		s.h = s.notes + notes(width) + 1
		return s
	case ff.field.Type == FieldTextArea:
		return ff.phoneReader(width, line)
	case ff.phoneSwitch():
		s := phoneShape{label: line, notes: 2, value: Rect{X: max(0, width-PhoneSwitchCols), Y: 1, W: min(width, PhoneSwitchCols), H: 1}}
		s.label.W = max(0, width-PhoneSwitchCols-phoneValueGap)
		s.h = 3 + notes(s.label.W)
		return s
	}
	// A row: the value ends the label's line, or takes the line below.
	s := phoneShape{label: line, notes: 2}
	end := width
	if ff.phoneChevron() != "" {
		end -= phoneChevronW
	}
	s.label.W = end
	if w := rendering.VisibleWidth(ff.phoneValue()); w > 0 {
		labelW := rendering.VisibleWidth(ff.phoneLabel())
		if labelW == 0 || labelW+phoneValueGap+w <= end {
			s.value = Rect{X: max(0, end-w), Y: 1, W: min(w, end), H: 1}
			s.label.W = max(0, s.value.X-phoneValueGap)
		} else {
			s.value = Rect{Y: 2, W: width, H: 1}
			s.notes = 3
		}
	}
	s.h = s.notes + 1 + notes(width)
	return s
}

// phoneNumber reports a short number whose box fits beside its label.
func (ff *FormField) phoneNumber(width int) bool {
	return ff.field.Type == FieldText && ff.phoneBoxed() && ff.field.Label != "" && (ff.field.Unit != "" || ff.field.Numeric) &&
		rendering.VisibleWidth(ff.phoneLabel())+phoneValueGap+ff.phoneNumberW() <= width
}

// phoneNumberW is the width of a number's box: room for the digits, the caret
// and the unit, or for the words of an empty box.
func (ff *FormField) phoneNumberW() int {
	text := ff.field.Value.String()
	w := 2*phoneBoxPad + max(4, rendering.VisibleWidth(text)+1)
	if text == "" {
		w = max(w, 2*phoneBoxPad+rendering.VisibleWidth(ff.field.Placeholder))
	}
	if ff.unitShown() {
		w += 1 + rendering.VisibleWidth(ff.field.Unit)
	}
	return w
}

// phoneReader places a read-only value that wraps, such as plan usage: the
// label, its meter and the text below.
func (ff *FormField) phoneReader(width int, line Rect) phoneShape {
	s := phoneShape{label: line}
	y := 2
	if ff.field.Label == "" {
		s.label, y = Rect{}, 1
	}
	if ff.meter != nil {
		s.meter = Rect{Y: y, W: width, H: 1}
		y++
	}
	s.value = Rect{Y: y, W: width, H: max(1, ff.area.VisualLineCount(max(1, width)))}
	s.notes = y + s.value.H
	s.h = s.notes + 1 + ff.notes(width, nil)
	return s
}

// layoutPhone places the field's own editors.
func (ff *FormField) layoutPhone(ctx LayoutContext, r Rect) {
	s := ff.phoneShapeAt(r.W, r.H)
	inner := Rect{X: s.box.X + phoneBoxPad, Y: s.box.Y + 1, W: max(1, s.box.W-2*phoneBoxPad), H: max(1, s.box.H-2)}
	switch {
	case ff.control != nil && ff.phoneBoxed():
		if ff.unitShown() {
			inner.W = max(1, inner.W-rendering.VisibleWidth(ff.field.Unit)-1)
		}
		ff.control.Layout(ctx, inner)
	case ff.control != nil:
		ff.control.Layout(ctx, s.value)
	case ff.area != nil && ff.phoneBoxed():
		ff.area.Layout(ctx, inner)
	case ff.area != nil:
		ff.area.Layout(ctx, s.value)
	case ff.grid != nil:
		ff.grid.Layout(ctx, s.box)
	}
	if ff.meter != nil {
		ff.meter.Layout(ctx, s.meter)
	}
	if ff.phoneChooses() {
		ff.ensureChoices()
	}
}

// ensureChoices gives a stepper the list that a select already has.
func (ff *FormField) ensureChoices() {
	if ff.selectList == nil {
		ff.newChoices()
	}
}

// paintPhone paints the field on bg, which the caller filled.
func (ff *FormField) paintPhone(buf *surface.CellBuffer, originX, originY int, ctx PaintContext, bg cell.Color) {
	r := ff.Bounds()
	x, y := originX+r.X, originY+r.Y
	s := ff.phoneShapeAt(r.W, r.H)
	fg, muted := ff.tokensColor(ColorFg, cell.NoColor), ff.tokensColor(ColorMuted, cell.NoColor)
	ink, attr := fg, cell.Attrs(0)
	switch {
	case ff.field.Type == FieldSeparator, ff.field.IsSection() && ff.field.Expanded:
		ink, attr = muted, cell.AttrBold
	case ff.field.IsSection():
		attr = cell.AttrBold
	case ff.field.Disabled:
		ink = muted
	case ff.phoneBoxed() && s.box.Y > 0, ff.area != nil && ff.meter == nil && s.value.Y > s.label.Y:
		ink = muted // the text below is the content
	}
	labelW := s.label.W
	if ff.field.IsSection() {
		labelW -= phoneChevronW
		buf.WriteString(x+r.W-1, y+s.label.Y, AccordionChevron(ff.tokens, ff.field.Expanded), muted, bg, 0)
	}
	if s.label.H > 0 {
		buf.WriteString(x, y+s.label.Y, rendering.TruncateVisual(ff.phoneLabel(), max(0, labelW), "…"), ink, bg, attr)
	}
	switch {
	case ff.field.Type == FieldAction:
		ff.paintPhoneAction(buf, x, y, s.box, bg)
	case ff.phoneBoxed():
		ff.paintPhoneBox(buf, x, y, s.box, ctx, muted, bg)
	case ff.phoneSwitch():
		PaintTouchSwitch(buf, x+s.value.X, y+s.value.Y, ff.phoneSwitchOn(), false, ff.field.Disabled || ff.field.ReadOnly, ff.tokens, bg)
	case ff.area != nil:
		ff.area.SetBackgroundColor(bg)
		ff.area.Paint(buf, x, y, ctx)
		if ff.meter != nil {
			ff.meter.Paint(buf, x, y, ctx)
		}
		if ff.field.Loading {
			buf.WriteString(x+r.W-1, y+s.label.Y, ActivityDot(ctx.Frame), ff.tokensColor(ColorAccent, fg), bg, 0)
		}
	case ff.field.ReadOnly && isHexColor(ff.field.Value.String()):
		ff.paintColorValue(buf, x+s.value.X, y+s.value.Y, s.value.W, fg, muted, bg)
	case ff.control != nil:
		ff.control.SetBackgroundColor(bg)
		ff.control.Paint(buf, x, y, ctx)
	case !s.value.Empty():
		buf.WriteString(x+s.value.X, y+s.value.Y, rendering.TruncateMiddleVisual(ff.phoneValue(), s.value.W, "…"), muted, bg, 0)
	}
	if mark := ff.phoneChevron(); mark != "" {
		buf.WriteString(x+r.W-1, y+s.label.Y, mark, muted, bg, 0)
	}
	below := s.label.H > 0 && (s.value.H == 1 || ff.area != nil && s.value.H > 0) && s.value.Y == s.label.Y+s.label.H
	if below { // the value is too long to stand beside its label
		ff.tokens.OffsetLine(buf, x, y+s.label.Y, x+r.W, LeadTitle)
		for i := range min(s.value.H, r.H-s.value.Y) {
			ff.tokens.OffsetLine(buf, x+s.value.X, y+s.value.Y+i, x+r.W, LeadNote)
		}
	}
	room := r.W
	if ff.phoneSwitch() {
		room = s.label.W
	}
	// The notes follow the label, or the value that stands below it.
	explained := s.label.H > 0 && (s.notes == s.label.Y+s.label.H || below && s.notes == s.value.Y+s.value.H)
	ff.notes(room, func(i int, text string, role SemanticColor) {
		if s.notes+i >= r.H {
			return
		}
		buf.WriteString(x, y+s.notes+i, text, ff.tokensColor(role, muted), bg, 0)
		if explained {
			ff.tokens.OffsetLine(buf, x, y+s.label.Y, x+r.W, LeadTitle)
			ff.tokens.OffsetLine(buf, x, y+s.notes+i, x+r.W, LeadNote)
		}
	})
}

// paintPhoneAction draws a command between the fields. It stays quiet: the
// accent belongs to the button that ends the form.
func (ff *FormField) paintPhoneAction(buf *surface.CellBuffer, x, y int, box Rect, bg cell.Color) {
	fill, ink, attr := ff.tokensColor(ColorPopupSubtleBg, bg), ff.tokensColor(ColorFg, cell.NoColor), cell.Attrs(0)
	switch {
	case ff.field.Disabled || ff.field.ReadOnly:
		fill, ink = ff.tokensColor(ColorPopupBg, bg), ff.tokensColor(ColorMuted, ink)
	case ff.field.Variant == VariantDanger:
		ink, attr = ff.tokensColor(ColorError, ink), cell.AttrBold
	}
	PaintTouchControl(buf, x, y, box, ff.field.Label, fill, ink, bg, attr, ff.tokens)
}

func (ff *FormField) paintPhoneBox(buf *surface.CellBuffer, x, y int, box Rect, ctx PaintContext, muted, bg cell.Color) {
	fill := bg
	if ff.tokens != nil {
		fill = FilterSurface(ff.tokens)
	}
	if ff.grid != nil {
		ff.grid.SetFill(fill)
		ff.grid.Paint(buf, x, y, ctx)
		return
	}
	PaintRoundedRect(buf, x, y, box, fill, bg, ff.tokens)
	if ff.area != nil {
		ff.area.SetBackgroundColor(fill)
		ff.area.Paint(buf, x, y, ctx)
		return
	}
	ff.control.SetBackgroundColor(fill)
	ff.control.Paint(buf, x, y, ctx)
	if ff.unitShown() {
		buf.WriteString(x+box.X+box.W-phoneBoxPad-rendering.VisibleWidth(ff.field.Unit), y+box.Y+1, ff.field.Unit, muted, fill, 0)
	}
}

// phoneActionHit reports a press on the button of an action field.
func (ff *FormField) phoneActionHit(x, y int) bool {
	r := ff.Bounds()
	return !ff.field.ReadOnly && ff.phoneShapeAt(r.W, r.H).box.Contains(x, y)
}

// layoutPhoneCard places the open choices as a card at the bottom of the
// form-local rows [top, bottom): the title and its explanation, a search bar
// for a long list, then the choices as touch rows.
func (ff *FormField) layoutPhoneCard(ctx LayoutContext, top, bottom int) {
	r := ff.Bounds()
	innerW := max(1, r.W-2)
	head := 2 + len(ff.phoneCardText(r.W))
	modelWidth := ModelPickerWidth(ff.field.Options, ff.tokens)
	filter := Rect{}
	if ff.phoneCardSearches() {
		filter = Rect{X: phoneBoxPad, Y: head + 1, W: max(1, r.W-2*phoneBoxPad), H: PhoneTargetRows}
		head += 1 + PhoneTargetRows
	}
	room := max(1, bottom-top-head-1)
	ff.selectList.SetDefaultRowBackground(ColorPopupBg)
	// The list learns the pointer before it is asked for its row height.
	ff.selectList.Layout(ctx, Rect{X: 1, W: innerW, H: room})
	stride, header := ff.selectList.stride(), false
	if modelWidth > 0 {
		stride, header = ff.selectList.ModelRowLayout(innerW, room, true)
	}
	if header {
		head++
	}
	// A multi-select stays open after a tap. Leave a strip of the shaded
	// form above the card so that another tap can always dismiss it.
	capacity := max(1, (bottom-top-head-1)/stride)
	if ff.field.Type == FieldMultiSelect {
		capacity = max(1, (bottom-top-head-2)/stride)
	}
	rows := min(max(1, len(ff.selectList.Items())), capacity) * stride
	// Typing narrows the list. The card keeps its place, so the search bar
	// never moves under the finger.
	full := min(max(1, len(ff.field.Options), len(ff.selectList.Items())), capacity) * stride
	ff.overlay = Rect{Y: bottom - head - full - 1 - r.Y, W: r.W, H: head + full + 1}
	if !filter.Empty() {
		filter.Y += ff.overlay.Y
	}
	ff.selectFilter.Layout(ctx, filter)
	previous := ff.selectList.Scroll().Viewport()
	ff.selectList.SetInset(0)
	ff.selectList.Layout(ctx, Rect{X: 1, Y: ff.overlay.Y + head, W: innerW, H: rows})
	if previous != ff.selectList.Scroll().Viewport() {
		ff.selectList.ensureVisible(ff.selectList.SelectedIndex())
	}
}

// phoneCardText is the explanation under the card's title.
func (ff *FormField) phoneCardText(width int) []string {
	text := strings.TrimSpace(ff.field.Description)
	if text == "" {
		return nil
	}
	lines := rendering.WrapText(text, max(1, width-2*phoneBoxPad))
	// Keep a complete touch target and room to tap outside to dismiss. Do
	// not paint the top half of an explanation when the keyboard reduces space.
	minimum := 2 + PhoneNotedRows + 1 + 1
	if ff.phoneCardSearches() {
		minimum += 1 + PhoneTargetRows
	}
	if ff.phoneRoom < minimum+len(lines) {
		return nil
	}
	return lines[:min(len(lines), 4)]
}

func (ff *FormField) phoneCardSearches() bool {
	return ff.field.AllowCustomValue || len(ff.field.Options) >= phoneSearchFrom
}

// paintPhoneCard paints the open choices over a dimmed form.
func (ff *FormField) paintPhoneCard(buf *surface.CellBuffer, originX, originY int, ctx PaintContext, form Rect) {
	r := ff.Bounds()
	x, y := originX+r.X, originY+r.Y
	page := ff.surfaceBg()
	scrim := surface.NewCellBuffer(form.W, form.H)
	scrim.Fill(cell.BlankCell(page))
	surface.Shade(buf, originX, originY, scrim, phoneCardScrim)
	card := ff.overlay
	fill, fg, muted := ff.tokensColor(ColorPopupBg, page), ff.tokensColor(ColorFg, cell.NoColor), ff.tokensColor(ColorMuted, cell.NoColor)
	PaintRoundedRect(buf, x, y, card, fill, page, ff.tokens)
	line := y + card.Y + 1
	buf.WriteString(x+phoneBoxPad, line, rendering.TruncateVisual(ff.field.Label, max(0, card.W-2*phoneBoxPad), "…"), fg, fill, cell.AttrBold)
	for i, text := range ff.phoneCardText(card.W) {
		buf.WriteString(x+phoneBoxPad, line+1+i, text, muted, fill, 0)
		ff.tokens.OffsetLine(buf, x+phoneBoxPad, line, x+card.W, LeadTitle)
		ff.tokens.OffsetLine(buf, x+phoneBoxPad, line+1+i, x+card.W, LeadNote)
	}
	if ff.phoneCardSearches() {
		ff.selectFilter.Paint(buf, x, y, ctx)
	}
	list := ff.selectList.Bounds()
	if len(ff.selectList.Items()) == 0 {
		message := "No matches"
		if len(ff.field.Options) == 0 {
			message = "No choices"
			if ff.field.Loading {
				message = mapNonEmpty(ff.field.LoadMessage, "Loading…")
			}
		}
		buf.WriteString(x+phoneBoxPad, y+list.Y+1, message, muted, fill, 0)
		return
	}
	ff.selectList.PaintModelHeader(buf, x+list.X, y+list.Y-1)
	ff.selectList.Paint(buf, x, y, ctx)
	if scroll := ff.selectList.Scroll(); scroll.MaxOffset() > 0 {
		for row := range list.H {
			buf.Set(x+card.W-1, y+list.Y+row, PhoneScrollbarCell(scroll, list.H, row, ff.tokens, fill))
		}
	}
}

// phoneCardScrim is how much the form darkens behind an open card.
const phoneCardScrim = 0.55

// handlePhone handles what a finger does differently from a mouse. It
// reports false for everything the field handles as on a desktop.
func (ff *FormField) handlePhone(ctx EventContext, evt Event) (EventResult, bool) {
	press := evt.Kind == EventMouseClick && evt.MouseClick.Button == tea.MouseLeft
	switch {
	case ff.phoneChooses():
		if ff.field.Type == FieldCycle && !ff.selectOpen {
			switch {
			case evt.IsKey() && (evt.Key.Code == tea.KeyLeft || evt.Key.Code == tea.KeyRight):
				return EventResult{}, false
			case press && ff.phoneRoom < phoneCardRows:
				return ff.stepCycle(1), true
			}
		}
		ff.ensureChoices()
		if press && !ff.selectOpen {
			ff.typing = false
		} else if press && ff.phoneCardSearches() && ff.filterContains(ctx.LocalX, ctx.LocalY) {
			ff.typing = true // the search bar asks for the keyboard
		}
		return ff.handleSelect(ctx, evt), true
	case ff.field.Type == FieldAction && press:
		if !ff.phoneActionHit(ctx.LocalX, ctx.LocalY) {
			return EventResult{Handled: true}, true
		}
		return EventResult{Handled: true, Action: &Action{ID: ff.field.Target, Payload: ff.field.ID}, Invalidate: InvalidateFocus | InvalidatePaint}, true
	}
	return EventResult{}, false
}
