package viewmodel

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/core/shellport"
	"crude/internal/providersim"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/ui"
	"crude/types/accounting"
	"crude/types/setting"
	"crude/workspace"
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
		cfg.AccountManager = provider.NewAccountManager(cfg.Accounts, nil)
	})
	shell := newRemoteJourneyShell(t, runtime, t.TempDir())
	app := shell.app
	app.openApplicationAccounts()
	parent := app.activeSettingsPage()
	body := parent
	model := body.Model()
	body.ShowAccounts()
	model.SelectAccountForTest("plan")
	// The host applies an action's invalidation as the window does.
	paint := func() string {
		t.Helper()
		if frame := settingsHostForTest(app, parent); frame != nil {
			frame.MarkLayout()
		}
		app.markSettingsChanged(parent)
		return ansi.Strip(app.View().RenderContent())
	}

	open := body.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.edit"})
	if got := model.ValueForTest(model.SelectedCategory(), "plan-summary"); got != "Reading plan usage…" {
		t.Fatalf("the editor does not say that it reads plan usage: %q", got)
	}
	runAppCommand(t, app, open.Cmd)
	if left, known := app.planLeft("plan"); !known || left != 58 {
		t.Fatal("the shell did not pick up the account editor's reading")
	}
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
	for _, want := range []string{"Plus · read at", "5-hour limit", "58% left · resets ", "Weekly limit", "90% left · resets on", "12.5", "2 available · next expires on", "Refresh usage", "Use usage reset"} {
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
	if left, known := app.planLeft("plan"); !known || left != 100 {
		t.Fatal("the shell still has the pre-reset quota")
	}
	screen = paint()
	// The footer announces the result; the editor keeps it as Last reset.
	for _, want := range []string{"The usage reset is used. 2 limits are free again.", "100% left", "1 available"} {
		if !strings.Contains(screen, want) {
			t.Fatalf("the reset result does not show %q:\n%s", want, screen)
		}
	}
	if got := model.ValueForTest(model.SelectedCategory(), "plan-reset-outcome"); got != "Used. 2 limits are free again." {
		t.Fatalf("Last reset = %q", got)
	}
}

type usageSettingsCounter struct {
	shellport.Workspace
	reads int
}

func (c *usageSettingsCounter) AppDefaults() setting.App {
	c.reads++
	return c.Workspace.AppDefaults()
}

func TestPlanUsageTicksReuseSettings(t *testing.T) {
	app := newFullTestApp(t)
	ws := wsOf(app)
	ws.RootPath = t.TempDir()
	port := &usageSettingsCounter{Workspace: app.ws}
	app.ws = port
	for _, show := range []bool{true, false} {
		cfg := ws.AppDefaults()
		cfg.UI.ShowUsageRing = &show
		cfg.Accounts = map[string]provider.Account{
			"test": {ID: "test", OAuth: &provider.OAuthCredentials{}, Connection: provider.DefaultTemplates()["chatgpt"]},
		}
		ws.SetAppDefaults(cfg)
		app.syncHeaderUsage()
		reads := port.reads
		start := time.Now()
		for i := range 120 {
			cmd := app.headerUsageTick(start.Add(time.Duration(i) * time.Second))
			if (cmd != nil) != (show && i == 0) {
				t.Fatalf("show=%v tick=%d: unexpected request", show, i)
			}
		}
		if port.reads != reads {
			t.Fatalf("show=%v: ticks copied settings %d times", show, port.reads-reads)
		}
	}
}

func TestHeaderUsageSchedulesReportedResetWithoutAnotherReadLoop(t *testing.T) {
	app := newFullTestApp(t)
	wsOf(app).RootPath = t.TempDir()
	account := &usageAccount{supported: true}
	app.errand.usage = headerUsage{accounts: []*usageAccount{account}, selected: account, initialized: true}
	at := time.Now()
	reset := at.Add(42 * time.Second)
	usage := accounting.PlanUsage{ReadAt: at, Monthly: &accounting.PlanSpend{RemainingPercent: -1},
		Windows: []accounting.PlanWindow{{UsedPercent: 70, ResetsAt: reset}}}
	app.showHeaderUsage(account, usage, false)
	if account.remaining != 30 || !app.errand.usage.next.Equal(reset) {
		t.Fatalf("expected 30%% until %s, got %d%% until %s", reset, account.remaining, app.errand.usage.next)
	}
	if app.headerUsageTick(reset.Add(-time.Millisecond)) != nil || app.headerUsageTick(reset) == nil {
		t.Fatal("the star did not request exactly the due refresh")
	}
	account.cancel()
	usage.ReadAt = reset
	usage.Windows[0].UsedPercent = 0
	app.showHeaderUsage(account, usage, false)
	if account.remaining != 100 || !app.errand.usage.next.After(reset) {
		t.Fatal("a reset already past in the new reply scheduled an immediate check")
	}
}

func TestErrandOAuthUsageMenuAndPin(t *testing.T) {
	owner := &onboardingJourneyOwner{}
	one := providersim.New(t, providersim.WithPlan(providersim.Plan{Type: "plus", Windows: []providersim.PlanWindow{{UsedPercent: 42, Length: 5 * time.Hour, ResetsIn: time.Hour}, {UsedPercent: 12, Length: 7 * 24 * time.Hour, ResetsIn: 24 * time.Hour}}}))
	two := providersim.New(t, providersim.WithPlan(providersim.Plan{Type: "plus", Windows: []providersim.PlanWindow{{UsedPercent: 80, Length: 5 * time.Hour, ResetsIn: time.Hour}}}))
	runtime := remoteJourneyRuntimeConfig(t, one.BaseURL(providersim.Codex), func(cfg *session.Config) {
		for id, label := range map[string]string{"z": "Home", "a": "Work"} {
			conn := provider.DefaultTemplates()["chatgpt"]
			conn.ProviderURL = one.BaseURL(providersim.Codex)
			if id == "a" {
				conn.ProviderURL = two.BaseURL(providersim.Codex)
			}
			cfg.Accounts[id] = provider.Account{ID: id, ProviderID: "chatgpt", Label: label, Connection: conn, OAuth: &provider.OAuthCredentials{AccessToken: "plan-token", RefreshToken: "refresh", AccountID: "acct_" + id, ExpiresAt: time.Now().Add(time.Hour).Unix()}}
		}
	}, func(ws *workspace.Workspace) {
		owner.settings = ws.AppDefaults()
		ws.OnAppPreferencesCommit = owner.preferences
	})
	shell := newRemoteJourneyShell(t, runtime, t.TempDir())
	app := shell.app
	// The star has the plans in a window without the logos at the right edge.
	app.Update(tea.WindowSizeMsg{Width: agentRailShell - 1, Height: 38})
	app.paintShellFrame()
	click := func() {
		r := app.errandRect()
		if r.Empty() {
			t.Fatal("missing star")
		}
		_, cmd := app.Update(tea.MouseClickMsg{X: r.X, Y: r.Y, Button: tea.MouseLeft})
		runAppCommand(t, app, cmd)
		app.paintShellFrame()
	}
	click()
	menu := app.LastContextMenu
	if menu == nil || len(menu.Sections) < 2 || menu.Sections[1].SectionLabel != "Account usage" {
		t.Fatal("missing OAuth section")
	}
	rows := menu.Sections[1].Items
	if len(rows) < 2 || !strings.Contains(rows[0].Label, "Home") || !strings.Contains(rows[0].Detail, "58%") || !strings.Contains(rows[0].Detail, "88%") || !strings.Contains(rows[1].Label, "Work") || !strings.Contains(rows[1].Detail, "20%") {
		t.Fatalf("wrong account order or windows: %+v", rows)
	}
	before := paneJourneyText(app, app.errandRect())
	if len([]rune(strings.TrimSpace(before))) < 3 {
		t.Fatalf("no ring: %q", before)
	}
	chooseWork := func() {
		t.Helper()
		for range 2 {
			app.Update(tea.KeyPressMsg{Code: tea.KeyDown})
		}
		_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		runAppCommand(t, app, cmd, func(v tea.Msg) {
			if res, ok := v.(settingsShortcutResultMsg); ok && res.result.Err != nil {
				t.Fatal(res.result.Err)
			}
		})
		app.paintShellFrame()
	}
	chooseWork()
	if saved, _ := owner.ReadStartupSettings(t.Context()); saved.UI.UsageAccount != "a" || app.ws.AppDefaults().UI.UsageAccount != "a" {
		t.Fatal("pin not saved")
	}
	if errand, _ := app.errandState(); !errand.Metered || errand.Left != 20 {
		t.Fatalf("expected Work's remaining usage, got %+v", errand)
	}
	click()
	if app.LastContextMenu.Sections[1].Items[1].MarkTone != ui.ColorAccent {
		t.Fatal("pin not shown")
	}
	chooseWork()
	if saved, _ := owner.ReadStartupSettings(t.Context()); saved.UI.UsageAccount != "" {
		t.Fatal("unpin not saved")
	}
	if errand, _ := app.errandState(); !errand.Metered || errand.Left != 58 {
		t.Fatalf("expected the first account again, got %+v", errand)
	}
	for _, server := range []*providersim.Server{one, two} {
		var reads int
		for _, request := range server.Requests() {
			switch request.Path {
			case "/backend-api/wham/usage":
				reads++
			case "/backend-api/wham/rate-limit-reset-credits":
				t.Fatal("opening the star fetched reset offers that only Settings shows")
			}
		}
		if reads != 1 {
			t.Fatalf("opening, pinning and reopening the star made %d usage reads per account, want one", reads)
		}
	}
}

func TestErrandUsageFollowsSignInsAndIgnoresOldResults(t *testing.T) {
	app := newFullTestApp(t)
	wsOf(app).RootPath = t.TempDir()
	cfg := app.ws.AppDefaults()
	cfg.Accounts = map[string]provider.Account{
		"key": {ID: "key", Label: "API key", APIKey: "test"},
		"new": {ID: "new", Label: "New provider", OAuth: &provider.OAuthCredentials{}},
	}
	cfg.UI.UsageAccount = "missing"
	wsOf(app).SetAppDefaults(cfg)
	app.syncHeaderUsage()
	s := app.usageSection()
	if len(s.Items) != 1 || s.Items[0].MarkTone != ui.ColorAccent || s.Items[0].Label != "New provider" || strings.TrimSpace(s.Items[0].Mark) != ui.PinIcon.ForFont(app.rootHost.Tokens().NerdFont()) || s.Items[0].Detail != "Not reported" {
		t.Fatalf("unexpected OAuth rows: %+v", s)
	}
	old := app.errand.usage.selected
	cancelled := false
	old.cancel = func() { cancelled = true }
	delete(cfg.Accounts, "new")
	wsOf(app).SetAppDefaults(cfg)
	app.syncHeaderUsage()
	app.applyHeaderUsage(headerUsageResult{account: old, usage: accounting.PlanUsage{LimitReached: true}})
	if errand, _ := app.errandState(); !cancelled || errand.Metered || len(app.usageSection().Items) != 0 || old.remaining != -1 {
		t.Fatal("removed sign-in still affected the header")
	}
	cfg.Accounts["new"] = provider.Account{ID: "new", Label: "New provider", OAuth: &provider.OAuthCredentials{}}
	for _, show := range []bool{false, true, false} {
		cfg.UI.ShowUsageRing = &show
		wsOf(app).SetAppDefaults(cfg)
		app.syncHeaderUsage()
		if selected := app.errand.usage.selected; (selected != nil) != show || selected == old {
			t.Fatalf("usage roster did not follow Appearance: show=%t", show)
		}
	}
}

// With the usage ring off in Appearance, the star has no ring and no OAuth
// usage section, and neither ticks nor opening the menu read usage.
func TestPlanUsageOffStopsEveryHeaderUsageRead(t *testing.T) {
	server := providersim.New(t, providersim.WithPlan(providersim.Plan{Type: "plus", Windows: []providersim.PlanWindow{{UsedPercent: 42, Length: 5 * time.Hour, ResetsIn: time.Hour}}}))
	runtime := remoteJourneyRuntimeConfig(t, server.BaseURL(providersim.Codex), func(cfg *session.Config) {
		conn := provider.DefaultTemplates()["chatgpt"]
		conn.ProviderURL = server.BaseURL(providersim.Codex)
		cfg.Accounts["z"] = provider.Account{ID: "z", ProviderID: "chatgpt", Label: "Home", Connection: conn, OAuth: &provider.OAuthCredentials{AccessToken: "plan-token", RefreshToken: "refresh", AccountID: "acct_z", ExpiresAt: time.Now().Add(time.Hour).Unix()}}
	}, func(ws *workspace.Workspace) {
		settings := ws.AppDefaults()
		settings.UI.ShowUsageRing = new(false)
		ws.SetAppDefaults(settings)
	})
	shell := newRemoteJourneyShell(t, runtime, t.TempDir())
	app := shell.app
	app.Update(tea.WindowSizeMsg{Width: 132, Height: 38})
	app.paintShellFrame()
	if app.ws.AppDefaults().UI.ShowUsageRingOrDefault() {
		t.Fatal("the Appearance choice did not reach the shell")
	}
	for range 3 {
		runAppCommand(t, app, app.headerUsageTick(time.Now().Add(24*time.Hour)))
	}
	if !app.errand.usage.initialized || len(app.errand.usage.accounts) != 0 {
		t.Fatal("disabled usage was not retained as an empty roster")
	}
	r := app.errandRect()
	if r.Empty() {
		t.Fatal("missing star")
	}
	_, cmd := app.Update(tea.MouseClickMsg{X: r.X, Y: r.Y, Button: tea.MouseLeft})
	runAppCommand(t, app, cmd)
	app.paintShellFrame()
	if menu := app.LastContextMenu; menu == nil {
		t.Fatal("the star menu did not open")
	} else {
		for _, section := range menu.Sections {
			if section.SectionLabel == usageSectionLabel {
				t.Fatal("the star menu shows usage with the ring off")
			}
		}
	}
	if errand, _ := app.errandState(); errand.Metered || strings.Contains(errand.Label, "Home") {
		t.Fatalf("the star shows usage with the ring off: %+v", errand)
	}
	for _, request := range server.Requests() {
		if request.Path == "/backend-api/wham/usage" {
			t.Fatal("the header read usage with the ring off")
		}
	}
}

func TestErrandUsageReportsMeterWithoutGuessingPercent(t *testing.T) {
	app := newFullTestApp(t)
	wsOf(app).RootPath = t.TempDir()
	cfg := app.ws.AppDefaults()
	cfg.Accounts = map[string]provider.Account{"key": {ID: "key", ProviderID: "deepseek", Label: "Key", APIKey: "stored", Connection: provider.DefaultTemplates()["deepseek"]}}
	wsOf(app).SetAppDefaults(cfg)
	app.syncHeaderUsage()
	a := app.errand.usage.selected
	if a == nil || !a.supported {
		t.Fatal("no usage entry for the saved key")
	}
	app.showHeaderUsage(a, accounting.PlanUsage{ReadAt: time.Now(), Meters: []accounting.PlanMeter{{Name: "Balance", Remaining: "3.20", Unit: "USD"}}}, false)
	if a.remaining != -1 || !strings.Contains(a.detail, "$3.20") {
		t.Fatal(a.detail)
	}
	cfg.UI.ShowUsageRing = new(false)
	wsOf(app).SetAppDefaults(cfg)
	app.syncHeaderUsage()
	if app.headerUsageTick(time.Now().Add(24*time.Hour)) != nil || len(app.errand.usage.accounts) != 0 {
		t.Fatal("disabled ring started a request")
	}
}
