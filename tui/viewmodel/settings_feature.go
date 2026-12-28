package viewmodel

import (
	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/activitybar"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/window"
	"crude/types/setting"
	"crude/types/statuscenter"
)

// settingsFeature holds the Settings pages, their tabs, the one Settings
// scope, the sidebar projection and the saves in flight.
type settingsFeature struct {
	fileChoice *settingsui.CertificateFileMsg
	// lspHealth is the language-server snapshot last given to Settings.
	lspHealth        []statuscenter.LSPServerHealth
	saveGeneration   uint64
	surfaceCommands  []tea.Cmd
	preferencePrompt *preferencePrompt
	prompt           *settingsPromptState
	providerPresets  []setting.ProviderPreset
	// scope is the scope every open page shows; the sidebar switch sets it.
	scope setting.Scope
	// Scope requested from the sidebar while a preference write is running.
	scopeAfterWrite setting.Scope
	// closeAfterWrite holds the pages that the person closed during their save.
	closeAfterWrite map[*settingsui.Model]bool
	window          settingsWindow
	// The Settings sidebar borrows the last tool's space. The tool layout
	// already retains its width, search, selection and scroll position.
	priorView   activitybar.View
	priorHidden bool
	pages       []*settingsui.WorkspaceSettingsSurface
	tabs        map[window.TabID]*settingsui.WorkspaceSettingsSurface
	// last is the page the gear and Ctrl+, return to.
	last *settingsui.WorkspaceSettingsSurface
	// nav projects the categories and workspace markers for the sidebar.
	nav         *settingsui.Model
	scopeSwitch *settingsui.ScopeSwitch
	nextPage    uint64
	// saves are the running automatic saves, by save ID. A save settles its
	// page if the page still exists; the stored values apply either way.
	saves      map[uint64]*settingsui.Model
	recipients map[*settingsui.WorkspaceSettingsSurface]settingsRecipient
}
