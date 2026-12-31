package setting

import (
	"encoding/json"
	"testing"
)

func TestErrandPolicyInheritanceAndChoices(t *testing.T) {
	app := App{}
	defaults := ResolveErrandPolicy(MergeAppWorkspace(app, WorkspaceOverrides{}))
	if defaults.Quiet || !defaults.ProjectOffers || !defaults.Investigation || defaults.SuggestionMode() != PredictionOff {
		t.Fatal(defaults)
	}
	app.Agents.ErrandQuiet = new(true)
	app.Agents.ErrandProjectOffers = new(false)
	inherited := ResolveErrandPolicy(MergeAppWorkspace(app, WorkspaceOverrides{}))
	if !inherited.Quiet || inherited.ProjectOffers {
		t.Fatal(inherited)
	}
	ws := WorkspaceOverrides{Agents: json.RawMessage(`{"errand_quiet":false,"errand_project_offers":true}`)}
	effective := MergeAppWorkspace(app, ws)
	if got := ResolveErrandPolicy(effective); got != defaults {
		t.Fatal(got)
	}
	if !*app.Agents.ErrandQuiet || *app.Agents.ErrandProjectOffers {
		t.Fatal("workspace changed app")
	}
	effective.Prediction = WorkspacePrediction{Mode: PredictionType, HourlyTokenLimit: 500}
	effective.Agents.ErrandQuiet = new(true)
	policy := ResolveErrandPolicy(effective)
	if policy.SuggestionMode() != PredictionAsk || effective.Prediction.Mode != PredictionType {
		t.Fatal(policy)
	}
	rows := policy.Activities()
	if len(rows) != 3 {
		t.Fatal(rows)
	}
	for n, id := range []string{"project_offers", "investigation", "suggestions"} {
		if rows[n].ID != id || !rows[n].Enabled || rows[n].Effective || rows[n].Path == "" {
			t.Fatal(rows)
		}
	}
	policy.Quiet = false
	for _, a := range policy.Activities() {
		if !a.Effective {
			t.Fatal(a)
		}
	}
}
