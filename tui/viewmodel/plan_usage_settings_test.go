package viewmodel

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/internal/providersim"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/ui"
)

// A signed-in ChatGPT account shows its plan usage in its editor, and the
// user can spend a usage reset after a confirmation. The journey runs through
// the connected core, which holds the sign-in, to the simulated ChatGPT
// backend's plan routes.
func TestChatGPTAccountEditorShowsPlanUsageAndRedeemsReset(t *testing.T) {
	server := providersim.New(t, providersim.WithPlan(providersim.Plan{
		Type:    "plus",
		Windows: []providersim.PlanWindow{{UsedPercent: 42, Length: 5 * time.Hour, ResetsIn: 2 * time.Hour}, {UsedPercent: 10, Length: 7 * 24 * time.Hour, ResetsIn: 72 * time.Hour}},
		Credits: "12.5",
		Resets:  []providersim.PlanReset{{ID: "rc_late", ExpiresIn: 240 * time.Hour}, {ID: "rc_soon", ExpiresIn: 48 * time.Hour}},
	}))
	runtime := remoteJourneyRuntimeConfig(t, server.BaseURL(providersim.Codex), func(cfg *session.Config) {
		connection := provider.DefaultTemplates()["chatgpt"]
		connection.ProviderURL = server.BaseURL(providersim.Codex)
		cfg.Accounts["plan"] = provider.Account{ID: "plan", ProviderID: "chatgpt", Label: "Personal", Connection: connection,
			OAuth: &provider.OAuthCredentials{AccessToken: "plan-token", RefreshToken: "refresh", AccountID: "acct_1", ExpiresAt: time.Now().Add(time.Hour).Unix()}}
	})
	shell := newRemoteJourneyShell(t, runtime, t.TempDir())
	app := shell.app
	app.openApplicationAccounts()
	parent := app.overlayHost.Window(ui.OverlayWorkspaceSettings)
	body := app.settingsSurface(parent)
	model := body.Model()
	body.ShowAccounts()
	model.SelectAccountForTest("plan")
	// The host applies an action's invalidation as the window does.
	paint := func() string {
		t.Helper()
		if frame, ok := parent.Content.(*ui.WindowFrameWidget); ok {
			frame.Host().MarkLayout()
		}
		parent.MarkContentDirty()
		return ansi.Strip(app.View().RenderContent())
	}

	open := body.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.edit"})
	if got := model.ValueForTest(model.SelectedCategory(), "plan-summary"); got != "Reading plan usage…" {
		t.Fatalf("the editor does not say that it reads plan usage: %q", got)
	}
	runAppCommand(t, app, open.Cmd)
	// The plan rows follow Authentication; the keyboard scrolls the form to
	// them as a person would.
	screen := paint()
	for range 30 {
		if strings.Contains(screen, "Usage resets") {
			break
		}
		app.Update(tea.KeyPressMsg{Code: tea.KeyDown})
		screen = paint()
	}
	for _, want := range []string{"Plus · read at", "5-hour limit", "42% used · resets ", "Weekly limit", "10% used · resets on", "12.5", "2 available · next expires on", "Refresh usage", "Use usage reset"} {
		if !strings.Contains(screen, want) {
			t.Fatalf("plan usage does not show %q:\n%s", want, screen)
		}
	}

	ask := body.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.plan.reset"})
	if ask.Cmd == nil {
		t.Fatal("Use usage reset did not ask for a confirmation")
	}
	prompt, ok := ask.Cmd().(settingsui.PromptMsg)
	if !ok || prompt.PlanReset == nil || prompt.PlanReset.OfferID != "rc_soon" {
		t.Fatalf("the confirmation does not spend the reset that expires first: %+v", prompt.PlanReset)
	}
	app.Update(prompt)
	if screen := paint(); !strings.Contains(screen, "Use one usage reset now?") || !strings.Contains(screen, "expires first") {
		t.Fatalf("the confirmation is not shown:\n%s", screen)
	}
	if len(server.PlanRedeems()) != 0 {
		t.Fatal("a reset was spent before the user confirmed it")
	}
	runAppCommand(t, app, app.activateSettingsPrompt(0))

	redeems := server.PlanRedeems()
	if len(redeems) != 1 || redeems[0].CreditID != "rc_soon" || !strings.HasPrefix(redeems[0].RequestID, "crude-") {
		t.Fatalf("redeem requests = %+v, want one for rc_soon with a request ID", redeems)
	}
	reads := 0
	for _, request := range server.Requests() {
		if request.Path == "/backend-api/wham/usage" {
			reads++
			if request.Violation != "" || request.Header.Get("version") == "" {
				t.Fatalf("plan read is not the Codex client's request: %q, headers %v", request.Violation, request.Header)
			}
		}
	}
	if reads != 2 {
		t.Fatalf("plan usage reads = %d, want a read after the reset", reads)
	}
	screen = paint()
	// The footer announces the result; the editor keeps it as Last reset.
	for _, want := range []string{"The usage reset is used. 2 limits are free again.", "0% used", "1 available"} {
		if !strings.Contains(screen, want) {
			t.Fatalf("the reset result does not show %q:\n%s", want, screen)
		}
	}
	if got := model.ValueForTest(model.SelectedCategory(), "plan-reset-outcome"); got != "Used. 2 limits are free again." {
		t.Fatalf("Last reset = %q", got)
	}
}
