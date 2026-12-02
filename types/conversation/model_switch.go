package conversation

// ModelSwitchOperation asks how to send a conversation to a different route.
// A tool approval, including an automatic one, cannot decide this request.
const ModelSwitchOperation = "model_switch_context"

// Model switch responses are distinct from the ordinary permission choices.
const (
	ModelSwitchCompact = "model_switch_compact"
	ModelSwitchKeep    = "model_switch_keep"
	ModelSwitchCancel  = "model_switch_cancel"
)

// ModelSwitchChoice reports whether choice belongs to the model switch dialog.
func ModelSwitchChoice(choice string) bool {
	return choice == ModelSwitchCompact || choice == ModelSwitchKeep || choice == ModelSwitchCancel
}
