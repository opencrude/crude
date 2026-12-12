package viewmodel

import (
	"os"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"golang.org/x/term"

	"crude/agent/provider"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/ui"
	"crude/types/accounting"
	"crude/types/setting"
)

func settingsJourney(t *testing.T, w, h int) *App {
	t.Helper()
	app := newFullTestApp(t)
	wsOf(app).RootPath = t.TempDir()
	wsOf(app).Logger = stubLogger{}
	cfg := app.ws.LoadAppSettings()
	cfg.Accounts = map[string]provider.Account{}
	for id, name := range map[string]string{"chatgpt": "Personal", "anthropic": "Studio", "google": "Research"} {
		a := provider.Account{ID: id, Label: name, ProviderID: id, Connection: provider.DefaultTemplates()[id]}
		if id == "chatgpt" {
			a.OAuth = &provider.OAuthCredentials{AccessToken: "visual-fixture"}
		}
		cfg.Accounts[id] = a
	}
	wsOf(app).SetAppDefaults(cfg)
	app.Update(tea.WindowSizeMsg{Width: w, Height: h})
	app.openSettingsAt(setting.ScopeApplication, settingsui.PageAccounts, "")
	app.View()
	return app
}

func TestSettingsTouchFindAndRows(t *testing.T) {
	for _, w := range []int{40, 50, 80, 160} {
		app := settingsJourney(t, w, 24)
		body := app.activeSettingsPage()
		host := settingsHostForTest(app, body)
		r, ok := host.ScreenRect(body.ControlID(settingsui.WorkspaceSettingsAccountsID))
		if !ok || r.H < 3 {
			t.Fatalf("%d: no rows: %+v", w, r)
		}
		rowJourneyClick(t, app, r.X+1, r.Y+1, tea.MouseLeft)
		rowJourneyClick(t, app, r.X+1, r.Y+2, tea.MouseLeft)
		rowJourneyClick(t, app, r.X+r.W-2, r.Y+1, tea.MouseLeft)
		if app.LastContextMenu == nil || app.LastContextMenu.Title != "2 selected" {
			t.Fatalf("%d group: %s", w, ansi.Strip(app.View().RenderContent()))
		}
		rowJourneyKey(t, app, tea.KeyEsc)
		body, _ = app.openSettingsPage("editor", "")
		host = settingsHostForTest(app, body)
		app.View()
		r, ok = host.ScreenRect(ui.NewID(body.ID(), "find"))
		if !ok || r.Empty() {
			t.Fatalf("%d no Find", w)
		}
		rowJourneyClick(t, app, r.X+1, r.Y, tea.MouseLeft)
		if host.Focused() != ui.NewID(body.ID(), "find-query") {
			t.Fatalf("%d Find focus = %q", w, host.Focused())
		}
		for _, ch := range "tab size" {
			_, cmd := app.Update(tea.KeyPressMsg{Code: ch, Text: string(ch)})
			runAppCommand(t, app, cmd)
		}
		rowJourneyKey(t, app, tea.KeyEnter)
		if host.Focused() != body.ControlID(settingsui.WorkspaceSettingsFormID) {
			t.Fatalf("%d after Find = %q: %s", w, host.Focused(), ansi.Strip(app.View().RenderContent()))
		}
	}
}

// TestSettingsJourneyVisual mounts the real Settings tabs with isolated accounts.
func TestSettingsJourneyVisual(t *testing.T) {
	if os.Getenv("CRUDE_VISUAL_SETTINGS") != "1" {
		t.Skip("requires terminal capture")
	}
	w, h, err := term.GetSize(int(os.Stdout.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	model := &settingsJourneyVisual{App: settingsJourney(t, w, h)}
	p := tea.NewProgram(model, tea.WithWidthMethod(ansi.GraphemeWidth))
	model.SetProgram(p)
	if _, err := p.Run(); err != nil {
		t.Fatal(err)
	}
}

type settingsJourneyVisual struct{ *App }

func (v *settingsJourneyVisual) Init() tea.Cmd { return tickCmd() }
func (v *settingsJourneyVisual) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyPressMsg); ok {
		switch key.Code {
		case tea.KeyF2:
			v.openSettingsPage(settingsui.PageAccounts, "")
		case tea.KeyF3:
			v.activeSettingsPage().ShowAccountSetup()
			v.markSettingsChanged(v.activeSettingsPage())
		case tea.KeyF4:
			v.openSettingsPage(settingsui.PageAgents, "")
		case tea.KeyF5:
			v.openSettingsPage("editor", "")
		case tea.KeyF6:
			v.openSettingsPage("appearance", "")
		case tea.KeyF7:
			v.openSettingsPage(settingsui.PageLanguageTools, "")
		case tea.KeyF8:
			v.openSettingsRail()
		case tea.KeyF9:
			return v, tea.Quit
		case tea.KeyF10:
			body, _ := v.openSettingsPage(settingsui.PageAccounts, "")
			body.ShowAccounts()
			body.Model().SelectAccountForTest("chatgpt")
			open := body.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.edit"})
			read := open.Cmd().(settingsui.PlanUsageRequestMsg)
			now := time.Now()
			usage := accounting.PlanUsage{
				Plan: "pro", ReadAt: now,
				Windows: []accounting.PlanWindow{{Minutes: 300, UsedPercent: 42, ResetsAt: now.Add(time.Hour)}, {Minutes: 10080, UsedPercent: 10, ResetsAt: now.Add(72 * time.Hour)}},
				Credits: &accounting.PlanCredits{HasCredits: true, Balance: "12.50"},
				Resets: accounting.PlanResets{Known: true, Available: 2, Offers: []accounting.PlanResetOffer{
					{ID: "first", Title: "Full reset", ExpiresAt: now.Add(48 * time.Hour)},
					{ID: "second", Title: "Weekly reset", ExpiresAt: now.Add(96 * time.Hour)},
				}},
			}
			return v, v.applyRemoteSettingsMessage(read.Target, settingsui.PlanUsageResultMsg{Target: read.Target, AccountID: read.AccountID, Generation: read.Generation, Usage: usage})
		default:
			_, cmd := v.App.Update(msg)
			return v, cmd
		}
		return v, nil
	}
	_, cmd := v.App.Update(msg)
	return v, cmd
}
