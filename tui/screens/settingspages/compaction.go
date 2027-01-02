package settingspages

import (
	"cmp"

	"crude/tui/ui"
	"crude/types/setting"
)

const (
	fieldCompactWriter  = "compact-writer"
	fieldCompactManual  = "compact-manual"
	fieldCompactAuto    = "compact-auto"
	fieldCompactAt      = "compact-at"
	fieldCompactPrepare = "compact-prepare"
	fieldCompactErrand  = "compact-errand"
	fieldCompactKeep    = "compact-keep"
	fieldCompactRecord  = "compact-record"
)

// buildCompactionForm is how every agent compacts that has no choice of its own.
func (m *Model) buildCompactionForm(c setting.Compaction) *ui.FormModel {
	keep := c.KeepTokens
	if keep != nil && *keep == 0 {
		keep = nil
	}
	percent := c.Percent
	off := percent != nil && *percent == 0
	if off || percent != nil && *percent == setting.AutomaticCompaction {
		percent = nil
	}
	at := optionalNumberField(fieldCompactAt, "When it is full to", percent, "%",
		"Auto weighs the cost of a long chat against the cost of a summary.", 1, 100)
	at.Disabled = off
	return formModel(
		ui.SeparatorFieldState("compact-who", "Who writes the summary"),
		ui.SegmentedFieldState(fieldCompactWriter, "Written by", []ui.FormOption{
			{ID: setting.CompactionNativeThenErrand, Label: "Native, then Errand"},
			{ID: setting.CompactionNative, Label: "Native only"},
			{ID: setting.CompactionErrand, Label: "Errand only"},
		}, cmp.Or(c.Writer, setting.CompactionNativeThenErrand),
			"Native is the provider's own summary, Errand is Crude's. An account can have its own choice."),
		ui.BoolFieldState(fieldCompactManual, "Errand writes /compact", c.Manual != setting.CompactionManualAutomatic,
			"When you compact a chat yourself. Off uses the choice above."),
		ui.SeparatorFieldState("compact-when", "When"),
		ui.BoolFieldState(fieldCompactAuto, "Compact on its own", !off,
			"Off: only when you ask, or when the chat is too long for the model."),
		at,
		ui.BoolFieldState(fieldCompactPrepare, "Prepare early", c.Prepare != setting.CompactionPartOff,
			"Errand writes the summary while the agent works, so the agent does not wait."),
		ui.BoolFieldState(fieldCompactErrand, "Compact Errand after its work", c.ErrandAfterWork != setting.CompactionPartOff,
			"Keeps the chat of the workspace Errand short."),
		ui.SeparatorFieldState("compact-what", "What stays"),
		optionalNumberField(fieldCompactKeep, "Keep word for word", keep, "tokens",
			"How much of your earlier text stays as it was. Empty keeps what fits.",
			setting.MinContextRetentionTokens, setting.MaxContextRetentionTokens),
		ui.BoolFieldState(fieldCompactRecord, "Add a work record", c.WorkRecord != setting.CompactionPartOff,
			"Crude adds the exact files, commands and Git changes. It costs no model request."),
	)
}

// syncCompaction keeps the limit out of use while Crude does not compact.
func (m *Model) syncCompaction() {
	if at := m.fieldAt(catCompaction, fieldCompactAt); at != nil {
		at.Disabled = m.value(catCompaction, fieldCompactAuto) != "on"
	}
}

func (m *Model) collectCompaction(c *setting.Compaction) {
	form := m.categories[catCompaction].Form
	if form == nil || form.Field(fieldCompactWriter) == nil {
		return
	}
	off := func(id string) string {
		if ui.BoolFieldValue(form.Field(id)) {
			return ""
		}
		return setting.CompactionPartOff
	}
	next := setting.Compaction{
		Writer:  explicitChoice(m.value(catCompaction, fieldCompactWriter), setting.CompactionNativeThenErrand),
		Prepare: off(fieldCompactPrepare), ErrandAfterWork: off(fieldCompactErrand), WorkRecord: off(fieldCompactRecord),
	}
	if !ui.BoolFieldValue(form.Field(fieldCompactManual)) {
		next.Manual = setting.CompactionManualAutomatic
	}
	if value := optionalIntValue(form.Field(fieldCompactAt)); value > 0 {
		next.Percent = &value
	}
	if !ui.BoolFieldValue(form.Field(fieldCompactAuto)) {
		next.Percent = new(0)
	}
	if value := optionalIntValue(form.Field(fieldCompactKeep)); value > 0 {
		next.KeepTokens = &value
	}
	*c = next
}
