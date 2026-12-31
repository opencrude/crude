package settingspages

import (
	"strconv"
	"strings"

	"crude/tui/ui"
	"crude/types/setting"
)

const fieldWordWrapColumn = "word-wrap-column"

func wrapColumnField(column int) *ui.FieldState {
	field := ui.NumberFieldState(fieldWordWrapColumn, "Wrap at column", column, "columns", "The longest line when Word wrap is on. Leave it empty for the width of the pane.")
	field.Validator = func(value ui.FieldValue) []string {
		if _, err := parseWrapColumn(value.String()); err != nil {
			return []string{"Enter a whole number from 0 to 2147483647."}
		}
		return nil
	}
	return numberOrEmpty(field, column == 0, "Pane width")
}

func parseWrapColumn(value string) (int, error) {
	if strings.TrimSpace(value) == "" {
		return 0, nil
	}
	n, err := strconv.ParseUint(value, 10, 31)
	return int(n), err
}

func (m *Model) invalidWrapColumn() bool {
	field := m.categories[catEditor].Form.Field(fieldWordWrapColumn)
	return field.Dirty && field.HasErrors()
}

// Invalid input is not a typed edit. Preserve it when an unrelated page is
// reset, but discard it when the Editor page itself is reset.
func (m *Model) retainInvalidWrapColumn(next *Model, keep func(setting.Edit) bool) {
	if !m.invalidWrapColumn() || !keep(setting.Edit{Path: []string{"editor", "word_wrap_column"}}) {
		return
	}
	field := next.categories[catEditor].Form.Field(fieldWordWrapColumn)
	field.Value = m.categories[catEditor].Form.Field(fieldWordWrapColumn).Value
	field.Dirty = true
	field.Validate()
}
