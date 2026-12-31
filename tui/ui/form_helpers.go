package ui

import (
	"fmt"
	"strings"

	"crude/internal/qrcode"
	"crude/tui/rendering"
	"crude/types/conversation"
	"crude/types/setting"
)

// Shared FieldState constructors. Every form-bearing screen (settings, session
// settings, question, confirmation, ...) builds its fields through these so
// label/description/dirty/placeholder semantics stay identical across the app.
//
// Naming: the constructors return *FieldState (the model), not the retained
// FormField component, hence the "FieldState" suffix to avoid colliding with
// the TextField component in textfield.go.

// TextFieldState builds a single-line text field.
func TextFieldState(id, label, value, description string) *FieldState {
	v := StringValue(value)
	return &FieldState{ID: id, Label: label, Description: description, Type: FieldText, Value: v, Initial: v}
}

// CompactionFieldState distinguishes an explicit Auto choice from inheritance.
func CompactionFieldState(id string, value *int, description string) *FieldState {
	field := TextFieldState(id, "Summarize a chat at", setting.FormatCompactionChoice(value), description)
	field.Placeholder = "Inherit"
	field.Validator = func(value FieldValue) []string {
		if _, err := setting.ParseCompactionChoice(value.String()); err != nil {
			return []string{err.Error()}
		}
		return nil
	}
	return field
}

// ActionFieldState builds a command, without a second label or value box.
func ActionFieldState(id, label, action, description string) *FieldState {
	return &FieldState{ID: id, Label: label, Target: action, Type: FieldAction, Description: description}
}

// QRFieldState keeps the code on a fixed grid with a four-module quiet zone.
func QRFieldState(id string, code *qrcode.Code) *FieldState {
	const border = 4
	size := code.Size() + 2*border
	return &FieldState{ID: id, Type: FieldQR, ReadOnly: true, Width: size, Rows: (size + 1) / 2, Columns: strings.Split(code.String(border), "\n")}
}

// ReadOnlyFieldState presents a selectable value that wraps instead of truncating.
func ReadOnlyFieldState(id, label, value, description string) *FieldState {
	field := TextAreaFieldState(id, label, value, description)
	field.ReadOnly, field.FitValue = true, true
	return field
}

// PasswordFieldState builds a masked single-line text field.
func PasswordFieldState(id, label, value, description string) *FieldState {
	f := TextFieldState(id, label, value, description)
	f.Type = FieldPassword
	return f
}

// TextAreaFieldState builds a multi-line text field rendered as a full-width
// editor below the label. Enter inserts a newline; Tab leaves the field.
func TextAreaFieldState(id, label, value, description string) *FieldState {
	f := TextFieldState(id, label, value, description)
	f.Type = FieldTextArea
	f.Rows = 4
	return f
}

// KeyValuesFieldState builds an editable Name/value table below the label.
// The value uses the shared "Name: value" line protocol, so a host that
// already round-trips that text (settings headers) keeps its codec.
func KeyValuesFieldState(id, label, value, description string) *FieldState {
	f := TextFieldState(id, label, value, description)
	f.Type = FieldKeyValues
	f.Validator = KeyValueNamesValidator
	return f
}

// KeyValueNamesValidator rejects a value typed without a name, which no
// keyed list can store. Hosts with stricter rules replace the validator.
func KeyValueNamesValidator(value FieldValue) []string {
	for _, row := range ParseKeyValueLines(value.String()) {
		if row.Key == "" {
			return []string{"Enter a name for each value."}
		}
	}
	return nil
}

// CycleFieldState builds a left/right cycle field over a fixed value list.
func CycleFieldState(id, label string, values []string, current, description string) *FieldState {
	options := make([]FormOption, len(values))
	for i, value := range values {
		options[i] = FormOption{ID: value, Label: value}
	}
	v := StringValue(current)
	return &FieldState{ID: id, Label: label, Description: description, Type: FieldCycle, Value: v, Initial: v, Options: options}
}

// BoolFieldState builds an on/off cycle field. Prefer this over a raw
// CycleFieldState so every boolean toggle in the app reads identically.
func BoolFieldState(id, label string, value bool, description string) *FieldState {
	current := "off"
	if value {
		current = "on"
	}
	f := CycleFieldState(id, label, []string{"on", "off"}, current, description)
	f.Options = []FormOption{{ID: "on", Label: "On"}, {ID: "off", Label: "Off"}}
	f.Style = StyleSwitch
	return f
}

// SegmentedFieldState builds a cycle field painted as inline segments. Use it
// for small, short option sets where seeing every choice beats cycling.
func SegmentedFieldState(id, label string, options []FormOption, current, description string) *FieldState {
	v := StringValue(current)
	return &FieldState{ID: id, Label: label, Description: description, Type: FieldCycle, Value: v, Initial: v, Options: options, Style: StyleSegmented}
}

// NumberFieldState builds a narrow single-line numeric field with a unit.
func NumberFieldState(id, label string, value int, unit, description string) *FieldState {
	f := TextFieldState(id, label, fmt.Sprintf("%d", value), description)
	f.Unit, f.Numeric = unit, true
	return f
}

// BoolValue reads back a BoolFieldState field.
func BoolFieldValue(f *FieldState) bool { return f != nil && f.Value.String() == "on" }

func CheckboxFieldState(id, label string, value bool, description string) *FieldState {
	v := BoolValue(value)
	return &FieldState{ID: id, Label: label, Description: description, Type: FieldCheckbox, Value: v, Initial: v}
}

// ToggleFieldState builds an explicit Yes/No cycle field for settings where
// the bare on/off wording would be ambiguous.
func ToggleFieldState(id, label string, value bool, description string) *FieldState {
	current := "no"
	if value {
		current = "yes"
	}
	f := CycleFieldState(id, label, []string{"yes", "no"}, current, description)
	f.Options = []FormOption{{ID: "yes", Label: "Yes"}, {ID: "no", Label: "No"}}
	f.Style = StyleSwitch
	return f
}

// ToggleFieldValue reads back a ToggleFieldState field. A missing field reads
// as No so absent rows never silently enable behavior.
func ToggleFieldValue(f *FieldState) bool { return f != nil && f.Value.String() == "yes" }

// TriStateFieldState builds a three-option cycle for optional booleans: the
// concrete default (defaultLabel, e.g. "On (default)"), On, and Off. A nil
// value means the default applies; the label always states what the default
// actually is.
func TriStateFieldState(id, label, defaultLabel string, value *bool, description string) *FieldState {
	options := []FormOption{
		{ID: "default", Label: defaultLabel},
		{ID: "on", Label: "On"},
		{ID: "off", Label: "Off"},
	}
	current := "default"
	if value != nil {
		current = "off"
		if *value {
			current = "on"
		}
	}
	v := StringValue(current)
	return &FieldState{ID: id, Label: label, Description: description, Type: FieldCycle, Value: v, Initial: v, Options: options}
}

// TriStateFieldValue reads back a TriStateFieldState; nil means default.
func TriStateFieldValue(f *FieldState) *bool {
	if f == nil {
		return nil
	}
	switch f.Value.String() {
	case "on":
		on := true
		return &on
	case "off":
		off := false
		return &off
	}
	return nil
}

// TriBool reads back a tri-state value ("default"/"on"/"off") as *bool.
func TriBool(value string) *bool {
	switch value {
	case "on":
		on := true
		return &on
	case "off":
		off := false
		return &off
	}
	return nil
}

// SelectFieldState builds a dropdown select field.
func SelectFieldState(id, label, value string, options []FormOption, description string) *FieldState {
	v := StringValue(value)
	return &FieldState{ID: id, Label: label, Description: description, Type: FieldSelect, Value: v, Initial: v, Options: options}
}

// SeparatorFieldState builds a labeled section divider row.
func SeparatorFieldState(id, label string) *FieldState {
	return &FieldState{ID: id, Label: label, Type: FieldSeparator}
}

// SectionFieldState starts a collapsed group that can include plain topic separators.
func SectionFieldState(id, label, description string) *FieldState {
	return &FieldState{ID: id, Label: label, Description: description, Type: FieldNav, Target: ActionToggleSection}
}

// SpacerFieldState builds a blank, unfocusable row.
func SpacerFieldState(id string) *FieldState {
	return &FieldState{ID: id, Type: FieldSpacer}
}

// ModelFieldState offers catalog choices and exact, unlisted model IDs.
func ModelFieldState(id, label, value string, options []FormOption, description string) *FieldState {
	f := SelectFieldState(id, label, value, options, description)
	f.AllowCustomValue = true
	f.Placeholder = "Choose or enter a model ID"
	return f
}

// ThinkingFieldState builds a thinking-level cycle field over types.ThinkingLevels
// with the standard "Provider default" placeholder.
func ThinkingFieldState(id, current, description string) *FieldState {
	f := CycleFieldState(id, "Thinking level", conversation.ThinkingLevels, current, description)
	f.Placeholder = "Provider default"
	return f
}

// SpeedLabel names a role-level processing speed ("fast" → "Fast"). It is
// the one label authority for Settings, session settings and indicators.
func SpeedLabel(tier string) string {
	switch tier {
	case "standard":
		return "Standard"
	case "fast":
		return "Fast"
	case "ultrafast":
		return "Ultrafast"
	case "flex":
		return "Flex"
	case "priority":
		return "Priority"
	case "":
		return ""
	}
	return strings.ToUpper(tier[:1]) + tier[1:]
}

// SpeedOptions builds the shared Speed choices: the inherited option, then the
// speeds the connection can send. A saved speed outside them stays visible and
// says what it does, so a choice never changes silently: currentSends names
// the speed it sends ("Priority (Fast)"), or "" when it is not offered.
func SpeedOptions(inherit FormOption, choices []string, current, currentSends string) []FormOption {
	options := make([]FormOption, 0, len(choices)+2)
	options = append(options, inherit)
	for _, tier := range choices {
		options = append(options, FormOption{ID: tier, Label: SpeedLabel(tier)})
		if tier == current {
			current = ""
		}
	}
	switch {
	case current == "":
	case currentSends != "" && currentSends != current:
		options = append(options, FormOption{ID: current, Label: SpeedLabel(current) + " (" + SpeedLabel(currentSends) + ")"})
	default:
		options = append(options, FormOption{ID: current, Label: SpeedLabel(current) + " (not offered)"})
	}
	return options
}

// ModelOptions keeps searchable text independent of font and terminal width.
func ModelOptions(models []setting.ModelEntry) []FormOption {
	options := make([]FormOption, 0, len(models))
	columns := &modelColumns{}
	var hasDetails bool
	for _, model := range models {
		label := model.Name
		if label == "" {
			label = model.ID
		}
		row := modelChoice{columns: columns}
		var details []string
		if label != model.ID {
			row.id = model.ID
		}
		if model.ContextWindow > 0 && model.MaxContextWindow > model.ContextWindow {
			details = append(details, rendering.FormatWindow(model.ContextWindow)+" default", rendering.FormatWindow(model.MaxContextWindow)+" max")
			row.context = rendering.FormatWindow(model.ContextWindow) + "/" + rendering.FormatWindow(model.MaxContextWindow)
		} else if model.ContextWindow > 0 {
			row.context = rendering.FormatWindow(model.ContextWindow)
			details = append(details, row.context+" ctx")
		}
		if model.MaxOutput > 0 {
			row.output = rendering.FormatWindow(model.MaxOutput)
			details = append(details, row.output+" output")
		}
		for i, rate := range [...]float64{model.InputPrice, model.OutputPrice, model.CacheReadPrice} {
			details = row.addRate(details, i, rate, model.ListedPrices && i < 2)
		}
		details = append(details, row.setCapabilities(model)...)
		columns.measure(label, row)
		hasDetails = hasDetails || len(details) != 0
		options = append(options, FormOption{
			ID: model.ID, Label: label, Detail: strings.Join(details, TableSep), model: &row,
		})
	}
	// A names-only response is an ordinary select, not an empty table.
	if !hasDetails {
		for i := range options {
			options[i].model = nil
		}
	}
	return options
}

// EffortLabel is a thinking effort as a person reads it.
func EffortLabel(level string) string {
	switch level {
	case "", "default":
		return "Default"
	case "xhigh":
		return "Extra high"
	}
	return strings.ToUpper(level[:1]) + level[1:]
}
