package viewmodel

import (
	tea "charm.land/bubbletea/v2"

	"crude/types/setting"
	"crude/types/statuscenter"
)

// settingsFeature holds the Settings prompts, save generation and surface commands.
type settingsFeature struct {
	// lspHealth is the language-server snapshot last given to Settings.
	lspHealth        []statuscenter.LSPServerHealth
	saveGeneration   uint64
	surfaceCommands  []tea.Cmd
	preferencePrompt *preferencePrompt
	prompt           *settingsPromptState
	providerPresets  []setting.ProviderPreset
}
