package settingspages

import (
	"crude/tui/ui"
	"crude/types/setting"
)

const (
	fieldErrandQuiet  = "errand-quiet"
	fieldErrandOffers = "errand-offers"
	fieldErrandLooks  = "ask-errand"
)

// errandFields are the switches for what Errand does without a request. The
// Errand menu has the same ones for the open project. Quiet pauses all of it and
// keeps the choices.
func (m *Model) errandFields(lsp setting.LSP) []*ui.FieldState {
	policy := setting.ResolveErrandPolicy(setting.App{Agents: *m.agents, LSP: lsp})
	scope := "in this project"
	if m.Scope() == setting.ScopeApplication {
		scope = "in every project"
	}
	return append([]*ui.FieldState{
		ui.SeparatorFieldState("errand-work", "What Errand does on its own"),
		ui.BoolFieldState(fieldErrandQuiet, "Quiet "+scope, policy.Quiet, "Errand does nothing on its own. It still answers when you ask."),
		ui.BoolFieldState(fieldErrandOffers, "Offer missing tools", policy.ProjectOffers, "Errand looks at a new project and offers the tools that it needs."),
		ui.BoolFieldState(fieldErrandLooks, "Look into tool problems", policy.Investigation, "Errand finds out why a tool fails, and asks you before it changes anything."),
	}, m.predictionFields(m.layerBase.Prediction)...)
}

func (m *Model) collectErrand(agents *setting.Agents) {
	if quiet := m.fieldAt(catErrandPage, fieldErrandQuiet); quiet != nil {
		agents.ErrandQuiet = new(ui.BoolFieldValue(quiet))
	}
	if offers := m.fieldAt(catErrandPage, fieldErrandOffers); offers != nil {
		agents.ErrandProjectOffers = new(ui.BoolFieldValue(offers))
	}
}
