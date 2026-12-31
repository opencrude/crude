package workspace

import (
	"context"
	"errors"
	"testing"

	"crude/agent/session"
	"crude/types/insight"
	"crude/types/setting"
)

func TestQuietRejectsDelayedPreloadButNotExplicitEnsure(t *testing.T) {
	setTestHome(t)
	w := NewWorkspace(t.TempDir(), "history-model", "tester", setting.Settings{}, nopLogger{})
	defer w.Close()
	app := setting.App{LocalHistory: setting.LocalHistory{Enabled: "off"}}
	w.SetAppDefaults(app)
	cfg := historyE2EConfig("http://127.0.0.1:1")
	prof := cfg.Agents.Profiles[cfg.Agents.ActiveProfile]
	prof.Categories[session.CategoryErrand] = session.CategoryConfig{Inherit: session.InheritMain}
	cfg.Agents.Profiles[cfg.Agents.ActiveProfile] = prof
	w.SetBackendConfig(cfg, t.TempDir())
	w.SetEventSender(&historyE2ESender{events: make(chan historyE2EEvent, 1024)})
	p := w.ErrandPolicy()
	op, err := w.PrepareAutomaticErrandSession(p.Generation)
	if err != nil {
		t.Fatal(err)
	}
	app.Agents.ErrandQuiet = new(true)
	w.SetAppDefaults(app)
	quiet := w.ErrandPolicy()
	if !quiet.Quiet || quiet.Generation == p.Generation {
		t.Fatal(quiet)
	}
	if _, err = w.PrepareAutomaticErrandSession(quiet.Generation); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	app.Agents.ErrandQuiet = nil
	w.SetAppDefaults(app)
	if out := op.Run(t.Context()); !errors.Is(out.Err, context.Canceled) || w.ErrandAgentID() != "" || w.WorkspaceDB.Setting(workspaceErrandSessionKey) != "" {
		t.Fatal(out.Err)
	}
	app.Agents.ErrandQuiet = new(true)
	w.SetAppDefaults(app)
	explicit := w.EnsureErrandSession()
	if explicit.Error != "" || explicit.OrchID == "" || w.ErrandAgentID() != explicit.OrchID {
		t.Fatal(explicit)
	}
}

func TestQuietReviewPreservesMissingToolsAndDecisionHistory(t *testing.T) {
	w, owner, _, client := setupServiceFixture(t)
	ctx := t.Context()
	before := w.ErrandPolicy()
	old := setupReview(t, owner, client)
	if !old.NeedsDecision {
		t.Fatal(old)
	}
	app := w.EffectiveAppSettings()
	app.Agents.ErrandQuiet = new(true)
	w.publishErrandPolicy(app)
	if got := setupReview(t, owner, client); got.ID != "" || len(got.Review.Items) != 0 || got.NeedsDecision || got.Message != "" {
		t.Fatal(got)
	}
	if owner.pending[old.ID] == nil {
		t.Fatal("lost an outstanding decision")
	}
	explicit, err := owner.Review(ctx, client, insight.ProjectToolSetupRequest{Explicit: true})
	if err != nil || !explicit.NeedsDecision || len(explicit.Review.Items) == 0 {
		t.Fatal(explicit, err)
	}
	app.Agents.ErrandQuiet = nil
	app.Agents.ErrandProjectOffers = new(false)
	w.publishErrandPolicy(app)
	if got := setupReview(t, owner, client); got.NeedsDecision {
		t.Fatal(got)
	}
	app.Agents.ErrandProjectOffers = nil
	w.publishErrandPolicy(app)
	if got, err := owner.Review(ctx, client, insight.ProjectToolSetupRequest{ErrandGeneration: before.Generation}); err != nil || got.NeedsDecision {
		t.Fatal(got, err)
	}
	restored := setupReview(t, owner, client)
	if !restored.NeedsDecision || restored.Quiet || len(restored.Review.Items) != len(old.Review.Items) {
		t.Fatal(restored)
	}
	app.Agents.ErrandQuiet = new(true)
	w.publishErrandPolicy(app)
	if result, err := owner.Decide(ctx, client, "decline", old.ID, nil); err != nil || result.DecisionID == "" {
		t.Fatal("could not answer the original preview", result, err)
	}
	app.Agents.ErrandQuiet = nil
	w.publishErrandPolicy(app)
	if got := setupReview(t, owner, client); got.NeedsDecision {
		t.Fatal("forgot the person's choice", got)
	}
}
