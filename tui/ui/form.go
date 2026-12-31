package ui

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
)

// formPlace is where a person read the form before the window changed its size.
// The same size shows the same rows again, unless the person moved meanwhile.
type formPlace struct {
	width, height, offset int
	focused, now          int // the field and the row that the last size left
}

// Form is a retained shared-form component. It owns field traversal, select
// expansion, and form-local focus while screens translate its emitted actions.
type Form struct {
	Base
	model            *FormModel
	title            string
	breadcrumb       *Breadcrumbs
	breadcrumbActive bool
	detail           string
	tokens           *TokenSet
	fields           []*FormField
	focused          int
	focusReveal      bool
	place            formPlace
	hovered          int
	fieldGap         int
	scroll           *ScrollModel
	arrowExits       bool
	compact          bool
	hideDescriptions bool
	hideModified     bool
	stackBelow       int
	spaced           bool // SetSpaced
	fillWidth        bool
	surfaceRole      SemanticColor
	surfaceSet       bool
	ruleFullBleed    bool
	ruleBleedX       int
	ruleBleedW       int
	pointerField     int
	pointerHeader    bool // pointer disclosure does not acquire keyboard ink
	chordActions     map[string]string
	overlayAbove     int
	overlayBelow     int
	reading          *FormField
	boxes            []Rect // RoundBoxes
	// ctx is the host's last layout context: a layout that the form starts
	// itself, after a scroll or an edit, keeps the same viewer.
	ctx LayoutContext
}

// SetOverlayRoom lets an open dropdown paint into rows the parent owns above
// and below the form, parent-supplied at layout time like SetRuleBleed. A
// short dialog form (Save File) can then open its choice list over the
// content above it instead of clipping it to the form's own rows. While a
// dropdown is open the form also takes pointer input over that room, so a
// click elsewhere closes the dropdown first, as everywhere else.
func (f *Form) SetOverlayRoom(above, below int) {
	f.overlayAbove, f.overlayBelow = max(0, above), max(0, below)
}

// PointerHitBounds extends pointer ownership over the overlay room only
// while a dropdown is open (PointerHitBoundsProvider).
func (f *Form) PointerHitBounds(screen Rect) Rect {
	if f.overlayAbove == 0 && f.overlayBelow == 0 || !f.selectOpen() {
		return screen
	}
	return Rect{X: screen.X, Y: screen.Y - f.overlayAbove, W: screen.W, H: screen.H + f.overlayAbove + f.overlayBelow}
}

func (f *Form) selectOpen() bool {
	for _, field := range f.fields {
		if field.SelectOpen() {
			return true
		}
	}
	return false
}

// SetChordAction makes a key chord, for example "ctrl+s", emit action from any
// field before the field sees it. Text fields otherwise consume Ctrl chords.
func (f *Form) SetChordAction(chord, action string) {
	if f.chordActions == nil {
		f.chordActions = map[string]string{}
	}
	f.chordActions[chord] = action
}

func NewForm(id ComponentID, model *FormModel, title, detail string, tokens *TokenSet) *Form {
	return newForm(id, model, title, detail, tokens, false)
}

func newForm(id ComponentID, model *FormModel, title, detail string, tokens *TokenSet, compact bool) *Form {
	f := &Form{Base: NewBase(id), model: model, title: title, detail: detail, tokens: tokens, compact: compact, focused: -1, hovered: -1, pointerField: -1, scroll: NewScrollModel()}
	f.rebuild()
	return f
}

// NewDockedForm builds a form that shares the chat/shell surface color.
// Use this for PanelDeck content. Floating windows keep NewForm (popup fill).
func NewDockedForm(id ComponentID, model *FormModel, title, detail string, tokens *TokenSet) *Form {
	f := newForm(id, model, title, detail, tokens, true)
	f.SetSurfaceBackground(ColorBg)
	f.SetCompact(true)
	f.SetArrowExitsForm(true)
	f.SetRuleFullBleed(true)
	return f
}

// SetRuleFullBleed configures whether the form's separator rules (header
// rule and FieldSeparator rows) may expand beyond the form's content width
// when the parent supplies a wider bleed row. Docked forms opt in so their
// rules span the whole deck row edge to edge while fields stay in the
// padded column; floating settings keep rules bounded to the popup.
// Per-separator control stays with the form; the parent only supplies the
// row geometry.
func (f *Form) SetRuleFullBleed(v bool) { f.ruleFullBleed = v }

// SetRuleBleed is called by the parent (PanelDeck) at layout time with the
// deck row geometry a full-bleed rule may span: offsetX columns left of the
// form's own origin, width the total row width. Width 0 keeps rules bounded
// to the form's own width.
func (f *Form) SetRuleBleed(offsetX, width int) { f.ruleBleedX, f.ruleBleedW = offsetX, width }

// ruleSpan resolves where separator rules paint relative to the form
// origin: their own column unless full-bleed rules are enabled and the
// parent published a wider row (the usual case for a padded deck).
func (f *Form) ruleSpan(contentW int) (x, w int) {
	if f.ruleFullBleed && f.ruleBleedW-f.ruleBleedX > contentW {
		return -f.ruleBleedX, f.ruleBleedW
	}
	return 0, contentW
}

// SetCompact enables the lean docked-form density: title+rule header, no
// inter-field gap, and single-line fields. Descriptions stay on the field
// for hints; they do not grow the dock. Floating settings keep the spacious
// default.
func (f *Form) SetCompact(v bool) {
	if f.compact != v && !f.Bounds().Empty() {
		f.focusReveal = true
	}
	f.compact = v
	if v {
		f.fieldGap = 0
	}
	for _, field := range f.fields {
		field.SetCompact(v)
	}
}

// SetFillWidth lets text and multi-line text boxes use the whole value
// column instead of the settings reading measure. Use it for document-like
// editors (a memory record) where the text is the content, not a setting.
func (f *Form) SetFillWidth(v bool) {
	f.fillWidth = v
	for _, field := range f.fields {
		field.SetFillWidth(v)
	}
}

// SetHideDescriptions omits cramped explanatory rows while retaining field
// content, validation, textarea height, and semantic help for keyboard users.
func (f *Form) SetHideDescriptions(v bool) {
	if f.hideDescriptions == v {
		return
	}
	f.hideDescriptions = v
	for _, field := range f.fields {
		field.SetHideDescription(v)
	}
}

// SetHideModified omits the changed-value mark after labels. Forms whose
// values save on their own (Settings pages) have no unsaved state to mark.
func (f *Form) SetHideModified(v bool) {
	f.hideModified = v
	for _, field := range f.fields {
		field.hideModified = v
	}
}

// SetSurfaceBackground selects the form fill role. Shell pages and docked
// session panels use ColorBg; dialogs keep ColorPopupBg.
func (f *Form) SetSurfaceBackground(role SemanticColor) {
	f.surfaceRole = role
	f.surfaceSet = true
	for _, field := range f.fields {
		field.SetSurfaceBackground(role)
	}
}

func (f *Form) SetForm(model *FormModel, title, detail string) {
	sameModel := f.model == model && f.sameFieldStructure(model)
	if f.title != title {
		f.breadcrumbActive = false
	}
	f.model, f.title, f.detail = model, title, detail
	if sameModel {
		for _, field := range f.fields {
			field.Sync()
		}
	} else {
		f.rebuild()
	}
	// Rebuild replaces fields with empty bounds. Re-layout into the current
	// form rect so the next paint shows fields without waiting for a host
	// InvalidateLayout (category switches often only mark paint dirty).
	if !f.Bounds().Empty() {
		f.relayout()
	}
}

// SetBreadcrumb keeps the existing title presentation and gives each segment
// an action payload containing its index. The screen owns navigation policy.
func (f *Form) SetBreadcrumb(parts []string, action string) {
	f.breadcrumbActive = action != "" && len(parts) > 1
	f.title = TitleBreadcrumb(parts...)
	if f.breadcrumbActive {
		if f.breadcrumb == nil {
			f.breadcrumb = NewBreadcrumbs(NewID(f.ID(), "breadcrumb"))
		}
		f.breadcrumb.SetTrail(parts, TitleBreadcrumbSeparator, action, len(parts)-1)
	}
}

// SetValueForTest edits a shown field the way its control does.
func (f *Form) SetValueForTest(id string, value FieldValue) {
	if field := f.Field(id); field != nil {
		field.setValue(value)
	}
}

func (f *Form) sameFieldStructure(model *FormModel) bool {
	if model == nil {
		return false
	}
	index := 0
	for state, children := range model.visibleFields {
		if index >= len(f.fields) || f.fields[index].field != state || len(f.fields[index].section) != len(children) {
			return false
		}
		index++
	}
	return index == len(f.fields)
}

func (f *Form) SetTokens(tokens *TokenSet) {
	f.tokens = tokens
	for _, field := range f.fields {
		field.SetTokens(tokens)
	}
}

// FieldStates returns the page's full draft in display order, including folded fields.
func (f *Form) FieldStates() []*FieldState {
	if f.model == nil {
		return nil
	}
	return f.model.Fields()
}

// FieldAt returns the field painted at the local point, excluding open pickers.
func (f *Form) FieldAt(x, y int) *FieldState {
	for _, field := range f.fields {
		if field.SelectOpen() {
			return nil
		}
	}
	for _, field := range f.fields {
		if field.Bounds().Contains(x, y) {
			return field.FieldState()
		}
	}
	return nil
}

// HelpField is the field whose explanation a help strip should show: the
// hovered field while the pointer rests on one, otherwise the focused field.
func (f *Form) HelpField() *FieldState {
	for _, index := range []int{f.hovered, f.focused} {
		if index >= 0 && index < len(f.fields) {
			if state := f.fields[index].FieldState(); !state.skipFocus() {
				return state
			}
		}
	}
	return nil
}

// PointerLeft retires the pointer's field hint and any table-cell hover.
func (f *Form) PointerLeft() {
	if f.hovered >= 0 && f.hovered < len(f.fields) {
		f.fields[f.hovered].PointerLeft()
	}
	f.hovered = -1
}

// Field returns the retained field by semantic ID.
func (f *Form) Field(id string) *FormField {
	for _, field := range f.fields {
		if field.FieldState().ID == id {
			return field
		}
	}
	return nil
}

func (f *Form) rebuild() {
	if f.pointerField >= 0 && f.pointerField < len(f.fields) {
		f.fields[f.pointerField].CancelPointerCapture()
	}
	f.pointerField = -1
	f.hovered = -1
	var open *FormField
	focusedID := ""
	if f.focused >= 0 && f.focused < len(f.fields) {
		focusedID = f.fields[f.focused].FieldState().ID
		if ff := f.fields[f.focused]; ff.selectOpen && ff.field.Type == FieldMultiSelect {
			open = ff
		}
	}
	f.fields = nil
	if f.model == nil {
		f.focused = -1
		return
	}
	if !f.compact {
		f.model.useLists()
	}
	for field, children := range f.model.visibleFields {
		// A live status update can replace the rows around an open picker.
		// Retain its filter and cursor only for the very same editable draft.
		if open != nil && open.field == field && !field.ReadOnly && !field.Disabled {
			open.model = f.model
			open.Sync()
			f.fields = append(f.fields, open)
			continue
		}
		ff := NewBoundFormField(NewID(f.ID(), field.ID), f.model, field, f.tokens)
		ff.section = children
		f.fields = append(f.fields, ff)
	}
	f.focused = -1
	for index, field := range f.fields {
		if field.FieldState().ID == focusedID {
			f.focused = index
			break
		}
	}
	if f.focused < 0 {
		f.FocusFirst()
	}
	for _, field := range f.fields {
		f.dress(field)
	}
}

// dress gives a new control the choices of its form.
func (f *Form) dress(field *FormField) {
	if f.surfaceSet {
		field.SetSurfaceBackground(f.surfaceRole)
	}
	if f.compact {
		field.SetCompact(true)
	}
	if f.hideDescriptions {
		field.SetHideDescription(true)
	}
	if f.hideModified {
		field.hideModified = true
	}
	if f.fillWidth {
		field.SetFillWidth(true)
	}
}

// Children mounts the breadcrumb when it owns navigation. Fields remain in
// the shared form focus scope.
func (f *Form) Children() []Component {
	if f.breadcrumbActive && !f.selectOpen() {
		return []Component{f.breadcrumb}
	}
	return nil
}

// TextControlAt returns the field owning the text control at a form-local
// point (TextControlAtProvider). Fields are hidden from host hit-testing, so
// context menus ask the form instead of guessing.
func (f *Form) TextControlAt(x, y int) Component {
	for _, field := range f.fields {
		if field == nil || !field.Bounds().Contains(x, y) {
			continue
		}
		if target := TextClipboardTargetIn(field); target != nil {
			return field
		}
	}
	return nil
}

// Prepare tells the form who it is for before its height is asked. A host
// that sizes itself by PreferredHeight calls it at the start of its layout;
// Measure and Layout do it themselves.
func (f *Form) Prepare(ctx LayoutContext) { f.ctx = ctx }

// phone reports the native settings rows of a phone (form_phone.go).
func (f *Form) phone() bool { return f.ctx.Phone() }

func (f *Form) relayout() { f.Layout(f.ctx, f.Bounds()) }

// Measure reports the form's height at the width of cs.
func (f *Form) Measure(ctx LayoutContext, cs Constraints) Size {
	f.Prepare(ctx)
	return cs.ClampSize(Size{W: cs.MaxW, H: f.PreferredHeightAtWidth(cs.MaxW, cs.MaxH)})
}

// SetFieldGap configures the inter-field vertical spacing in rows. Use 0
// (default) for compact dialog panels; use 1 for settings forms.
func (f *Form) SetFieldGap(gap int) { f.fieldGap = gap }

// SetSpaced leaves the row below the title blank, for a question and the text
// that belongs to it.
func (f *Form) SetSpaced(on bool) { f.spaced = on }

// SetStackBelow places labels above controls in spacious forms narrower than
// width. It does not change the controls, focus order, or their values.
func (f *Form) SetStackBelow(width int) { f.stackBelow = width }

// SetArrowExitsForm, when true, lets Up/Down at the first/last field leave
// the form (settings category rail). The default clamps so docked lists do
// not close or dump focus onto the action bar.
func (f *Form) SetArrowExitsForm(v bool) { f.arrowExits = v }

// Scroll returns the form's vertical scroll model for an on-demand scrollbar.
func (f *Form) Scroll() *ScrollModel { return f.scroll }

// AcceptsText follows the actual editor in the form's shared focus scope.
// In particular, navigation and cycle fields do not need a soft keyboard.
func (f *Form) AcceptsText() bool {
	if f.focused < 0 || f.focused >= len(f.fields) {
		return false
	}
	field := f.fields[f.focused]
	if field.phone && field.SelectOpen() {
		return field.typing // a card of choices is not for typing
	}
	return !field.field.Disabled && !field.field.ReadOnly && (field.TextEditor() != nil || field.SelectOpen())
}

// SoftKeyboard shows the digits for a number field.
func (f *Form) SoftKeyboard() SoftKeyboard {
	if f.focused >= 0 && f.focused < len(f.fields) && !f.fields[f.focused].SelectOpen() {
		if field := f.fields[f.focused].field; field.Numeric || field.Unit != "" {
			return KeyboardNumber
		}
	}
	return KeyboardProse
}

// PreferredHeight returns the rows required by the current field state,
// including validation messages and inter-field gaps. Open selects overlay
// and do not add to the layout height.
func (f *Form) PreferredHeight(maxHeight int) int {
	return min(maxHeight, f.contentHeight())
}

// PreferredHeightAtWidth includes the rows a reading form wraps at width.
func (f *Form) PreferredHeightAtWidth(width, maxHeight int) int {
	if f.reading != nil {
		return min(maxHeight, f.headerHeight()+f.reading.area.VisualLineCount(max(1, width)))
	}
	return min(maxHeight, f.contentHeightAtWidth(width, maxHeight))
}

func (f *Form) headerHeight() int {
	if f.title == "" {
		return 0
	}
	if f.compact && strings.TrimSpace(f.detail) == "" {
		return 2
	}
	return 3
}

func (f *Form) contentHeight() int {
	return f.contentHeightAtWidth(f.Bounds().W, f.Bounds().H)
}

func (f *Form) stackFields(width int) bool {
	if f.compact || f.phone() || width <= 0 || f.stackBelow <= 0 {
		return false
	}
	// A label that does not fit beside its control stands above it, whole.
	return width < f.stackBelow || f.widestLabel() > maxLabelWidth(width)
}

func maxLabelWidth(width int) int { return max(8, width/2) }

func (f *Form) labelWidthAt(width int) int { return min(f.widestLabel(), maxLabelWidth(width)) }

func (f *Form) widestLabel() int {
	labelW := 0
	// A disclosure changes which rows are mounted, not the value column.
	for _, st := range f.FieldStates() {
		if st.Type == FieldSeparator || st.Type == FieldSpacer || st.Type == FieldAction || st.IsSection() {
			continue
		}
		if check := (FormField{field: st, compact: f.compact, phone: f.phone(), tokens: f.tokens}); check.checkRow() {
			continue // its label stands beside the box
		}
		labelW = max(labelW, rendering.VisibleWidth(st.Label))
	}
	if !f.compact {
		// Spacious forms append dirty/required markers after the label; they
		// borrow this extra column from the label→control gap.
		labelW++
	}
	return labelW
}

// gap is the space between fields. Every phone row brings its own.
func (f *Form) gap() int {
	if f.phone() {
		return 0
	}
	return f.fieldGap
}

// gapAfter is the space below field i. Check boxes that follow each other are
// one group and stand close together.
func (f *Form) gapAfter(i int) int {
	switch {
	case i >= len(f.fields)-1:
		return 0
	case f.fields[i].checkRow() && f.fields[i+1].checkRow():
		return 0
	}
	return f.gap()
}

// A topic immediately below a disclosure already has the normal field gap.
func (f *Form) extraSeparatorGap(i int) bool {
	return !f.phone() && i > 0 && f.fields[i].field.Type == FieldSeparator && !f.fields[i-1].field.IsSection()
}

func (f *Form) contentHeightAtWidth(width, viewport int) int {
	labelW := f.labelWidthAt(width)
	height := f.headerHeight()
	for i, field := range f.fields {
		if f.extraSeparatorGap(i) {
			height++
		}
		// A preferred-size query must not change the mounted layout.
		measure := *field
		measure.labelW = labelW
		measure.stacked = f.stackFields(width) && field.canStack()
		measure.phone = f.phone()
		height += measure.heightIn(width, viewport) + measure.valueRow()
		height += f.gapAfter(i)
	}
	return height
}

// Layout places the fields and clamps the scroll position. For a phone it
// gives every field the row of a native settings page.
func (f *Form) Layout(ctx LayoutContext, r Rect) {
	f.Prepare(ctx)
	old := f.Bounds()
	if old.W > 0 && (f.stackFields(old.W) != f.stackFields(r.W) || r.H < old.H && f.AcceptsText()) {
		f.focusReveal = true
	}
	back := false
	if f.scroll != nil && !old.Empty() && (old.W != r.W || old.H != r.H) {
		if f.place.width == 0 || f.place.now != f.scroll.Offset() || f.place.focused != f.focused {
			f.place = formPlace{width: old.W, height: old.H, offset: f.scroll.Offset(), focused: f.focused}
		}
		back = f.place.width == r.W && f.place.height == r.H
		defer func() { f.place.now = f.scroll.Offset() }()
	}
	f.fitTracks(r.W)
	f.SetBounds(r)
	if f.breadcrumbActive {
		bg := ColorPopupBg
		if f.surfaceSet {
			bg = f.surfaceRole
		}
		f.breadcrumb.SetAppearance(f.tokens, bg, ColorFg, false)
		f.breadcrumb.Layout(ctx, Rect{W: r.W, H: min(r.H, 1)})
	}
	if f.reading != nil {
		header := f.headerHeight()
		f.reading.Layout(ctx, Rect{Y: header, W: r.W, H: max(0, r.H-header)})
		return
	}
	if f.scroll == nil {
		f.scroll = NewScrollModel()
	}
	// Clamp against the final viewport before publishing field bounds. Doing
	// this after layout leaves the first resized frame at an obsolete offset.
	f.scroll.SetContent(f.contentHeight())
	f.scroll.SetViewport(r.H)
	if back {
		f.scroll.ScrollTo(f.place.offset)
		f.focusReveal = false
	}
	y := f.headerHeight()
	labelW := f.labelWidthAt(r.W)
	colW := f.tableColumnWidths()
	contentY := y
	for i, field := range f.fields {
		if f.extraSeparatorGap(i) {
			contentY++
		}
		field.SetLabelWidth(labelW)
		field.SetColumnWidths(colW)
		field.stacked = f.stackFields(r.W) && field.canStack()
		field.phone, field.phoneRoom = f.phone(), f.overlayAbove+r.H+f.overlayBelow
		h := field.heightIn(r.W, r.H) + field.valueRow()
		fieldX, fieldW := 0, r.W
		if field.FieldState().Type == FieldSeparator && !field.phone {
			fieldX, fieldW = f.ruleSpan(r.W)
		}
		field.Layout(ctx, Rect{X: fieldX, Y: contentY - f.scroll.Offset(), W: fieldW, H: h})
		contentY += h
		contentY += f.gapAfter(i)
	}
	if f.focusReveal && !r.Empty() {
		f.focusReveal = false
		if f.revealFocusedBounds() {
			// A composite may prepare field focus before its first mount.
			// Consume that reveal only once, against the actual viewport.
			f.Layout(ctx, r)
			return
		}
	}
	for _, field := range f.fields {
		field.layoutOverlay(ctx, -f.overlayAbove, r.H+f.overlayBelow)
	}
}

func (f *Form) Paint(buf *surface.CellBuffer, originX, originY int, ctx PaintContext) {
	r := f.Bounds()
	if r.Empty() {
		return
	}
	bg, fg, muted, divider := f.surfaceColor(), f.color(ColorFg), f.color(ColorMuted), f.color(ColorPopupDivider)
	ruleX, ruleW := f.ruleSpan(r.W)
	// Paint into a viewport-sized buffer so variable-height fields that
	// straddle the scroll edge cannot leak into chrome (footer actions,
	// window title, sibling panels). CellBuffer.Set already clips OOB writes.
	// The buffer reserves the rule's left spill (off columns) so full-bleed
	// separator rules can run the parent row edge to edge while field
	// content stays in the form's own padded column; the blit origin shifts
	// by the same spill.
	off := -min(0, ruleX)
	if f.phone() {
		off = max(1, off) // a column of the margin for the lead of a text (LeadTitle)
	}
	inner := surface.NewCellBuffer(off+max(1, max(r.W, ruleW+ruleX)), max(1, r.H))
	inner.Fill(cell.BlankCell(bg))
	if f.title != "" {
		if !f.breadcrumbActive || f.selectOpen() {
			inner.WriteString(off, 0, rendering.TruncateVisual(f.title, r.W, ""), fg, bg, cell.AttrBold)
		}
		ruleY := 1
		if !f.compact || strings.TrimSpace(f.detail) != "" {
			inner.WriteString(off, 1, rendering.TruncateVisual(f.detail, r.W, ""), muted, bg, 0)
			ruleY = 2
		}
		if f.spaced {
			ruleW = 0
		}
		inner.WriteString(ruleX+off, ruleY, strings.Repeat(string(FirstRune(f.tokens.Glyphs().BorderH, '─')), max(0, ruleW)), divider, bg, 0)
		// No y advance: field bounds already carry the header offset from Layout.
	}
	for index, field := range f.fields {
		fr := field.Bounds()
		if fr.Y+fr.H <= 0 || fr.Y >= r.H {
			continue
		}
		fieldCtx := ctx
		fieldCtx.Focused = ctx.Focused && index == f.focused && (!f.pointerHeader || !field.field.IsSection())
		fieldCtx.Hovered = ctx.Hovered && index == f.hovered && !fieldCtx.Focused
		field.Paint(inner, off, 0, fieldCtx)
	}
	if f.overlayAbove == 0 && f.overlayBelow == 0 {
		f.paintOverlays(inner, off, 0, ctx, r)
		surface.Blit(buf, originX+r.X-off, originY+r.Y, inner, nil)
		return
	}
	surface.Blit(buf, originX+r.X-off, originY+r.Y, inner, nil)
	if f.selectOpen() {
		// Transparent cells keep the parent's ink outside the dropdown panel.
		over := surface.NewCellBuffer(inner.Width(), f.overlayAbove+r.H+f.overlayBelow)
		f.paintOverlays(over, off, f.overlayAbove, ctx, r)
		surface.Blit(buf, originX+r.X-off, originY+r.Y-f.overlayAbove, over, nil)
	}
}

// RoundBoxes are the open list of choices, which has the edge of a window, and
// the fields of several rows that show whole.
func (f *Form) RoundBoxes() []Rect {
	boxes := f.boxes[:0]
	height := f.Bounds().H
	var open Rect
	for _, field := range f.fields {
		r := field.Bounds()
		if field.SelectOpen() && !field.phone && !field.overlayTight && !field.overlay.Empty() {
			open = Rect{X: r.X + field.overlay.X, Y: r.Y + field.overlay.Y, W: field.overlay.W, H: field.overlay.H}
		}
		if box := field.roundBox(); !box.Empty() && r.Y+box.Y >= 0 && r.Y+box.Y+box.H <= height {
			box.X, box.Y = box.X+r.X, box.Y+r.Y
			boxes = append(boxes, box)
		}
	}
	if !open.Empty() {
		boxes = slices.DeleteFunc(boxes, func(b Rect) bool { return b.Intersects(open) })
		boxes = append(boxes, open)
	}
	f.boxes = boxes
	return boxes
}

func (f *Form) paintOverlays(buf *surface.CellBuffer, ox, oy int, ctx PaintContext, r Rect) {
	for index, field := range f.fields {
		if !field.SelectOpen() {
			continue
		}
		fieldCtx := ctx
		fieldCtx.Focused = ctx.Focused && index == f.focused
		field.PaintOverlay(buf, ox, oy, fieldCtx, r)
	}
}

func (f *Form) Handle(ctx EventContext, evt Event) EventResult {
	if len(f.fields) == 0 {
		return EventResult{}
	}
	if evt.IsKey() {
		f.pointerHeader = false
	}
	if evt.IsKey() || evt.Kind == EventMouseClick || evt.Kind == EventMouseWheel {
		f.PointerLeft()
	}
	if f.pointerField >= 0 && f.pointerField < len(f.fields) &&
		(evt.Kind == EventMouseMotion || evt.Kind == EventMouseRelease) {
		index := f.pointerField
		result := f.handleField(index, f.fieldContext(ctx, f.fields[index]), evt)
		if evt.Kind == EventMouseRelease {
			f.pointerField = -1
		}
		return result
	}
	if evt.Kind == EventMouseWheel {
		for index, field := range f.fields {
			if field.SelectOpen() {
				return f.handleField(index, f.fieldContext(ctx, field), evt)
			}
		}
		// A reader or table under the pointer gets the first chance to
		// scroll. If it reaches its boundary, the containing form may scroll
		// instead.
		for index, field := range f.fields {
			local := f.fieldContext(ctx, field)
			if !field.scrollsAt(local.LocalX, local.LocalY) {
				continue
			}
			if result := f.handleField(index, local, evt); result.Handled {
				return result
			}
			break
		}
		if f.scroll != nil && f.scroll.MaxOffset() > 0 {
			f.scroll.wheelBy(evt.WheelDelta())
			f.relayout()
			return EventResult{Handled: true, Invalidate: InvalidateLayout | InvalidatePaint}
		}
	}
	if evt.Kind == EventMouseMotion {
		// An open dropdown owns hover: motion feeds its option list.
		for index, field := range f.fields {
			if field.SelectOpen() {
				return f.handleField(index, f.fieldContext(ctx, field), evt)
			}
		}
		// Hover is visual only: typing and Enter still target the keyboard-
		// focused field. Decorative and disabled rows have no hover state.
		hovered := -1
		for index, field := range f.fields {
			if field.Bounds().Contains(ctx.LocalX, ctx.LocalY) && !field.FieldState().skipFocus() {
				hovered = index
				break
			}
		}
		result := EventResult{Handled: hovered >= 0}
		if hovered != f.hovered {
			if f.hovered >= 0 && f.hovered < len(f.fields) {
				f.fields[f.hovered].PointerLeft()
			}
			f.hovered = hovered
			result.Invalidate = InvalidatePaint
		}
		if hovered >= 0 {
			// Rows inside a field (a table) follow the pointer, too.
			local := f.fieldContext(ctx, f.fields[hovered])
			result.Invalidate |= f.fields[hovered].HoverAt(local.LocalX, local.LocalY).Invalidate
		}
		return result
	}
	if evt.Kind == EventMouseClick && evt.MouseClick.Button == tea.MouseLeft {
		// An open dropdown swallows clicks outside its panel: cancel it
		// without moving focus or acting on whatever was underneath.
		for index, field := range f.fields {
			if !field.SelectOpen() {
				continue
			}
			fr := field.Bounds()
			if !field.selectPanelContains(ctx.LocalX-fr.X, ctx.LocalY-fr.Y) {
				field.closeSelect()
				return EventResult{Handled: true, Invalidate: InvalidatePaint | InvalidateLayout}
			}
			f.focusIndex(index)
			return f.handleField(index, f.fieldContext(ctx, field), evt)
		}
		for index, field := range f.fields {
			if field.Bounds().Contains(ctx.LocalX, ctx.LocalY) {
				if field.FieldState().skipFocus() {
					return EventResult{Handled: true}
				}
				f.pointerHeader = field.field.IsSection()
				f.focusIndex(index)
				result := f.handleField(index, f.fieldContext(ctx, field), evt)
				if result.Handled && fieldPointerSelecting(field) {
					f.pointerField = index
				}
				return result
			}
		}
		return EventResult{Handled: true}
	}
	if evt.IsKey() {
		key := evt.Key
		field := f.fields[f.focused]
		if action, ok := f.chordActions[key.String()]; ok && !field.SelectOpen() {
			return EventResult{Handled: true, Action: &Action{ID: action}}
		}
		if key.Code == tea.KeyEsc && !field.SelectOpen() {
			// Escape first clears a text selection or closes an open table
			// cell. Otherwise it always navigates back, so a focused text
			// field never swallows it.
			if field.consumesEscape() {
				if result := f.handleField(f.focused, f.fieldContext(ctx, field), evt); result.Handled {
					return result
				}
			}
			return EventResult{Handled: true, Action: &Action{ID: "form.cancel"}, Invalidate: InvalidateFocus | InvalidatePaint}
		}
		if key.Code == tea.KeyTab && !field.SelectOpen() {
			// A table moves through its cells first and leaves after its
			// last stop.
			if field.ownsTab() {
				if result := f.handleField(f.focused, f.fieldContext(ctx, field), evt); result.Handled {
					return result
				}
			}
			if key.Mod.Contains(tea.ModShift) {
				return f.moveFocus(-1, true, true)
			}
			return f.moveFocus(1, true, true)
		}
		if (key.Code == tea.KeyUp || key.Code == tea.KeyDown) && !field.SelectOpen() {
			// A multi-line editor or table moves inside itself first and
			// leaves at its ends.
			if field.MultiLine() {
				if result := f.handleField(f.focused, f.fieldContext(ctx, field), evt); result.Handled {
					return result
				}
			}
			if key.Code == tea.KeyUp {
				return f.moveFocus(-1, f.arrowExits, false)
			}
			return f.moveFocus(1, f.arrowExits, false)
		}
		if (key.Code == tea.KeyPgUp || key.Code == tea.KeyPgDown) && !field.SelectOpen() && !field.MultiLine() && f.scroll != nil {
			delta := max(f.scroll.Viewport()-1, 1)
			if key.Code == tea.KeyPgUp {
				f.scroll.ScrollBy(-delta)
			} else {
				f.scroll.ScrollBy(delta)
			}
			f.relayout()
			return EventResult{Handled: true, Invalidate: InvalidateLayout | InvalidatePaint}
		}
	}
	return f.handleField(f.focused, f.fieldContext(ctx, f.fields[f.focused]), evt)
}

func fieldPointerSelecting(field *FormField) bool {
	if field == nil {
		return false
	}
	if control := field.Control(); control != nil && control.IsSelecting() {
		return true
	}
	if area := field.Area(); area != nil && area.IsSelecting() {
		return true
	}
	// A key/value table drags inside its open cell editor.
	if grid := field.Grid(); grid != nil {
		if editor := grid.ActiveEditor(); editor != nil && editor.IsSelecting() {
			return true
		}
	}
	return false
}

func (f *Form) CancelPointerCapture() {
	if f.pointerField >= 0 && f.pointerField < len(f.fields) {
		f.fields[f.pointerField].CancelPointerCapture()
	}
	f.pointerField = -1
}

func (f *Form) NeedsFrame() bool {
	if f.focused < 0 || f.focused >= len(f.fields) {
		return false
	}
	field := f.fields[f.focused]
	if field == nil {
		return false
	}
	if grid := field.Grid(); grid != nil {
		return grid.NeedsFrame()
	}
	if area := field.Area(); area != nil {
		return area.NeedsFrame()
	}
	if control := field.Control(); control != nil {
		return control.NeedsFrame()
	}
	return false
}

func (f *Form) handleField(index int, ctx EventContext, evt Event) EventResult {
	height := f.contentHeight()
	field := f.fields[index]
	// A pasted path can outgrow the reading measure without changing
	// the row count. The clipboard target also comes through here.
	resizable := field.control != nil && !field.compact && !field.field.ReadOnly
	box := 0
	if resizable {
		box = field.boxWidth(field.Bounds().W)
	}
	result := field.Handle(ctx, evt)
	f.syncFields()
	if height != f.contentHeight() || resizable && box != field.boxWidth(field.Bounds().W) {
		// A validator can grow/shrink preceding siblings while typing. Keep the
		// actual focused input visible, without snapping wheel-only scrolling.
		f.ensureFocusedVisible()
		result.Invalidate |= InvalidateLayout | InvalidatePaint
	}
	if result.Action != nil {
		switch result.Action.ID {
		case ActionTextPaste:
			result.Action.Payload = ClipboardPasteTarget(&formPasteTarget{form: f, field: f.fields[index]})
		case "form.next":
			return f.moveFocus(1, f.arrowExits, false)
		}
	}
	return result
}

type formPasteTarget struct {
	form  *Form
	field *FormField
}

// OwnsPaste identifies a request from this form, whose fields are not
// independently mounted in the host.
func (f *Form) OwnsPaste(target ClipboardPasteTarget) bool {
	t, ok := target.(*formPasteTarget)
	return ok && t.form == f && t.PasteActive()
}

func (t *formPasteTarget) PasteActive() bool {
	return t != nil && t.form != nil && t.form.focused >= 0 && t.form.focused < len(t.form.fields) &&
		t.form.fields[t.form.focused] == t.field
}

func (t *formPasteTarget) PasteText(text string) {
	if !t.PasteActive() {
		return
	}
	t.form.handleField(t.form.focused, EventContext{Focused: true}, CustomEvent(tea.PasteMsg{Content: text}))
}

func (f *Form) syncFields() {
	for _, field := range f.fields {
		field.Sync()
	}
}

// CloseOpenSelects cancels every open dropdown without committing. Screens
// call this when interaction lands outside the form (rail, search, chrome)
// so no orphaned dropdown survives a focus change elsewhere.
func (f *Form) CloseOpenSelects() bool {
	closed := false
	for _, field := range f.fields {
		if field.SelectOpen() {
			field.closeSelect()
			closed = true
		}
	}
	return closed
}

func (f *Form) fieldContext(ctx EventContext, field *FormField) EventContext {
	r := field.Bounds()
	ctx.LocalX -= r.X
	ctx.LocalY -= r.Y
	return ctx
}

// moveFocus moves keyboard focus to the next focusable field in direction
// delta. tab reports focus traversal by Tab rather than an arrow key; the
// entered field uses it to choose where its own focus starts.
func (f *Form) moveFocus(delta int, exit, tab bool) EventResult {
	for next := f.focused + delta; next >= 0 && next < len(f.fields); next += delta {
		field := f.fields[next].FieldState()
		if !field.skipFocus() {
			f.focusIndex(next)
			f.fields[next].Enter(delta > 0, tab)
			f.ensureFocusedVisible()
			return EventResult{Handled: true, Invalidate: InvalidatePaint | InvalidateLayout}
		}
	}
	if !exit {
		return EventResult{Handled: true}
	}
	if delta < 0 {
		return EventResult{Handled: true, Action: &Action{ID: "form.exit.backward"}, Invalidate: InvalidateFocus | InvalidatePaint}
	}
	return EventResult{Handled: true, Action: &Action{ID: "form.exit.forward"}, Invalidate: InvalidateFocus | InvalidatePaint}
}

// focusIndex is the one place keyboard focus changes field. The outgoing
// field drops any open cell editor: an unfocused field must never keep a
// caret or hold unabsorbed text.
func (f *Form) focusIndex(index int) {
	if index == f.focused {
		return
	}
	f.PointerLeft()
	var left func()
	if f.focused >= 0 && f.focused < len(f.fields) {
		f.fields[f.focused].Blur()
		left = f.fields[f.focused].FieldState().OnLeave
	}
	f.focused = index
	if left != nil {
		left()
	}
}

func (f *Form) FocusFirst() {
	for index, field := range f.fields {
		if !field.FieldState().skipFocus() {
			f.focusIndex(index)
			f.ensureFocusedVisible()
			return
		}
	}
}

// ActionToggleSection asks the owning page to fold or unfold a form section.
const ActionToggleSection = "form.toggle-section"

// ToggleSection keeps the heading focused and reveals the first setting even
// when the heading was on the last line of a short viewport.
func (f *Form) ToggleSection(id string) {
	header := f.Field(id)
	if header == nil || !header.field.IsSection() || header.field.Disabled {
		return
	}
	header.field.Expanded = !header.field.Expanded
	f.rebuild()
	f.FocusField(id)
}

// RevealHiddenError opens the first folded section with an invalid setting.
func (f *Form) RevealHiddenError() {
	for _, header := range f.fields {
		if !header.field.Expanded {
			for _, child := range header.section {
				if child.HasErrors() && f.FocusField(child.ID) {
					return
				}
			}
		}
	}
}

// FocusField reveals a folded setting and moves keyboard ownership to it.
// Composite hosts can focus a target after replacing the form's model without
// depending on its row index or current scroll position.
func (f *Form) FocusField(id string) bool {
findSection:
	for _, header := range f.fields {
		if header.field.Expanded || header.field.Disabled {
			continue
		}
		for _, child := range header.section {
			if child.ID == id && child.CanFocus() {
				header.field.Expanded = true
				f.rebuild()
				break findSection
			}
		}
	}
	for index, field := range f.fields {
		if field.FieldState().ID == id && !field.FieldState().skipFocus() {
			f.focusIndex(index)
			f.ensureFocusedVisible()
			return true
		}
	}
	return false
}
func (f *Form) FocusLast() {
	for index, v := range slices.Backward(f.fields) {
		if !v.FieldState().skipFocus() {
			f.focusIndex(index)
			return
		}
	}
}

func (f *Form) tableColumnWidths() []int {
	raw := make([][]string, 0, len(f.fields))
	inherited := make([]bool, 0, len(f.fields))
	maxN := 0
	for _, field := range f.fields {
		cols := field.compactColumnsRaw()
		raw = append(raw, cols)
		st := field.FieldState()
		inherited = append(inherited, st != nil && st.Inherited)
		maxN = max(maxN, len(cols))
	}
	widths := make([]int, maxN)
	for i, cols := range raw {
		for j, col := range padInheritedColumns(cols, inherited[i], maxN) {
			widths[j] = max(widths[j], rendering.VisibleWidth(col))
		}
	}
	return widths
}

func (f *Form) ensureFocusedVisible() {
	if f.scroll == nil || f.focused < 0 || f.focused >= len(f.fields) {
		return
	}
	if f.Bounds().Empty() {
		f.focusReveal = true
		return
	}
	// Error/help rows may have changed since the last host layout. Derive
	// current field bounds before deciding which offset reveals native focus.
	f.relayout()
	if f.revealFocusedBounds() {
		f.relayout()
	}
}

// Only Form layout publishes field geometry. Reveal uses those current bounds,
// whether invoked by native traversal or a prepared pre-layout focus request.
func (f *Form) revealFocusedBounds() bool {
	if f.scroll == nil || f.focused < 0 || f.focused >= len(f.fields) {
		return false
	}
	field := f.fields[f.focused]
	start := field.Bounds().Y + f.scroll.Offset()
	end := start + max(1, field.Bounds().H) - 1
	off := f.scroll.Offset()
	vh := f.scroll.Viewport()
	// If the help text alone fills the viewport, reveal the control at
	// the top instead of scrolling past it to the last line of help.
	if vh > 0 {
		end = min(end, start+vh-1)
	}
	if field.field.Expanded && len(field.section) > 0 && vh > 0 {
		first := f.focused + 1
		for first < f.focused+len(field.section) && !f.fields[first].field.CanFocus() {
			first++
		}
		child := f.fields[first].Bounds()
		end = min(start+vh-1, child.Y+off+child.H-1)
	}
	if start < off {
		f.scroll.ScrollTo(start)
	} else if end >= off+vh {
		f.scroll.ScrollTo(end - vh + 1)
	}
	return f.scroll.Offset() != off
}

func (f *Form) color(role SemanticColor) cell.Color {
	if f.tokens == nil {
		return cell.NoColor
	}
	return f.tokens.Color(role)
}

func (f *Form) surfaceColor() cell.Color {
	if f.surfaceSet {
		return f.color(f.surfaceRole)
	}
	return f.color(ColorPopupBg)
}

func (f *Form) Semantics() Semantics {
	return Semantics{Role: RoleGroup, Label: f.title, Description: f.detail}
}
