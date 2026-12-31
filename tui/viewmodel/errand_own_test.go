package viewmodel

import (
	"strings"
	"testing"

	"crude/tui/ui"
)

// Errand's menu has a switch for each thing that it does on its own, and one
// that stops all of them for the project. Quiet keeps the choices.
func TestErrandQuietPausesItsOwnWork(t *testing.T) {
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, "http://127.0.0.1:1"), t.TempDir())
	app := shell.app
	own := func() *ui.ContextMenuState {
		return &ui.ContextMenuState{Sections: []ui.ContextMenuSection{app.errandOwnSection()}}
	}
	press := func(label string, done func() bool) {
		t.Helper()
		menuItem(t, own(), label).Action()
		remoteJourneyUntil(t, []remoteJourneyShell{shell}, done)
	}
	if labels := menuLabels(own()); labels != "[On its own] Offer missing tools Look into tool problems Suggest code as I type Quiet in this project" {
		t.Fatalf("the menu has %s", labels)
	}
	press("Look into tool problems", func() bool { return !app.ws.ErrandPolicy().Investigation })
	press("Quiet in this project", func() bool { return app.ws.ErrandPolicy().Quiet })
	offers, problems := menuItem(t, own(), "Offer missing tools"), menuItem(t, own(), "Look into tool problems")
	if !offers.Disabled || !offers.Checked || offers.Detail != "Paused" || problems.Checked || problems.Detail != "" {
		t.Fatalf("a quiet Errand shows %+v and %+v", offers, problems)
	}
	if policy := app.ws.ErrandPolicy(); policy.AllowsProjectOffer(0) || policy.AllowsTyping(0) {
		t.Fatalf("a quiet Errand still works on its own: %+v", policy)
	}
	press("Quiet in this project", func() bool { return !app.ws.ErrandPolicy().Quiet })
	if policy := app.ws.ErrandPolicy(); !policy.AllowsProjectOffer(0) || policy.Investigation {
		t.Fatalf("the choices did not come back: %+v", policy)
	}
	if !strings.Contains(menuLabels(own()), "Quiet") {
		t.Fatal("the switch is gone")
	}
}
