package viewmodel

import (
	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/activitybar"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/ui"
	"crude/tui/window"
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
	pages            []*settingsui.WorkspaceSettingsSurface
	tabs             map[window.TabID]*settingsui.WorkspaceSettingsSurface
	working          window.TabID
	workingGroup     window.GroupID
	last             *settingsui.WorkspaceSettingsSurface
	returnView       activitybar.View
	returnSidebar    bool
	returnRail       bool
	emptySidebar     []ui.ListItem
	nextPage         uint64
	nextTab          uint64
	saves            map[uint64]*settingsui.Model
	preview          *settingsui.WorkspaceSettingsSurface
	recipients       map[*settingsui.WorkspaceSettingsSurface]settingsRecipient
}
