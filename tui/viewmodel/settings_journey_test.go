package viewmodel

import (
	"os"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"golang.org/x/term"

	"crude/agent/provider"
	"crude/core/coreprotocol"
	"crude/internal/network"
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
	if os.Getenv("CRUDE_VISUAL_SETTINGS_WINDOW") == "1" {
		cfg.UI.SettingsWindow = new(true)
	}
	cfg.Accounts = map[string]provider.Account{}
	for id, name := range map[string]string{"chatgpt": "Personal", "anthropic": "Studio", "google": "Research"} {
		a := provider.Account{ID: id, Label: name, ProviderID: id, Connection: provider.DefaultTemplates()[id]}
		if id == "chatgpt" {
			a.OAuth = &provider.OAuthCredentials{AccessToken: "visual-fixture"}
		}
		cfg.Accounts[id] = a
	}
	if os.Getenv("CRUDE_VISUAL_REMOTE_ACCESS") == "1" {
		cfg.Network.RemoteAccessEnabled = true
		cfg.Network.RemoteListenAddress = "@both/if/Wi-Fi:7340"
	}
	wsOf(app).SetAppDefaults(cfg)
	if os.Getenv("CRUDE_VISUAL_REMOTE_ACCESS") == "1" {
		view := integrationListeningView(coreprotocol.RemoteDevice{ID: "tablet", Name: "Tablet", CreatedAt: time.Now().AddDate(0, -1, 0), LastSeen: time.Now(), Fingerprint: "gfedcbahijklmnopqrstuvwxyz234567"}, coreprotocol.RemoteDevice{ID: "laptop", Name: "Studio laptop", CreatedAt: time.Now().AddDate(0, -2, 0), LastSeen: time.Now().Add(-3 * time.Hour), Fingerprint: "234567abcdefghijklmnopqrstuvwxyz"})
		view.Config.ListenAddress = cfg.Network.RemoteListenAddress
		view.AdditionalURLs = []string{"https://[2001:db8:42:1:abcd:9876:fe10:2222]:7340/"}
		view.Interfaces = []network.RemoteInterface{
			{Name: "Wi-Fi", Address: "192.168.1.25"},
			{Name: "Ethernet", Address: "192.168.0.8"},
			{Name: "Wi-Fi", Address: "2001:db8:42:1:abcd:9876:fe10:2222"},
			{Name: "Studio", Address: "fd12:3456:789a:1234:6789:abcd:fe01:2345"},
			{Name: "Work VPN", Address: "10.8.0.2", Tunnel: true},
			{Name: "vEthernet (Default Switch)", Address: "172.20.16.1", Virtual: true},
		}
		view.CertificateSHA256 = strings.Repeat("12AB", 16)
		app.ws = &integrationRemoteHost{Workspace: app.ws, local: true, view: view}
	}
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
		// A phone row has a touch action at its end. A desktop row has none:
		// right-click opens its menu.
		if ui.CompactWidth(w) {
			rowJourneyClick(t, app, r.X+r.W-2, r.Y+1, tea.MouseLeft)
		} else {
			rowJourneyClick(t, app, r.X+1, r.Y+1, tea.MouseRight)
		}
		if app.LastContextMenu == nil || app.LastContextMenu.Title != "2 selected" {
			t.Fatalf("%d group: %s", w, ansi.Strip(app.View().RenderContent()))
		}
		rowJourneyKey(t, app, tea.KeyEsc)
		body, _ = app.openSettingsPage("editor", "")
		host = settingsHostForTest(app, body)
		app.View()
		// A phone page taps Find. A desktop page has no link: Ctrl+F opens it.
		phone := body.Bounds().W <= 60
		r, ok = host.ScreenRect(ui.NewID(body.ID(), "find"))
		if shown := ok && !r.Empty(); shown != phone {
			t.Fatalf("%d Find link shown=%v on a %d-column page", w, shown, body.Bounds().W)
		}
		if phone {
			rowJourneyClick(t, app, r.X+1, r.Y, tea.MouseLeft)
		} else {
			_, cmd := app.Update(tea.KeyPressMsg{Code: 'f', Mod: tea.ModCtrl})
			runAppCommand(t, app, cmd)
		}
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
	if os.Getenv("CRUDE_VISUAL_SETTINGS_TOUCH") == "1" {
		hostOnBrowser(t, model.App)
		useFinger(t, model.App, true)
	}
	p := tea.NewProgram(model, tea.WithWidthMethod(ansi.GraphemeWidth))
	model.App.SetProgram(p)
	if _, err := p.Run(); err != nil {
		t.Fatal(err)
	}
}

type settingsJourneyVisual struct{ captureShell }

func (v *settingsJourneyVisual) Init() tea.Cmd { return tickCmd() }
func (v *settingsJourneyVisual) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyPressMsg); ok {
		switch key.Code {
		case tea.KeyF2:
			v.App.openSettingsPage(settingsui.PageAccounts, "")
		case tea.KeyF3:
			v.App.activeSettingsPage().ShowAccountSetup()
			v.App.markSettingsChanged(v.App.activeSettingsPage())
		case tea.KeyF4:
			v.App.openSettingsPage(settingsui.PageAgents, "")
		case tea.KeyF5:
			v.App.openSettingsPage("editor", "")
		case tea.KeyF6:
			v.App.openSettingsPage("appearance", "")
		case tea.KeyF7:
			v.App.openSettingsPage(settingsui.PageLanguageTools, "")
		case tea.KeyF8:
			v.App.openSettingsRail()
		case tea.KeyF1:
			if host, ok := v.App.ws.(*integrationRemoteHost); ok {
				if host.snapshot().Pairing.Open {
					host.ask("request", "Phone")
					return v, v.App.activeSettingsPage().HandleAction(ui.EventContext{}, ui.Action{ID: "settings.remote.refresh"}).Cmd
				}
				v.App.openSettingsPage("remote-access", "")
				return v, v.App.settings.drainSurfaceCommands()
			}
		case tea.KeyF12:
			return v, v.App.openApplicationAgentPage("role/memory", "model")
		case tea.KeyF9:
			return v, tea.Quit
		case tea.KeyF10:
			body, _ := v.App.openSettingsPage(settingsui.PageAccounts, "")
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
			return v, v.App.applyRemoteSettingsMessage(read.Target, settingsui.PlanUsageResultMsg{Target: read.Target, AccountID: read.AccountID, Generation: read.Generation, Usage: usage})
		default:
			_, cmd := v.App.Update(msg)
			return v, cmd
		}
		return v, nil
	}
	_, cmd := v.App.Update(msg)
	return v, cmd
}
