package viewmodel

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/internal/providersim"
	"crude/tui/screens/details"
	"crude/tui/screens/workspacehub"
	"crude/types/setting"
	"crude/workspace"
)

func pressDetail(t *testing.T, app *App, label string) {
	t.Helper()
	r := detailsRect(t, app, details.ScreenID)
	for y := range r.H {
		if row, ok := app.details.mount.screen.RowAt(y); ok && row.Label == label {
			rowJourneyClick(t, app, r.X+4, r.Y+y, tea.MouseLeft)
			return
		}
	}
	t.Fatalf("no visible %q in %s", label, app.details.mount.screen.Data().Text())
}

func TestDetailsChatFollowsTheTabAndUsesHeaderMenus(t *testing.T) {
	server := providersim.New(t, providersim.WithCredentialModels(providersim.Chat, "test", providersim.Model{ID: "test-model"}))
	runtime := remoteJourneyRuntime(t, server.BaseURL(providersim.Chat))
	one := newRemoteJourneyShell(t, runtime, t.TempDir())
	app := one.app
	app.onboarding.trust.askedOwner = app.ws
	app.onboarding.trust.askedGen = app.workspaces.switchGen.Load()
	first := remoteJourneyCreate(t, one)
	second := remoteJourneyCreate(t, one)
	paneJourneySize(app, 180, 45)
	app.composer.input.SetInput("keep draft")
	detailsShortcut(t, app)
	check := func(id, other string) {
		t.Helper()
		app.View()
		data := app.details.mount.screen.Data()
		text := data.Text()
		if !strings.Contains(text, "Session ID: "+app.ws.SessionForAgent(id).SessionID) || strings.Contains(text, app.ws.SessionForAgent(other).SessionID) || !strings.Contains(text, "Model: test-model") || strings.Contains(text, "Workspace settings") || data.Title != app.chatLabel(app.ws.AgentMgr().Node(id)) {
			t.Fatalf("wrong tab: %s", text)
		}
		for _, word := range []string{"unknown", "Compact now", "Not reported", "Requests: 0"} {
			if strings.Contains(text, word) {
				t.Fatalf("unexpected %q in %s", word, text)
			}
		}
	}
	check(second, first)
	pressDetail(t, app, "Effort")
	chooseMenuItem(t, app, "High")
	remoteJourneyUntil(t, []remoteJourneyShell{one}, func() bool { return app.ws.AgentModelIdentity(second).ThinkingEffort == "high" })
	if app.composer.input.Value() != "keep draft" || app.ws.AgentModelIdentity(first).ThinkingEffort != "" {
		t.Fatal("wrong owner or changed draft")
	}
	app.switchToAgentView(first)
	check(first, second)
	app.switchToAgentView(second)
	check(second, first)
	pressDetail(t, app, "Access")
	if app.LastContextMenu == nil || !strings.Contains(menuLabels(app.LastContextMenu), "Full Access") {
		t.Fatal("missing access menu")
	}
	detailsKey(t, app, tea.KeyEsc, 0)
}

func TestDetailsChatLastChangeOpensTheSelectedRecordedFile(t *testing.T) {
	server := providersim.New(t)
	server.Script(simulatedCalls(providersim.ToolCall{ID: "one", Name: "write_file", Arguments: `{"path":"a.txt","content":"first\n"}`}, providersim.ToolCall{ID: "two", Name: "write_file", Arguments: `{"path":"b.txt","content":"second\nline\n"}`}), simulatedAnswer("Done."))
	runtime := remoteJourneyRuntime(t, server.BaseURL(providersim.Chat), func(ws *workspace.Workspace) {
		settings := ws.EffectiveAppSettings()
		settings.LocalHistory = setting.LocalHistory{Enabled: "on"}
		ws.SetAppDefaults(settings)
	})
	one := newRemoteJourneyShell(t, runtime, t.TempDir())
	app := one.app
	id := remoteJourneyCreate(t, one)
	if !app.ws.SetYoloForAgent(id, true) {
		t.Fatal("test agent setup")
	}
	until := func(done func() bool) { t.Helper(); remoteJourneyUntil(t, []remoteJourneyShell{one}, done) }
	until(func() bool { return app.ws.YoloForAgent(id) })
	paneJourneySize(app, 180, 45)
	app.setFocusInput()
	app.composer.input.SetInput("Write the notes.")
	questionDockSend(t, app, tea.KeyPressMsg{Code: tea.KeyEnter})
	until(func() bool {
		app.View()
		p := app.subPaneProjections.Existing(id)
		return p != nil && p.review != nil && p.review.data.Files == 2
	})
	detailsShortcut(t, app)
	runAppCommand(t, app, app.tickDetails(time.Now().Add(time.Second)))
	runAppCommand(t, app, app.tickDetails(time.Now().Add(2*time.Second)))
	app.View()
	if got := paneJourneyText(app, detailsRect(t, app, details.ScreenID)); !strings.Contains(got, "Last change") || !strings.Contains(got, "b.txt") || !strings.Contains(got, "+2") || strings.Contains(got, " -0") {
		t.Fatal(got)
	}
	pressDetail(t, app, "b.txt")
	until(func() bool {
		app.View()
		return app.workspacePageShown(workspacehub.TabHistory) && len(app.history.panel.PreviewFiles()) != 0
	})
	file := app.history.panel.PreviewFiles()[0]
	if file.Comparison.Path != "b.txt" || string(file.Comparison.After) != "second\nline\n" {
		t.Fatalf("wrong preview %q", file.Comparison.Path)
	}
}
