package setting

import (
	"strconv"
	"strings"

	"crude/types/usertext"
)

// AutomaticCompaction is an explicit choice, independent of the parent scope.
// A missing value inherits; zero disables automatic compaction.
const AutomaticCompaction = -1

// ValidCompactionChoice reports whether a stored value names a supported choice.
func ValidCompactionChoice(value int) bool {
	return value == AutomaticCompaction || (value >= 0 && value <= 100)
}

// ParseCompactionChoice translates the shared field text into a stored choice.
func ParseCompactionChoice(text string) (*int, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, nil
	}
	if strings.EqualFold(text, "auto") {
		value := AutomaticCompaction
		return &value, nil
	}
	value, err := strconv.Atoi(text)
	if err != nil || value == AutomaticCompaction || !ValidCompactionChoice(value) {
		return nil, usertext.InputError("Enter Auto or a number from 0 to 100. Clear the field to inherit.")
	}
	return &value, nil
}

// FormatCompactionChoice leaves an inherited value blank and names Auto
// instead of showing the stored value that represents it.
func FormatCompactionChoice(value *int) string {
	if value == nil {
		return ""
	}
	if *value == AutomaticCompaction {
		return "Auto"
	}
	return strconv.Itoa(*value)
}
