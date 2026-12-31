package setting

// ErrandPolicy is the workspace's immutable projection of voluntary background
// work. The three choices remain intact while Quiet temporarily masks them.
type ErrandPolicy struct {
	Generation    uint64
	Quiet         bool
	ProjectOffers bool
	Investigation bool
	Suggestions   EditorPredictionMode
}

// ErrandActivity describes an automatic origin and the setting that owns it.
// Enabled is the choice before Quiet. Effective includes the quiet switch.
type ErrandActivity struct {
	ID, Path           string
	Enabled, Effective bool
}

// ResolveErrandPolicy takes an effective workspace projection, not raw grants.
func ResolveErrandPolicy(s App) ErrandPolicy {
	return ErrandPolicy{
		Quiet:         s.Agents.ErrandQuiet != nil && *s.Agents.ErrandQuiet,
		ProjectOffers: s.Agents.ErrandProjectOffers == nil || *s.Agents.ErrandProjectOffers,
		Investigation: s.LSP.ErrandInvestigates(),
		Suggestions:   NormalizeWorkspacePrediction(s.Prediction).Mode,
	}
}

// SuggestionMode never grants consent. Only automatic typing falls back to
// the existing on-request mode; Off and Ask remain unchanged.
func (p ErrandPolicy) SuggestionMode() EditorPredictionMode {
	if p.Quiet && p.Suggestions == PredictionType {
		return PredictionAsk
	}
	return p.Suggestions
}

// AllowsProjectOffer checks an automatic review at admission or dispatch.
// Zero means the caller is capturing the current generation at admission.
func (p ErrandPolicy) AllowsProjectOffer(generation uint64) bool {
	return !p.Quiet && p.ProjectOffers && (generation == 0 || p.Generation == generation)
}

// AllowsTyping checks a suggestion triggered without a direct request.
func (p ErrandPolicy) AllowsTyping(generation uint64) bool {
	return p.SuggestionMode() == PredictionType && (generation == 0 || p.Generation == generation)
}

// Activities returns independent rows in stable order. No peer work, mandatory
// maintenance, trust, server state or review authority is an automatic origin.
func (p ErrandPolicy) Activities() []ErrandActivity {
	return []ErrandActivity{
		{ID: "project_offers", Path: "agents.errand_project_offers", Enabled: p.ProjectOffers, Effective: p.AllowsProjectOffer(0)},
		{ID: "investigation", Path: "lsp.ask_errand", Enabled: p.Investigation, Effective: p.Investigation && !p.Quiet},
		{ID: "suggestions", Path: "prediction.mode", Enabled: p.Suggestions == PredictionType, Effective: p.AllowsTyping(0)},
	}
}
