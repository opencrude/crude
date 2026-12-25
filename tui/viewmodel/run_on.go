package viewmodel

import (
	tea "charm.land/bubbletea/v2"

	"crude/internal/termstream"
	"crude/tui/screens/connectionpopover"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/ui"
)

// A browser can run this shell itself or show it from the computer. The
// browser owns the choice (termstream.RunOn); the shell shows it in Settings
// and in the connection details, and asks for a change.

// runsOn is the browser's last report; the zero value offers no choice.
func (m *App) runsOn() termstream.RunOn {
	if m.viewer.hosted == nil {
		return termstream.RunOn{}
	}
	return m.viewer.hosted.RunsOn()
}

func (m *App) showRunOn(model *settingsui.Model) {
	if hosted := m.viewer.hosted; hosted != nil {
		model.SetRunOn(hosted.RunsOn(), hosted.ChooseRunOn)
	}
}

// refreshRunOn shows a new report in the settings pages that are open. The
// connection details read it with their next frame.
func (m *App) refreshRunOn() {
	if hosted := m.viewer.hosted; hosted != nil {
		for _, page := range m.settings.pages {
			page.SetRunOn(hosted.RunsOn(), hosted.ChooseRunOn)
		}
	}
	m.forceFrame()
}

func (m *App) projectRunOn(p *connectionpopover.Projection) {
	state := m.runsOn()
	if state.Choice == "" {
		return
	}
	text, _ := settingsui.RunOnStatus(state)
	p.Detail = "Crude runs   " + text + "\n" + p.Detail
	if !state.Unsupported {
		p.RunOn = runOnLabel(state.Choice)
	}
}

func runOnLabel(choice string) string {
	for _, option := range settingsui.RunOnOptions() {
		if option.ID == choice {
			return option.Label
		}
	}
	return ""
}

func (m *App) openRunOnMenu() tea.Cmd {
	state, hosted := m.runsOn(), m.viewer.hosted
	details := map[string]string{
		termstream.RunOnAuto:     "Best for most",
		termstream.RunOnDevice:   "Smooth on weak data",
		termstream.RunOnComputer: "No download",
	}
	var items []ui.ContextMenuItem
	for _, option := range settingsui.RunOnOptions() {
		items = append(items, ui.ContextMenuItem{ID: option.ID, Label: option.Label, Detail: details[option.ID], Checked: option.ID == state.Choice,
			Action: func() { hosted.ChooseRunOn(option.ID) }})
	}
	menu := ui.QuickMenu("Run Crude on", items...)
	menu.CheckRight = m.phoneChrome()
	return m.openContextMenuPlaced(menu, func(w, h int) (int, int) { return max(0, (m.width-w)/2), max(0, (m.height-h)/3) })
}
