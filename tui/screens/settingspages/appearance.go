package settingspages

import (
	"strings"

	"crude/tui/screens/panelchrome"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/setting"
)

// fieldUsageRing turns the plan usage on or off: the line below each logo at
// the right edge, or the line below Errand without them.
const fieldUsageRing = "usage-ring"

// usageRingField is application-only: the window reads account usage for all
// its workspaces, like the pinned account.
func (m *Model) usageRingField(current setting.UI) *ui.FieldState {
	return m.applicationToggle(fieldUsageRing, "Plan usage", current.ShowUsageRingOrDefault(),
		"A line below each agent at the right edge shows how much of its plan is left. Without that bar, the line is below Errand.")
}

// fieldAgentRail shows or hides the bar at the right edge.
const fieldAgentRail = "agent-rail"

func (m *Model) agentRailField(current setting.UI) *ui.FieldState {
	return m.applicationToggle(fieldAgentRail, "Bar at the right edge", current.ShowAgentRailOrDefault(),
		"It has the accounts that start an agent, MCP servers, background jobs and Notices.")
}

// themeField lists the themes by name: "high-contrast" reads High contrast.
func themeField(current string) *ui.FieldState {
	// A closed list steps with Left and Right. Browsing the open list must
	// not apply or save each theme on the way to the chosen one.
	field := ui.CycleFieldState("preset", "Theme", theme.AllPresetNames, current, "Choose Dusk for softer text or High contrast for stronger text.")
	for i, id := range theme.AllPresetNames {
		name := strings.ReplaceAll(id, "-", " ")
		field.Options[i].Label = strings.ToUpper(name[:1]) + name[1:]
	}
	return field
}

func appearanceForm(appearance setting.Theme, uiSettings setting.UI, nerdFont bool, usageRing, agentRail *ui.FieldState) *ui.FormModel {
	placement := "off"
	if uiSettings.SettingsWindow != nil && *uiSettings.SettingsWindow {
		placement = "on"
	}
	fields := []*ui.FieldState{
		themeField(appearance.Preset),
		ui.SeparatorFieldState("workspace-tree", "File tree"),
		ui.BoolFieldState("show-icons", "File icons", uiSettings.ShowIconsOrDefault(), "Show file-type icons beside names."),
		ui.BoolFieldState("nerd-font", "Nerd Font icons", nerdFont, "Use icons from your terminal or font. Turn this off if you see boxes."),
		ui.BoolFieldState("show-hidden", "Hidden files", uiSettings.ShowHiddenFilesOrDefault(), "Files whose name starts with a dot."),
		ui.BoolFieldState("git-status", "Git changes", uiSettings.ShowGitStatusOrDefault(), "Mark the files that changed."),
		ui.BoolFieldState("diagnostics", "Problems", uiSettings.ShowDiagnosticsOrDefault(), "Mark the files that have errors or warnings."),
		ui.SeparatorFieldState("workspace-chrome", "Layout"),
		ui.SegmentedFieldState("settings-window", "Open Settings in", []ui.FormOption{{ID: "off", Label: "Tabs"}, {ID: "on", Label: "Window"}}, placement, "Used the next time you open Settings."),
		ui.SegmentedFieldState("context-help", "Shortcut hints", []ui.FormOption{{ID: "compact", Label: "Compact"}, {ID: "expanded", Label: "Full"}, {ID: "off", Label: "Off"}}, defaultString(uiSettings.ContextHelp, "compact"), "Keyboard help at the bottom of the window. In Settings, F1 explains a setting."),
		ui.SegmentedFieldState("chat-view", "Chat view", []ui.FormOption{
			{ID: setting.ChatViewAuto, Label: "Automatic"},
			{ID: setting.ChatViewFull, Label: "Full"},
			{ID: setting.ChatViewCompact, Label: "Compact"},
		}, uiSettings.ChatViewOrDefault(), "Compact folds the work of an agent into one line that you can open. Automatic uses it on a phone."),
		ui.NumberFieldState("sidebar-width", "Sidebar width", uiSettings.SidebarWidth, "columns", "The bar with files, agents and workspaces."),
		usageRing,
		agentRail,
		ui.SeparatorFieldState("frame", "Window margins"),
		liveFramePadField("frame-top", "Top", "rows", appearance.PadTopOrDefault(), "Blank rows above the header. A phone has no margins."),
		liveFramePadField("frame-bottom", "Bottom", "rows", appearance.PadBottomOrDefault(), "Blank rows below the status bar. A phone has no margins."),
		liveFramePadField("frame-left", "Left", "columns", appearance.PadLeftOrDefault(), "Blank columns left of the activity rail. A phone has no margins."),
		liveFramePadField("frame-right", "Right", "columns", appearance.PadRightOrDefault(), "Blank columns right of the content. A phone has no margins."),
		ui.SeparatorFieldState("right-to-left-text", "Right-to-left text"),
		ui.SegmentedFieldState("right-to-left", "Letters", []ui.FormOption{
			{ID: setting.RightToLeftAuto, Label: "Automatic"},
			{ID: setting.RightToLeftArrange, Label: "Joined"},
			{ID: setting.RightToLeftUnjoined, Label: "Separate"},
			{ID: setting.RightToLeftTerminal, Label: "Terminal"},
		}, uiSettings.RightToLeftOrDefault(), "For Arabic, Hebrew and Persian. Choose Separate if you see boxes. Choose Terminal only if your terminal puts this text in order itself."),
		ui.SegmentedFieldState("caret-movement", "Arrow keys", []ui.FormOption{
			{ID: setting.CaretMovementVisual, Label: "Move on screen"},
			{ID: setting.CaretMovementLogical, Label: "Follow text order"},
		}, uiSettings.CaretMovementOrDefault(), "What Left and Right do in Arabic, Hebrew and Persian text."),
		ui.SeparatorFieldState("palette", "Palette"),
	}
	return formModel(append(fields, appearanceColorFields(appearance.Preset, appearance)...)...)
}

func (m *Model) collectFileTree(cfg *setting.UI) {
	cfg.ShowHiddenFiles = m.appearanceChoice("show-hidden", cfg.ShowHiddenFiles, cfg.ShowHiddenFilesOrDefault())
	cfg.ShowIcons = m.appearanceChoice("show-icons", cfg.ShowIcons, cfg.ShowIconsOrDefault())
	cfg.UseNerdFont = m.appearanceChoice("nerd-font", cfg.UseNerdFont, m.nerdFont(cfg.UseNerdFont))
	cfg.ShowGitStatus = m.appearanceChoice("git-status", cfg.ShowGitStatus, cfg.ShowGitStatusOrDefault())
	cfg.ShowDiagnostics = m.appearanceChoice("diagnostics", cfg.ShowDiagnostics, cfg.ShowDiagnosticsOrDefault())
}

// nerdFont is what the switch shows without a choice: the icons that this window
// has. A phone draws them with its own font, whatever the terminal check says.
func (m *Model) nerdFont(choice *bool) bool {
	if choice == nil {
		return panelchrome.NerdFont(m.th)
	}
	return *choice
}

func (m *Model) appearanceChoice(field string, stored *bool, initial bool) *bool {
	if value := m.value(catAppearance, field) == "on"; value != initial {
		return &value
	}
	return stored
}
