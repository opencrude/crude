package setting

// ModelSwitchMode controls the context sent after a model or connection change.
type ModelSwitchMode string

// The model switch modes are independent of ordinary automatic compaction.
const (
	ModelSwitchAsk     ModelSwitchMode = "ask"
	ModelSwitchCompact ModelSwitchMode = "compact"
	ModelSwitchKeep    ModelSwitchMode = "keep"
)

// OrDefault asks when no recognized explicit choice was saved.
func (mode ModelSwitchMode) OrDefault() ModelSwitchMode {
	if mode == ModelSwitchCompact || mode == ModelSwitchKeep {
		return mode
	}
	return ModelSwitchAsk
}
