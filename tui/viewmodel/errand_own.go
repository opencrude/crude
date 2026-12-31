package viewmodel

import (
	"strconv"

	"crude/tui/ui"
	"crude/types/setting"
)

// errandOwnWork names what Errand does without a request, in the order of
// setting.ErrandPolicy.Activities.
var errandOwnWork = map[string]string{
	"project_offers": "Offer missing tools",
	"investigation":  "Look into tool problems",
	"suggestions":    "Suggest code as I type",
}

// errandOwnSection is the one place for everything that Errand does on its own:
// a switch for each kind of work, and one that makes Errand quiet in this
// project. A quiet Errand keeps the choices and still does what a person asks.
func (m *App) errandOwnSection() ui.ContextMenuSection {
	policy := m.ws.ErrandPolicy()
	section := ui.ContextMenuSection{SectionLabel: "On its own"}
	for _, work := range policy.Activities() {
		item := ui.ContextMenuItem{ID: "errand/" + work.ID, Label: errandOwnWork[work.ID], Checked: work.Enabled, Disabled: policy.Quiet,
			Action: func() { m.switchErrandWork(work) }}
		if policy.Quiet && work.Enabled {
			item.Detail = "Paused"
		}
		section.Items = append(section.Items, item)
	}
	quiet, label := !policy.Quiet, "Errand is quiet in this project. It still answers when you ask."
	if policy.Quiet {
		label = "Errand works on its own again."
	}
	section.Items = append(section.Items, m.withMenuIcon(ui.QuietIcon, ui.ContextMenuItem{ID: "errand/quiet", Label: "Quiet in this project", Checked: policy.Quiet,
		Action: func() { m.saveErrandChoice([]string{"agents", "errand_quiet"}, strconv.FormatBool(quiet), label) }}))
	return section
}

// switchErrandWork turns one kind of work on or off for this project.
func (m *App) switchErrandWork(work setting.ErrandActivity) {
	switch work.ID {
	case "project_offers":
		label := "Errand offers the tools that a project misses."
		if work.Enabled {
			label = "Errand offers no tools for this project."
		}
		m.saveErrandChoice([]string{"agents", "errand_project_offers"}, strconv.FormatBool(!work.Enabled), label)
	case "investigation":
		value, label := `"on"`, "Errand looks for the cause when a tool fails."
		if work.Enabled {
			value, label = `"off"`, "Errand does not look into tool problems."
		}
		m.saveErrandChoice([]string{"lsp", "ask_errand"}, value, label)
	case "suggestions":
		mode := setting.PredictionType
		if work.Enabled {
			mode = setting.PredictionAsk // Errand still suggests when asked
		}
		m.chooseSuggestionMode(mode)
	}
}

func (m *App) saveErrandChoice(path []string, value, label string) {
	m.runDetachedAsyncCmd(m.saveSettingsShortcut(setting.ScopeWorkspace, []setting.Edit{{Path: path, After: []byte(value)}}, label, nil, 0))
}
