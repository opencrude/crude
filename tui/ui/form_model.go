package ui

import (
	"fmt"
	"strings"
)

// FieldType identifies the kind of form field.
//
// Indicator contract: each type renders one canonical affordance, owned by
// FormField.paint* (form_field.go). New field types must pick an affordance
// from this list or extend the list, never invent an ad-hoc glyph:
//
//	FieldText, FieldPassword  free-form TextField; no indicator
//	FieldTextArea             multi-line TextArea spanning Rows rows below
//	                          the label; Enter inserts a newline, Tab exits
//	FieldSelect               "▾" right-aligned when closed, "▴" when open
//	FieldMultiSelect          "▾" right-aligned when closed, "▴" when open;
//	                          option rows prefix "[x]"/"[ ]"
//	FieldCycle                fixed-width "‹ value ›" stepper (left half
//	                          previous, right half next, ends hold);
//	                          StyleSwitch paints a compact ‹ On › box;
//	                          StyleSegmented paints every option as one pill
//	                          and a click selects it directly; compact docks
//	                          share the FieldNav table columns
//	FieldToggle, FieldCheckbox "[x]" / "[ ]" inline
//	FieldKeyValues            editable two-column table (Name/value rows plus
//	                          an add row) below the label; row states reuse the
//	                          shared list language, the shared Close glyph
//	                          marks row removal. Value stays the "Name: value"
//	                          line protocol so hosts need no new codec
//	FieldNav                  drill-in row: label + trailing ▸; compact docks
//	                          paint Columns as an aligned table. Never ❯.
//	FieldAction               a content-sized command button, not navigation
//	FieldQR                   a fixed-grid, read-only QR code
//	FieldSeparator            label + "─" rule; not focusable
//	FieldSpacer               blank row; not focusable
type FieldType int

const (
	FieldText FieldType = iota
	FieldPassword
	FieldTextArea
	FieldSelect
	FieldCycle
	FieldToggle
	FieldCheckbox
	FieldKeyValues
	FieldNav
	FieldSeparator
	FieldMultiSelect
	FieldSpacer
	FieldAction
	FieldQR
)

// FieldValue is a typed wrapper for field values.
type FieldValue struct {
	kind    FieldType
	str     string
	b       bool
	strings []string
}

func StringValue(s string) FieldValue     { return FieldValue{kind: FieldText, str: s} }
func BoolValue(b bool) FieldValue         { return FieldValue{kind: FieldToggle, b: b} }
func StringsValue(ss []string) FieldValue { return FieldValue{kind: FieldMultiSelect, strings: ss} }

func (v FieldValue) String() string {
	switch v.kind {
	case FieldText, FieldPassword:
		return v.str
	case FieldMultiSelect:
		return strings.Join(v.strings, ", ")
	case FieldToggle, FieldCheckbox:
		if v.b {
			return "true"
		}
		return "false"
	default:
		return ""
	}
}

func (v FieldValue) Bool() bool {
	switch v.kind {
	case FieldToggle, FieldCheckbox:
		return v.b
	default:
		return false
	}
}

func (v FieldValue) Strings() []string {
	if v.kind == FieldMultiSelect {
		return v.strings
	}
	return nil
}

func (v FieldValue) IsEmpty() bool {
	switch v.kind {
	case FieldText, FieldPassword:
		return v.str == ""
	case FieldToggle, FieldCheckbox:
		return !v.b
	case FieldSelect, FieldMultiSelect:
		return len(v.strings) == 0
	default:
		return true
	}
}

func (v FieldValue) Equal(other FieldValue) bool {
	if v.kind != other.kind {
		return false
	}
	switch v.kind {
	case FieldText, FieldPassword:
		return v.str == other.str
	case FieldToggle, FieldCheckbox:
		return v.b == other.b
	case FieldMultiSelect:
		if len(v.strings) != len(other.strings) {
			return false
		}
		for i := range v.strings {
			if v.strings[i] != other.strings[i] {
				return false
			}
		}
		return true
	default:
		return true
	}
}

// FormOption is a choice in a select/cycle field.
type FormOption struct {
	ID       string
	Label    string
	Detail   string
	Disabled bool
	model    *modelChoice

	CompactDetail string // Essential part of Detail to keep whole on narrow rows.
}

// FieldState tracks the current state of a single field.
type FieldState struct {
	// DescriptionImportant paints the description under the control even when
	// a form routes descriptions to inline help. Reserve it for exceptional
	// per-field state (a denied tool, a catalog disagreement); routine
	// explanations belong in the focused field's inline help.
	DescriptionImportant bool
	// DescriptionRisk also paints an important description as a warning: the
	// value on the page can harm the person.
	DescriptionRisk bool
	ID              string
	Label           string
	Description     string
	Type            FieldType
	Value           FieldValue
	Initial         FieldValue
	Default         FieldValue
	Errors          []string
	Dirty           bool
	Touched         bool
	Disabled        bool
	ReadOnly        bool
	// Quiet is a read-only value that is a hint, not a fact to read.
	Quiet bool
	// Loading marks a value being read: a select shows LoadMessage, and a
	// read-only fitted value keeps its text behind the shared activity dot.
	Loading bool
	// Preview applies a choice of a select while the keys move over it, so that
	// the person sees what it does. Esc brings the first value back.
	Preview bool
	// stepped: Left and Right change a closed list, as they do a track.
	stepped          bool
	LoadMessage      string
	Placeholder      string
	SubmitAction     string
	Required         bool
	Inherited        bool
	InheritedFrom    string
	AllowCustomValue bool // FieldSelect: offer the typed filter as a value even when it is not listed.
	Options          []FormOption
	Columns          []string // compact FieldNav table cells after the label; for FieldCycle, empty spacer slots before the cycle control (column alignment); for FieldKeyValues, the two column captions
	Validator        func(value FieldValue) []string
	// Live marks fields whose edits fire the form.changed action on every
	// value change (not just on commit). Used by numeric fields with a live
	// visual effect (shell frame paddings) so the preview updates per keystroke.
	Live bool
	// OnLeave runs when keyboard focus goes to another field of the form, for
	// a value that is complete only then. It can replace the page's form.
	OnLeave func()
	Target  string        // destination for FieldNav or command for FieldAction
	Variant ButtonVariant // FieldAction uses the same variants as ActionBar
	// Expanded is local to this draft and never changes its saved values.
	Expanded bool
	Rows     int // for FieldTextArea: visible editor rows; 0 means the default
	// Style selects the presentation of a FieldCycle: StyleSwitch paints a
	// binary choice as a "● On"/"○ Off" switch, StyleSegmented paints every
	// option inline so the whole choice is visible and directly clickable.
	Style FieldStyle
	// Unit is a muted suffix painted after a single-line value ("ms",
	// "MB"). Unit fields get a narrow, content-sized input.
	Unit string
	// Numeric marks a single-line number without a unit (temperature): it
	// gets the same short box as unit fields.
	Numeric bool
	// StoredValue, for FieldKeyValues, is the marker that stands for a value
	// the core keeps and never sends. Such a value paints masked, an empty
	// edit keeps it, and typed text replaces it.
	StoredValue string
	// Width is the preferred spacious control box width in cells; 0 uses the
	// shared reading measure. Dialog forms use it so a short choice (an
	// encoding) reads as a compact dropdown, not a pane-wide slab. The open
	// list can grow beyond the box when an option needs more room.
	Width int
	// Progress, on a read-only text field, paints the shared ProgressBar at
	// the start of the value box; the value then says what it measures
	// ("63% used"). Nil paints the value alone.
	Progress *FieldProgress
	// FitValue gives a read-only text area the exact height of its wrapped
	// content. The parent form, not a nested viewport, owns scrolling.
	FitValue bool

	FilterPlaceholder string // Optional prompt for a dropdown search box.
	// AllLabel, for a FieldMultiSelect with a fixed list, stands for all of its
	// choices. More than three of them then show as a number.
	AllLabel string
}

// FieldProgress is the measurement a read-only field shows as a bar.
type FieldProgress struct {
	Done, Total int64
}

// FieldStyle refines how a field's control is painted without changing its
// value protocol.
type FieldStyle uint8

const (
	StyleDefault FieldStyle = iota
	StyleSwitch
	StyleSegmented
)

// CanFocus reports whether keyboard navigation can visit this field.
func (f *FieldState) CanFocus() bool { return !f.skipFocus() }

func (f *FieldState) HasErrors() bool { return len(f.Errors) > 0 }

// skipFocus reports rows the form must walk past during keyboard traversal.
func (f *FieldState) skipFocus() bool {
	if f == nil {
		return true
	}
	return f.Disabled || f.Type == FieldQR || f.Type == FieldSeparator || f.Type == FieldSpacer
}

// IsSection distinguishes a folding heading from a link to another page.
func (f *FieldState) IsSection() bool {
	return f.Type == FieldNav && f.Target == ActionToggleSection
}

// visibleFields projects the full draft without removing hidden values from
// validation or Find. A heading borrows its children for counts and errors.
func (m *FormModel) visibleFields(yield func(*FieldState, []*FieldState) bool) {
	for i := 0; i < len(m.fields); i++ {
		field := m.fields[i]
		var children []*FieldState
		if field.IsSection() {
			end := i + 1
			for end < len(m.fields) && !m.fields[end].IsSection() {
				end++
			}
			children = m.fields[i+1 : end]
			if !field.Expanded {
				i = end - 1
			}
		}
		if !yield(field, children) {
			return
		}
	}
}

// tableColumns is the compact dock table: explicit cells plus inheritance.
func (f *FieldState) tableColumns() []string {
	if f == nil || len(f.Columns) == 0 {
		return nil
	}
	cols := append([]string(nil), f.Columns...)
	if !f.Inherited {
		return cols
	}
	suffix := "inherited"
	if f.InheritedFrom != "" {
		suffix = "inherited from " + f.InheritedFrom
	}
	return append(cols, suffix)
}

func (f *FieldState) Validate() {
	if f.Validator != nil {
		f.Errors = f.Validator(f.Value)
	} else {
		f.Errors = nil
	}
	if f.Required && f.Value.IsEmpty() {
		f.Errors = append(f.Errors, fmt.Sprintf("%s is required", f.Label))
	}
}

// FormModel holds the values and state for all fields in a form.
type FormModel struct {
	fields         []*FieldState
	fieldByID      map[string]*FieldState
	pages          [][]string // nil or single-page = all fields in one page
	onChanged      func(fieldID string)
	editGeneration uint64
}

// EditGeneration fences value ABA even when no inspection occurred between edits.
func (m *FormModel) EditGeneration() uint64 { return m.editGeneration }

func NewFormModel() *FormModel {
	return &FormModel{
		fieldByID: make(map[string]*FieldState),
	}
}

func (m *FormModel) Pages() [][]string { return m.pages }

func (m *FormModel) SetPages(p [][]string) { m.pages = p }

func (m *FormModel) OnChanged(fn func(fieldID string)) { m.onChanged = fn }

func (m *FormModel) AddField(f *FieldState) {
	m.fields = append(m.fields, f)
	m.fieldByID[f.ID] = f
}

// View binds a subset of this form to the same draft and change owner. The
// view can include navigation links; only the owner stores editable values.
func (m *FormModel) View(fields ...*FieldState) *FormModel {
	view := NewFormModel()
	for _, f := range fields {
		view.AddField(f)
	}
	view.OnChanged(func(id string) {
		m.editGeneration++
		if m.onChanged != nil {
			m.onChanged(id)
		}
	})
	return view
}

func (m *FormModel) Field(id string) *FieldState { return m.fieldByID[id] }

func (m *FormModel) Fields() []*FieldState { return m.fields }

func (m *FormModel) FieldCount() int { return len(m.fields) }

func (m *FormModel) SetValue(id string, v FieldValue) {
	f := m.fieldByID[id]
	if f == nil || f.ReadOnly {
		return
	}
	if f.Value.Equal(v) {
		return
	}
	f.Value = v
	m.editGeneration++
	f.Dirty = !f.Value.Equal(f.Initial)
	f.Validate()
	if m.onChanged != nil {
		m.onChanged(id)
	}
}

func (m *FormModel) AnyDirty() bool {
	for _, f := range m.fields {
		if f.Dirty {
			return true
		}
	}
	return false
}

func (m *FormModel) AnyErrors() bool {
	for _, f := range m.fields {
		if f.HasErrors() {
			return true
		}
	}
	return false
}

func (m *FormModel) ValidateAll() {
	for _, f := range m.fields {
		f.Validate()
	}
}

func (m *FormModel) Commit() {
	for _, f := range m.fields {
		f.Initial = f.Value
		f.Dirty = false
	}
}

func (m *FormModel) Reset() {
	for _, f := range m.fields {
		if !f.Value.Equal(f.Initial) {
			m.editGeneration++
		}
		f.Value = f.Initial
		f.Dirty = false
	}
	m.ValidateAll()
}
