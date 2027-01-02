package setting

import (
	"strconv"
	"strings"

	"crude/agent/provider"
	"crude/types/usertext"
)

// Compaction says how Crude makes a long chat short, for every agent without a
// choice of its own. An empty field is the default.
type Compaction struct {
	// Writer is who writes the summary: CompactionNativeThenErrand (empty),
	// CompactionNative or CompactionErrand. An account can choose for itself.
	Writer string `json:"writer,omitempty"`
	// Manual is CompactionManualAutomatic when Writer also decides who writes a
	// summary that the person asks for. Otherwise Errand does.
	Manual string `json:"manual,omitempty"`
	// Percent is when Crude compacts, as Category.ContextCompactionPercent.
	Percent *int `json:"percent,omitempty"`
	// KeepTokens is how much old text stays word for word, as
	// Category.ContextRetentionTokens. Zero explicitly selects adaptive sizing.
	KeepTokens *int `json:"keep_tokens,omitempty"`
	// Each of these is "off" or empty, which is on. Prepare writes a summary
	// while the agent works, ErrandAfterWork compacts the workspace Errand when
	// its work ends, and WorkRecord adds the exact files, commands and Git state.
	Prepare         string `json:"prepare,omitempty"`
	ErrandAfterWork string `json:"errand_after_work,omitempty"`
	WorkRecord      string `json:"work_record,omitempty"`
}

// The explicit choices of Compaction. An account has the same writers.
const (
	CompactionNativeThenErrand = provider.CompactionProviderFirst
	CompactionNative           = provider.CompactionProviderOnly
	CompactionErrand           = provider.CompactionErrandOnly
	CompactionManualAutomatic  = "automatic"
	CompactionPartOff          = "off"
)

// Clone returns a copy that shares no values.
func (c Compaction) Clone() Compaction {
	c.Percent, c.KeepTokens = cloneIntSetting(c.Percent), cloneIntSetting(c.KeepTokens)
	return c
}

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
