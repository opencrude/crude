package settingspages

import (
	"crude/tui/fileicons"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/setting"
)

// fieldUsageRing turns the Errand star's plan usage ring on or off.
const fieldUsageRing = "usage-ring"

// usageRingField is application-only: the ring reads account usage for the
// whole window, like the pinned account.
func (m *Model) usageRingField(current setting.UI) *ui.FieldState {
	return m.applicationToggle(fieldUsageRing, "Usage ring", current.ShowUsageRingOrDefault(),
		"Show the plan usage that is left as a ring around the Errand star. When off, Crude does not read usage for the star.")
}

func appearanceForm(appearance setting.Theme, uiSettings setting.UI, usageRing *ui.FieldState) *ui.FormModel {
	placement := "off"
	if uiSettings.SettingsWindow != nil && *uiSettings.SettingsWindow {
		placement = "on"
	}
	fields := []*ui.FieldState{
		ui.CycleFieldState("preset", "Theme", append([]string(nil), theme.AllPresetNames...), appearance.Preset, "Set the window theme."),
		ui.SeparatorFieldState("workspace-tree", "File tree"),
		ui.BoolFieldState("show-icons", "File icons", uiSettings.ShowIconsOrDefault(), "Show file-type icons beside names."),
		ui.BoolFieldState("nerd-font", "Nerd Font icons", fileicons.NerdFont(uiSettings.UseNerdFont), "Use extended icon glyphs. Turn on only if your terminal font is a Nerd Font."),
		ui.BoolFieldState("show-hidden", "Hidden files", uiSettings.ShowHiddenFilesOrDefault(), "Include dotfiles in the workspace tree."),
		ui.BoolFieldState("git-status", "Git status", uiSettings.ShowGitStatusOrDefault(), "Mark changed files in the tree."),
		ui.BoolFieldState("diagnostics", "Problems", uiSettings.ShowDiagnosticsOrDefault(), "Mark files that have language diagnostics."),
		ui.SeparatorFieldState("workspace-chrome", "Layout"),
		ui.SegmentedFieldState("settings-window", "Open Settings in", []ui.FormOption{{ID: "off", Label: "Tabs"}, {ID: "on", Label: "Window"}}, placement, "Choose tabs or one window. This applies the next time you open Settings."),
		ui.SegmentedFieldState("context-help", "Shortcut hints", []ui.FormOption{{ID: "compact", Label: "Compact"}, {ID: "expanded", Label: "Expanded"}, {ID: "off", Label: "Off"}}, defaultString(uiSettings.ContextHelp, "compact"), "Choose how much help the footer shows. In Settings, F1 reads the field description."),
		ui.NumberFieldState("sidebar-width", "Sidebar width", uiSettings.SidebarWidth, "columns", "Width of the file and workspace navigation sidebar."),
		usageRing,
		ui.SeparatorFieldState("frame", "Window margins"),
		liveFramePadField("frame-top", "Top", "rows", appearance.PadTopOrDefault(), "Blank rows above the header. Changes preview immediately. Phones with touch use no margins."),
		liveFramePadField("frame-bottom", "Bottom", "rows", appearance.PadBottomOrDefault(), "Blank rows below the status bar. Changes preview immediately. Phones with touch use no margins."),
		liveFramePadField("frame-left", "Left", "columns", appearance.PadLeftOrDefault(), "Blank columns left of the activity rail. Changes preview immediately. Phones with touch use no margins."),
		liveFramePadField("frame-right", "Right", "columns", appearance.PadRightOrDefault(), "Blank columns right of the content. Changes preview immediately. Phones with touch use no margins."),
		ui.SeparatorFieldState("right-to-left-text", "Right-to-left text"),
		ui.SegmentedFieldState("right-to-left", "Arrange", []ui.FormOption{
			{ID: setting.RightToLeftAuto, Label: "Automatic"},
			{ID: setting.RightToLeftArrange, Label: "Join letters"},
			{ID: setting.RightToLeftUnjoined, Label: "Separate letters"},
			{ID: setting.RightToLeftTerminal, Label: "Terminal"},
		}, uiSettings.RightToLeftOrDefault(), "Crude puts right-to-left text in reading order. Automatic lets Konsole do this itself. Use Separate letters if your font shows boxes. Use Terminal only if your terminal puts this text in order itself."),
		ui.SegmentedFieldState("caret-movement", "Arrow keys", []ui.FormOption{
			{ID: setting.CaretMovementVisual, Label: "Move on screen"},
			{ID: setting.CaretMovementLogical, Label: "Follow text order"},
		}, uiSettings.CaretMovementOrDefault(), "In right-to-left text, Left and Right move the caret to the next cell on that side, or to the next character in the text."),
		ui.SeparatorFieldState("palette", "Palette"),
	}
	return formModel(append(fields, appearanceColorFields(appearance.Preset, appearance)...)...)
}

func (m *Model) collectFileTree(cfg *setting.UI) {
	cfg.ShowHiddenFiles = m.appearanceChoice("show-hidden", cfg.ShowHiddenFiles, cfg.ShowHiddenFilesOrDefault())
	cfg.ShowIcons = m.appearanceChoice("show-icons", cfg.ShowIcons, cfg.ShowIconsOrDefault())
	cfg.UseNerdFont = m.appearanceChoice("nerd-font", cfg.UseNerdFont, fileicons.NerdFont(cfg.UseNerdFont))
	cfg.ShowGitStatus = m.appearanceChoice("git-status", cfg.ShowGitStatus, cfg.ShowGitStatusOrDefault())
	cfg.ShowDiagnostics = m.appearanceChoice("diagnostics", cfg.ShowDiagnostics, cfg.ShowDiagnosticsOrDefault())
}

func (m *Model) appearanceChoice(field string, stored *bool, initial bool) *bool {
	if value := m.value(catAppearance, field) == "on"; value != initial {
		return &value
	}
	return stored
}
