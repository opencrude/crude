package viewmodel

import (
	"os"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	"crude/tui/rendering"
	"crude/tui/screens/activitybar"
	"crude/tui/ui"
	"crude/tui/window"
	"crude/tui/wm"
	"crude/types/accounting"
	"crude/types/setting"
)

func TestSettingsIconMatchesRail(t *testing.T) {
	action := ui.DefaultRegistry().Get("settings.open")
	if action == nil {
		t.Fatal("Application Settings is missing from the command palette")
	}
	for _, nerd := range []bool{false, true} {
		if got, want := action.Icon.ForFont(nerd), activitybar.SettingsIcon(nerd); got != want {
			t.Errorf("nerd=%t: Settings palette icon %q differs from rail %q", nerd, got, want)
		}
	}
	if !slices.Contains(rendering.TerminalWidthProbeCorpus(), activitybar.SettingsIcon(true)) {
		t.Error("startup does not measure the Settings rail icon")
	}
}

func TestErrandRailFollowsLiveFont(t *testing.T) {
	app := newFullTestApp(t)
	wsOf(app).RootPath = t.TempDir()
	app.AddOrchestrator("active-agent")
	seedNamedErrandPanel(t, app)
	helper := app.ws.AgentMgr().Node("workspace-agent").State
	for _, size := range [][2]int{{132, 40}, {80, 18}} {
		app.width, app.height = size[0], size[1]
		for _, tc := range []struct {
			nerd          bool
			idle, working string
		}{{false, "✦", "✧"}, {true, "\uf043", "\U000f0e0a"}, {false, "✦", "✧"}} {
			app.Theme.Tree.Config.UseNerdFont = &tc.nerd
			app.rootHost.SetTheme(app.Theme)
			for _, active := range []bool{false, true, false} {
				helper.Running = active
				app.SpinFrame = ui.ActivityBlinkPhaseMillis
				app.paintShellFrame()
				r := app.errandRect()
				if r.Y+r.H != app.height-app.chromeBottomRows()-1 || !app.headerActionRect(activitybar.ActionErrand).Empty() {
					t.Fatalf("Errand must be directly above Settings, not in the header: %+v", r)
				}
				want := tc.idle
				if active {
					want = tc.working
				}
				if got := strings.TrimSpace(paneJourneyText(app, r)); got != want {
					t.Fatalf("width %d nerd %v active %v: Errand %q, want %q", app.width, tc.nerd, active, got, want)
				}
			}
			menu := app.buildActivitySettingsContextMenu()
			if (tc.nerd && !strings.HasPrefix(menu.Title, activitybar.SettingsIcon(true)+" ")) || (!tc.nerd && menu.Title != "Settings") {
				t.Fatalf("settings menu title %q", menu.Title)
			}
		}
	}
}

func TestErrandRailChangesMenuWithVisibleSource(t *testing.T) {
	app := newFullTestApp(t)
	wsOf(app).RootPath = t.TempDir()
	app.AddOrchestrator("active-agent")
	chat := app.Win.ActiveTab().ID
	seedNamedErrandPanel(t, app)
	app.errand.suggest.mode = setting.PredictionAsk
	app.width, app.height = 132, 40
	app.paintShellFrame()
	if _, present := app.footerSegmentRect(activitybar.ActionErrand); present {
		t.Fatal("Errand appeared as a footer panel")
	}
	anchor := app.errandRect()
	if anchor.Empty() {
		t.Fatal("no Errand control in an agent-only view")
	}
	helper := app.ws.AgentMgr().Node("workspace-agent").State
	helper.Running = true
	app.paintShellFrame()
	if !app.activity.bar.NeedsAnimation() || app.errandRect() != anchor {
		t.Fatal("workspace Errand did not animate the existing rail control")
	}
	helper.Running = false
	app.paintShellFrame()
	if app.activity.bar.NeedsAnimation() {
		t.Fatal("workspace Errand kept animating after work finished")
	}
	assertErrandMenu(t, app, false)
	// Choose the actual menu item. It must restore the retained agent, not
	// create a suggestion or a second agent.
	_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, app, cmd)
	if app.AgentView.ActiveID() != "workspace-agent" {
		t.Fatal("Open workspace Errand did not restore the agent")
	}
	openEditorTabs(t, app, "visible.go")
	editorTab := app.Win.ActiveTab().ID
	assertErrandMenu(t, app, true)
	app.Win.SwitchTo(app.Win.IndexOf(chat))
	app.handleTabSwitch()
	app.paintShellFrame()
	if app.LastContextMenu != nil {
		t.Fatal("old suggestion menu stayed open after the editor disappeared")
	}
	assertErrandMenu(t, app, false)
	app.closeContextMenu()
	// The editor in a different visible group qualifies even with chat focus.
	if app.splitMainPane(app.Win.PaneRoot().ID, ui.Horizontal, false, editorTab) == 0 {
		t.Fatal("could not split the source editor beside chat")
	}
	app.Win.SwitchTo(app.Win.IndexOf(chat))
	app.handleTabSwitch()
	assertErrandMenu(t, app, true)
	app.closeContextMenu()
	// The editor tab still exists in the model, but the small viewport hides
	// its group. Its suggestion controls must disappear again.
	app.width, app.height = 41, 18
	assertErrandMenu(t, app, false)
}

func assertErrandMenu(t *testing.T, app *App, editorVisible bool) {
	t.Helper()
	app.paintShellFrame()
	anchor := app.errandRect()
	if app.compactShell() {
		if !anchor.Empty() || !app.headerActionRect(activitybar.ActionErrand).Empty() {
			t.Fatal("compact shell duplicated the star")
		}
		app.openNavigationDrawer()
		settleDrawer(t, app)
		anchor = drawerRow(t, app, "Errand")
		if anchor.Y+anchor.H != drawerRow(t, app, "Settings").Y {
			t.Fatal("Errand is not above Settings")
		}
	} else if anchor.Empty() {
		t.Fatal("Errand control is not mounted")
	}
	x, y := anchor.X+1, anchor.Y+anchor.H/2
	_, cmd := app.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	runAppCommand(t, app, cmd)
	_, cmd = app.Update(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
	runAppCommand(t, app, cmd)
	menu := app.overlayHost.Window(ui.OverlayContextMenu)
	if menu == nil {
		t.Fatal("click did not open the Errand menu")
	}
	_, menuY := menu.Position()
	if menuY >= y {
		t.Fatalf("menu %d did not open above Errand %d", menuY, y)
	}
	menu.Render(&wm.RenderContext{Theme: app.Theme})
	text := bufferPlain(menu.Surface().Children()[0].Buffer())
	if !strings.Contains(text, "Open workspace Errand") {
		t.Fatalf("no workspace agent action:\n%s", text)
	}
	for _, label := range []string{"On its own", "Offer missing tools", "Look into tool problems", "Suggest code as I type", "Quiet in this project"} {
		if !strings.Contains(menuLabels(app.LastContextMenu), label) { // a low window scrolls to some
			t.Fatalf("the menu does not have %q", label)
		}
	}
	for _, label := range []string{"Suggest now", "Suggestion settings"} {
		if strings.Contains(text, label) != editorVisible {
			t.Fatalf("menu item %q does not match editor visibility %v:\n%s", label, editorVisible, text)
		}
	}
}

func seedUsageMenu(t *testing.T, app *App, nerd bool) {
	t.Helper()
	ws := wsOf(app)
	settings := app.ws.AppDefaults()
	settings.UI.UseNerdFont = &nerd
	settings.UI.UsageAccount = "work"
	settings.Accounts = map[string]provider.Account{
		"home": {ID: "home", Label: "Home", OAuth: &provider.OAuthCredentials{}},
		"work": {ID: "work", Label: "Work", OAuth: &provider.OAuthCredentials{}},
	}
	ws.SetAppDefaults(settings)
	app.ApplyThemePreset("dark")
	app.syncHeaderUsage()
	for _, a := range app.errand.usage.accounts {
		used := 4
		if a.id == "work" {
			used = 93
		}
		app.showHeaderUsage(a, accounting.PlanUsage{Windows: []accounting.PlanWindow{{Minutes: 7 * 24 * 60, UsedPercent: used}}}, false)
	}
}

func TestErrandUsageMenuAlignsPinAndAccountColumns(t *testing.T) {
	app := newFullTestApp(t)
	wsOf(app).RootPath = t.TempDir()
	wsOf(app).Logger = stubLogger{}
	app.AddOrchestrator("active-agent")
	for _, size := range [][2]int{{agentRailShell - 1, 38}, {50, 22}, {36, 16}} {
		app.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		for _, nerd := range []bool{true, false} {
			seedUsageMenu(t, app, nerd)
			app.paintShellFrame()
			assertErrandMenu(t, app, false)
			menu := app.overlayHost.Window(ui.OverlayContextMenu)
			text := bufferPlain(menu.Surface().Children()[0].Buffer())
			column := func(label string) int {
				t.Helper()
				for line := range strings.SplitSeq(text, "\n") {
					if prefix, _, ok := strings.Cut(line, label); ok {
						return rendering.VisibleWidth(prefix)
					}
				}
				t.Fatalf("missing %q:\n%s", label, text)
				return -1
			}
			left := column("Open workspace Errand")
			// Titles stand at the icons, and rows at the labels.
			if column("Account usage") != column("On its own") || column("Home") != left || column("Work") != left ||
				column("96% left")+1 != column("7% left") {
				t.Fatalf("misaligned usage menu at %v:\n%s", size, text)
			}
			if size[0] >= 50 && column("Weekly  96%") != column("Weekly   7%") {
				t.Fatalf("window names moved with the remaining percentage:\n%s", text)
			}
			if nerd {
				if strings.Contains(text, "Pin ") || strings.Contains(text, "Unpin ") ||
					column("\U000f0931") != column("\U000f0403") {
					t.Fatalf("expected just an outline pin and a filled pin:\n%s", text)
				}
			} else if column("Pin") != column("Unpin") {
				t.Fatalf("misaligned plain pin actions:\n%s", text)
			}
			app.closeContextMenu()
		}
	}
}

// TestErrandRailNativeCapture expects a real click on the rail icon.
// F9 exits after the capture driver has opened its menu.
func TestErrandRailNativeCapture(t *testing.T) {
	if os.Getenv("CRUDE_VISUAL_ERRAND_RAIL") != "1" {
		t.Skip("requires tuishot")
	}
	app := newFullTestApp(t)
	wsOf(app).RootPath = t.TempDir()
	wsOf(app).Logger = stubLogger{}
	seedUsageMenu(t, app, os.Getenv("CRUDE_VISUAL_NERD") == "1")
	app.onboarding.trust.askedOwner = app.ws
	app.onboarding.trust.askedGen = app.workspaces.switchGen.Load()
	app.AddOrchestrator("capture-agent")
	chat := app.Win.ActiveTab().ID
	openEditorTabs(t, app, "visible.go")
	source := app.Win.ActiveTab().ID
	app.Win.SwitchTo(app.Win.IndexOf(chat))
	app.handleTabSwitch()
	app.errand.suggest.mode = setting.PredictionAsk
	fixture := &errandRailVisual{App: app, chat: chat, source: source}
	program := tea.NewProgram(fixture)
	app.SetProgram(program)
	defer app.SetProgram(nil)
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
	if !fixture.menuOpened {
		t.Fatal("native click did not open the Errand menu")
	}
}

type errandRailVisual struct {
	captureShell
	chat, source window.TabID
	preset       int
	menuOpened   bool
}

func (*errandRailVisual) Init() tea.Cmd { return tickCmd() }

func (m *errandRailVisual) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyPressMsg); ok {
		switch key.Code {
		case tea.KeyF2:
			m.App.closeContextMenu()
			tab := m.source
			if m.App.Win.ActiveTab().ID == m.source {
				tab = m.chat
			}
			m.App.Win.SwitchTo(m.App.Win.IndexOf(tab))
			m.App.handleTabSwitch()
			return m, nil
		case tea.KeyF7:
			presets := [...]string{"dark", "light", "warm", "midnight", "high-contrast"}
			m.preset = (m.preset + 1) % len(presets)
			m.App.ApplyThemePreset(presets[m.preset])
			return m, nil
		case tea.KeyF9:
			return m, tea.Quit
		}
	}
	_, cmd := m.App.Update(msg)
	if menu := m.App.overlayHost.Window(ui.OverlayContextMenu); menu != nil {
		m.menuOpened = true
	}
	return m, cmd
}
