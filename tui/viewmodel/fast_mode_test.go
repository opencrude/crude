package viewmodel

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/session"
	"crude/internal/providersim"
	"crude/types/setting"
	"crude/types/statuscenter"
	"crude/workspace/agentstate"
	"crude/workspace/subpane"
)

// Exercise the composer's real slash-command route and the painted shell, not
// just the settings helper: feedback and the persistent indicators have
// separate lifetimes.
func TestFastCommandShowsFeedbackAndPersistentIndicators(t *testing.T) {
	app := newFullTestApp(t)
	wsOf(app).Logger = stubLogger{}
	id := addBackendTestOrchestrator(t, app)
	app.switchToAgentView(id)
	app.width, app.height = 120, 32
	app.setFocusInput()

	sendFast := func() {
		t.Helper()
		app.composer.input.SetInput("/fast")
		_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		if cmd == nil {
			t.Fatal("/fast did not schedule a settings save")
		}
		runAppCommand(t, app, cmd)
	}
	paint := func() (string, string) {
		t.Helper()
		app.paintShellFrame()
		return rowText(app, 0), rowText(app, app.height-1)
	}
	header, footer := paint()
	if strings.Contains(header, " fast") || hasSpeedMarker(footer) {
		t.Fatalf("fast indicator present before enabling: %q / %q", header, footer)
	}
	sendFast()
	header, footer = paint()
	if !strings.Contains(header, "test-model fast") || !hasSpeedMarker(footer) || !strings.Contains(footer, "Fast on") {
		t.Fatalf("enabled fast is not visible in header and feedback: %q / %q", header, footer)
	}
	for _, n := range app.ws.Status().Notifications(false) {
		if n.Transient {
			app.ws.Status().Dismiss(n.ID)
		}
	}
	header, footer = paint()
	if !strings.Contains(header, "test-model fast") || !hasSpeedMarker(footer) || !strings.Contains(footer, "Fast") || !strings.Contains(footer, "attach file") {
		t.Fatalf("fast did not remain beside the model and composer hints: %q / %q", header, footer)
	}
	sendFast()
	header, footer = paint()
	if strings.Contains(header, "test-model fast") || !strings.Contains(footer, "Fast off") {
		t.Fatalf("disabled fast still looks enabled or has no feedback: %q / %q", header, footer)
	}
}

func TestFastCommandConnectedShellsAndRequests(t *testing.T) {
	tiers := make(chan string, 2)
	server := providersim.New(t)
	server.Respond(func(r providersim.Request) providersim.Turn {
		var body map[string]any
		if err := json.Unmarshal(r.Raw, &body); err != nil {
			t.Error(err)
			return providersim.Turn{}
		}
		tier, _ := body["service_tier"].(string)
		tiers <- tier
		return simulatedAnswer("ok")
	})
	runtime := remoteJourneyRuntime(t, server.BaseURL(providersim.Chat))
	root := t.TempDir()
	one := newRemoteJourneyShell(t, runtime, root)
	id := remoteJourneyCreate(t, one)
	two := newRemoteJourneyShell(t, runtime, root)
	shells := []remoteJourneyShell{one, two}
	remoteJourneyUntil(t, shells, func() bool { return two.app.AgentView.ActiveID() == id })

	send := func(shell remoteJourneyShell, text string) {
		t.Helper()
		shell.app.composer.input.SetInput(text)
		shell.app.setFocusInput()
		_, cmd := shell.app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		if cmd == nil {
			t.Fatalf("%q produced no command", text)
		}
		runAppCommand(t, shell.app, cmd)
	}
	send(one, "/fast")
	remoteJourneyUntil(t, shells, func() bool {
		for _, shell := range shells {
			owner := shell.app.ws.SessionForAgent(id)
			if owner == nil || owner.Settings.Effective.Speed != (setting.Speed{Tier: "fast"}) {
				return false
			}
		}
		return true
	})
	for _, shell := range shells {
		shell.app.paintShellFrame()
		if row := rowText(shell.app, 0); !strings.Contains(row, "test-model fast") {
			t.Fatalf("connected header did not update: %q", row)
		}
		if row := rowText(shell.app, shell.app.height-1); !strings.Contains(row, "Fast") || !hasSpeedMarker(row) {
			t.Fatalf("connected footer did not update: %q", row)
		}
	}
	// A newly attached shell must reconstruct the same indicator from the core.
	three := newRemoteJourneyShell(t, runtime, root)
	shells = append(shells, three)
	remoteJourneyUntil(t, shells, func() bool {
		owner := three.app.ws.SessionForAgent(id)
		return three.app.AgentView.ActiveID() == id && owner != nil && owner.Settings.Effective.Speed == (setting.Speed{Tier: "fast"})
	})
	three.app.paintShellFrame()
	if row := rowText(three.app, 0); !strings.Contains(row, "test-model fast") {
		t.Fatalf("reattached header lost fast: %q", row)
	}
	send(one, "first request")
	select {
	case tier := <-tiers:
		if tier != "fast" {
			t.Fatalf("enabled request tier = %q", tier)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("enabled request was not sent")
	}
	remoteJourneyUntil(t, shells, func() bool { return one.app.ws.AgentActivity(id).Status.Phase == statuscenter.AgentCompleted })
	send(one, "/fast")
	remoteJourneyUntil(t, shells, func() bool {
		for _, shell := range shells {
			if shell.app.ws.SessionForAgent(id).Settings.Effective.Speed != (setting.Speed{}) {
				return false
			}
		}
		return true
	})
	send(one, "second request")
	select {
	case tier := <-tiers:
		if tier != "" {
			t.Fatalf("disabled request retained tier %q", tier)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("disabled request was not sent")
	}
}

func TestFastCommandUnsupportedConnectionIsNotPresentedAsFast(t *testing.T) {
	runtime := remoteJourneyRuntimeConfig(t, "https://example.invalid/api", func(cfg *session.Config) {
		account := cfg.Accounts["test"]
		account.Connection.APIStandard = "ollama"
		cfg.Accounts["test"] = account
	})
	one := newRemoteJourneyShell(t, runtime, t.TempDir())
	id := remoteJourneyCreate(t, one)
	one.app.composer.input.SetInput("/fast")
	one.app.setFocusInput()
	_, cmd := one.app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, one.app, cmd)
	one.app.paintShellFrame()
	if got := one.app.ws.SessionForAgent(id).Settings.Effective.Speed; got != (setting.Speed{Tier: "fast", State: setting.SpeedUnsupported}) {
		t.Fatalf("unsupported selection = %q", got)
	}
	header, footer := rowText(one.app, 0), rowText(one.app, one.app.height-1)
	if strings.Contains(header, "test-model fast") || !strings.Contains(footer, "Fast unsupported") {
		t.Fatalf("unsupported tier misrepresented: %q / %q", header, footer)
	}
	for _, n := range one.app.ws.Status().Notifications(false) {
		if n.Transient {
			one.app.ws.Status().Dismiss(n.ID)
		}
	}
	one.app.paintShellFrame()
	if row := rowText(one.app, one.app.height-1); !strings.Contains(row, "Fast unsupported") {
		t.Fatalf("unsupported indication disappeared with the notice: %q", row)
	}
}

func TestMissingFastConnectionIsNotGuessedUnsupported(t *testing.T) {
	app := newFullTestApp(t)
	wsOf(app).Logger = stubLogger{}
	id := addBackendTestOrchestrator(t, app)
	app.width, app.height = 120, 32
	app.switchToAgentView(id)
	app.ws.SessionForAgent(id).Settings.Effective.Speed = setting.Speed{Tier: "fast", State: setting.SpeedUnavailable}
	app.paintShellFrame()
	header, footer := rowText(app, 0), rowText(app, app.height-1)
	if strings.Contains(header, "test-model fast") || !strings.Contains(footer, "Fast unavailable") || strings.Contains(footer, "unsupported") {
		t.Fatalf("unresolved connection guessed as supported or unsupported: %q / %q", header, footer)
	}
}

func TestFastIndicatorStaysWithItsRootSession(t *testing.T) {
	app := newFullTestApp(t)
	wsOf(app).Logger = stubLogger{}
	first := addBackendTestOrchestrator(t, app)
	second := addBackendTestOrchestrator(t, app)
	app.width, app.height = 160, 32
	app.switchToAgentView(first)
	runAppCommand(t, app, app.executeSlashCommand("/fast"))
	for _, n := range app.ws.Status().Notifications(false) {
		if n.Transient {
			app.ws.Status().Dismiss(n.ID)
		}
	}
	pane := app.ws.PaneMgr().Ensure("fast-child", subpane.PaneAgent, "child")
	child := agentstate.New("fast-child", pane.Messages, app.ws.Logger())
	app.ws.AgentMgr().AddSubAgent("fast-child", first, "Child", "child-model", "researcher", child)
	for _, agentID := range []string{second, "fast-child"} {
		app.switchToAgentView(agentID)
		app.paintShellFrame()
		header, footer := rowText(app, 0), rowText(app, app.height-1)
		if strings.Contains(header, " fast") || hasSpeedMarker(footer) {
			t.Fatalf("%s borrowed another agent's tier: %q / %q", agentID, header, footer)
		}
	}
	app.switchToAgentView(first)
	app.paintShellFrame()
	if header, footer := rowText(app, 0), rowText(app, app.height-1); !strings.Contains(header, "test-model fast") || !hasSpeedMarker(footer) {
		t.Fatalf("returning to root lost fast: %q / %q", header, footer)
	}
}

// /ultrafast and /flex use the same session override as /fast: each command
// replaces the others, repeating it clears it, and the request carries exactly
// the tier the header and composer guidance show.
func TestSpeedCommandsReplaceEachOtherAndReachTheRequest(t *testing.T) {
	tiers := make(chan string, 4)
	server := providersim.New(t)
	server.Respond(func(r providersim.Request) providersim.Turn {
		var body map[string]any
		if err := json.Unmarshal(r.Raw, &body); err != nil {
			t.Error(err)
			return providersim.Turn{}
		}
		tier, _ := body["service_tier"].(string)
		tiers <- tier
		return simulatedAnswer("ok")
	})
	runtime := remoteJourneyRuntimeConfig(t, server.BaseURL(providersim.Responses), func(cfg *session.Config) {
		account := cfg.Accounts["test"]
		account.Connection.APIStandard = "openai-responses"
		cfg.Accounts["test"] = account
	})
	one := newRemoteJourneyShell(t, runtime, t.TempDir())
	id := remoteJourneyCreate(t, one)
	shells := []remoteJourneyShell{one}
	send := func(text string) {
		t.Helper()
		one.app.composer.input.SetInput(text)
		one.app.setFocusInput()
		_, cmd := one.app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		if cmd == nil {
			t.Fatalf("%q produced no command", text)
		}
		runAppCommand(t, one.app, cmd)
	}
	waitSpeed := func(want setting.Speed) {
		t.Helper()
		remoteJourneyUntil(t, shells, func() bool {
			owner := one.app.ws.SessionForAgent(id)
			return owner != nil && owner.Settings.Effective.Speed == want
		})
	}
	dismiss := func() {
		for _, n := range one.app.ws.Status().Notifications(false) {
			if n.Transient {
				one.app.ws.Status().Dismiss(n.ID)
			}
		}
	}
	request := func(text, want string) {
		t.Helper()
		send(text)
		select {
		case tier := <-tiers:
			if tier != want {
				t.Fatalf("%q sent tier %q, want %q", text, tier, want)
			}
		case <-time.After(8 * time.Second):
			t.Fatalf("%q was not sent", text)
		}
		remoteJourneyUntil(t, shells, func() bool { return one.app.ws.AgentActivity(id).Status.Phase == statuscenter.AgentCompleted })
	}
	paint := func() (string, string) {
		one.app.paintShellFrame()
		return rowText(one.app, 0), rowText(one.app, one.app.height-1)
	}

	send("/ultrafast")
	waitSpeed(setting.Speed{Tier: "ultrafast"})
	if header, footer := paint(); !strings.Contains(header, "test-model ultrafast") || !hasSpeedMarker(footer) || !strings.Contains(footer, "Ultrafast on") {
		t.Fatalf("ultrafast is not visible with its notice: %q / %q", header, footer)
	}
	dismiss()
	if header, footer := paint(); !strings.Contains(header, "test-model ultrafast") || !hasSpeedMarker(footer) || !strings.Contains(footer, "Ultrafast") {
		t.Fatalf("ultrafast did not stay in the header and composer guidance: %q / %q", header, footer)
	}
	request("ultrafast request", "ultrafast")

	send("/flex")
	waitSpeed(setting.Speed{Tier: "flex"})
	if header, footer := paint(); strings.Contains(header, "ultrafast") || !strings.Contains(header, "test-model flex") || !strings.Contains(footer, "Flex on") {
		t.Fatalf("flex did not replace ultrafast: %q / %q", header, footer)
	}
	dismiss()
	if _, footer := paint(); hasSpeedMarker(footer) || !strings.Contains(footer, "Flex · slower") {
		t.Fatalf("flex guidance claims a fast tier or is missing: %q", footer)
	}
	request("flex request", "flex")

	send("/flex")
	waitSpeed(setting.Speed{})
	if header, footer := paint(); strings.Contains(header, "test-model flex") || !strings.Contains(footer, "Flex off") {
		t.Fatalf("repeated /flex did not clear the speed: %q / %q", header, footer)
	}
	request("ordinary request", "")
}

// Chat Completions has no Ultrafast tier. The retained choice must say so and
// must not label the model as ultrafast.
func TestUltrafastOnChatCompletionsIsUnsupported(t *testing.T) {
	one := newRemoteJourneyShell(t, remoteJourneyRuntime(t, "https://example.invalid/v1"), t.TempDir())
	id := remoteJourneyCreate(t, one)
	runAppCommand(t, one.app, one.app.executeSlashCommand("/ultrafast"))
	want := setting.Speed{Tier: "ultrafast", State: setting.SpeedUnsupported}
	if got := one.app.ws.SessionForAgent(id).Settings.Effective.Speed; got != want {
		t.Fatalf("speed = %+v, want %+v", got, want)
	}
	one.app.paintShellFrame()
	if header, footer := rowText(one.app, 0), rowText(one.app, one.app.height-1); strings.Contains(header, "ultrafast") || !strings.Contains(footer, "Ultrafast unsupported") {
		t.Fatalf("unsupported ultrafast misrepresented: %q / %q", header, footer)
	}
}

// Exercise discovery through the authenticated core before sending speed commands.
func TestSpeedCommandsOnChatGPTAccountReachTheRequest(t *testing.T) {
	tiers := make(chan string, 4)
	server := providersim.New(t, providersim.WithModelCatalog(providersim.Codex, providersim.Model{ID: "test-model", ServiceTiers: []string{"priority", "ultrafast"}, DefaultServiceTier: "priority"}))
	server.Respond(func(r providersim.Request) providersim.Turn {
		var body map[string]any
		if err := json.Unmarshal(r.Raw, &body); err != nil {
			t.Error(err)
			return providersim.Turn{}
		}
		tier, _ := body["service_tier"].(string)
		tiers <- tier
		return simulatedAnswer("ok")
	})
	runtime := remoteJourneyRuntimeConfig(t, server.BaseURL(providersim.Codex), func(cfg *session.Config) {
		account := cfg.Accounts["test"]
		account.Connection.APIStandard = "codex"
		cfg.Accounts["test"] = account
	})
	one := newRemoteJourneyShell(t, runtime, t.TempDir())
	id := remoteJourneyCreate(t, one)
	models, err := one.app.ws.PrepareAccountModels("openai", "test", "", "")(t.Context())
	if err != nil || len(models) != 1 || models[0].Tiers == nil {
		t.Fatalf("Codex model listing: %v, %v", models, err)
	}
	shells := []remoteJourneyShell{one}
	send := func(text string) {
		t.Helper()
		one.app.composer.input.SetInput(text)
		one.app.setFocusInput()
		_, cmd := one.app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		if cmd == nil {
			t.Fatalf("%q produced no command", text)
		}
		runAppCommand(t, one.app, cmd)
	}
	waitSpeed := func(want setting.Speed) {
		t.Helper()
		remoteJourneyUntil(t, shells, func() bool {
			owner := one.app.ws.SessionForAgent(id)
			return owner != nil && owner.Settings.Effective.Speed == want
		})
	}
	request := func(text, want string) {
		t.Helper()
		send(text)
		select {
		case tier := <-tiers:
			if tier != want {
				t.Fatalf("%q sent tier %q, want %q", text, tier, want)
			}
		case <-time.After(8 * time.Second):
			t.Fatalf("%q was not sent", text)
		}
		remoteJourneyUntil(t, shells, func() bool { return one.app.ws.AgentActivity(id).Status.Phase == statuscenter.AgentCompleted })
	}
	paint := func() (string, string) {
		one.app.paintShellFrame()
		return rowText(one.app, 0), rowText(one.app, one.app.height-1)
	}

	send("/fast")
	waitSpeed(setting.Speed{Tier: "fast"})
	if header, footer := paint(); !strings.Contains(header, "test-model fast") || !hasSpeedMarker(footer) || strings.Contains(footer, "unsupported") {
		t.Fatalf("fast on a ChatGPT account is not shown: %q / %q", header, footer)
	}
	request("fast request", "priority")

	send("/ultrafast")
	waitSpeed(setting.Speed{Tier: "ultrafast"})
	if header, _ := paint(); !strings.Contains(header, "test-model ultrafast") {
		t.Fatalf("ultrafast on a ChatGPT account is not shown: %q", header)
	}
	request("ultrafast request", "ultrafast")

	send("/ultrafast")
	waitSpeed(setting.Speed{})
	request("ordinary request", "")

	send("/flex")
	waitSpeed(setting.Speed{Tier: "flex", State: setting.SpeedUnsupported})
	if header, footer := paint(); strings.Contains(header, "flex") || !strings.Contains(footer, "Flex unsupported") {
		t.Fatalf("flex on a ChatGPT account is misrepresented: %q / %q", header, footer)
	}
	request("flex request", "")
}

func hasSpeedMarker(text string) bool {
	return strings.Contains(text, "Fast") || strings.Contains(text, "Ultrafast")
}

func TestSpeedMarkerUsesFontPreference(t *testing.T) {
	for _, nerd := range []bool{false, true} {
		for _, tc := range []struct {
			speed setting.Speed
			label string
			bolt  bool
		}{
			{setting.Speed{Tier: "fast"}, "Fast", true},
			{setting.Speed{Tier: "ultrafast"}, "Ultrafast", true},
			{setting.Speed{Tier: "flex"}, "Flex · slower", false},
			{setting.Speed{Tier: "standard"}, "", false},
			{setting.Speed{Tier: "fast", State: setting.SpeedUnavailable}, "Fast unavailable", false},
			{setting.Speed{Tier: "ultrafast", State: setting.SpeedUnsupported}, "Ultrafast unsupported", false},
		} {
			want := tc.label
			if nerd && tc.bolt {
				want = "\uf0e7 " + want
			}
			if got, _ := speedIndicator(tc.speed, nerd); got != want {
				t.Errorf("speed marker %q, want %q", got, want)
			}
		}
	}
}
