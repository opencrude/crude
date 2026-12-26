package settingspages

import (
	"crude/tui/ui"
	"crude/types/setting"
)

const fieldReviewModelType = "agent-model_type"

// modelTypeField is the Model type control of Auto Review and memory recall.
// Automatic follows the account's model list.
func modelTypeField(id, value string) *ui.FieldState {
	return ui.SegmentedFieldState(id, "Model type", []ui.FormOption{
		{ID: setting.ModelTypeAutomatic, Label: "Automatic"},
		{ID: setting.ModelTypeChat, Label: "Chat"},
		{ID: setting.ModelTypeDecision, Label: "Decision"},
	}, value, "Automatic reads the account's model list. Other models reply in chat.")
}
