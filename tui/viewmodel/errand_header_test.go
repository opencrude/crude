package viewmodel

import (
	"os"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	"crude/tui/rendering"
	"crude/tui/ui"
	"crude/tui/window"
	"crude/tui/wm"
	"crude/types/accounting"
	"crude/types/setting"
)

func TestErrandHeaderFollowsLiveFont(t *testing.T) {
	app := newFullTestApp(t)
	wsOf(app).RootPath = t.TempDir()
	app.AddOrchestrator("active-agent")
	seedNamedErrandPanel(t, app)
	helper := app.ws.AgentMgr().Node("workspace-agent").State
	for _, size := range [][2]int{{132, 40}, {50, 22}} {
		app.width, app.height = size[0], size[1]
		for _, tc := range []struct {
			nerd          bool
			idle, working string
		}{{false, "✦", "✧"}, {true, "\U000f0ae2", "\U000f0ae3"}, {false, "✦", "✧"}} {
			app.Theme.Tree.Config.UseNerdFont = &tc.nerd
			app.rootHost.SetTheme(app.Theme)
			for _, active := range []bool{false, true, false} {
				helper.Running = active
				app.SpinFrame = ui.ActivityBlinkPhaseMillis
				app.paintShellFrame()
				r := app.headerActionRect(errandHeaderAction)
				want := tc.idle
				if active {
					want = tc.working
				}
				if got := strings.TrimSpace(paneJourneyText(app, r)); got != want {
					t.Fatalf("width %d nerd %v active %v: Errand %q, want %q", app.width, tc.nerd, active, got, want)
				}
			}
			menu := app.buildActivitySettingsContextMenu()
			if (tc.nerd && !strings.HasPrefix(menu.Title, "\uf085 ")) || (!tc.nerd && menu.Title != "Settings") {
				t.Fatalf("settings menu title %q", menu.Title)
			}
		}
	}
}

func TestErrandHeaderChangesMenuWithVisibleSource(t *testing.T) {
	app := newFullTestApp(t)
	wsOf(app).RootPath = t.TempDir()
	app.AddOrchestrator("active-agent")
	chat := app.Win.ActiveTab().ID
	seedNamedErrandPanel(t, app)
	app.errand.suggest.mode = setting.PredictionAsk
	app.width, app.height = 132, 40
	app.paintShellFrame()
	if _, present := app.footerSegmentRect(errandHeaderAction); present {
		t.Fatal("Errand appeared as a footer panel")
	}
	anchor := app.headerActionRect(errandHeaderAction)
	if anchor.Empty() {
		t.Fatal("no Errand control in an agent-only view")
	}
	helper := app.ws.AgentMgr().Node("workspace-agent").State
	helper.Running = true
	app.paintShellFrame()
	if !app.headerScreen.NeedsAnimation() || app.headerActionRect(errandHeaderAction) != anchor {
		t.Fatal("workspace Errand did not animate the existing header control")
	}
	helper.Running = false
	app.paintShellFrame()
	if app.headerScreen.NeedsAnimation() {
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
	anchor := app.headerActionRect(errandHeaderAction)
	if anchor.Empty() {
		t.Fatal("Errand control is not mounted")
	}
	x, y := anchor.X, anchor.Y
	_, cmd := app.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	runAppCommand(t, app, cmd)
	_, cmd = app.Update(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
	runAppCommand(t, app, cmd)
	menu := app.overlayHost.Window(ui.OverlayContextMenu)
	if menu == nil {
		t.Fatal("click did not open the Errand menu")
	}
	_, menuY := menu.Position()
	if menuY <= y {
		t.Fatalf("menu %d did not open below header %d", menuY, y)
	}
	menu.Render(&wm.RenderContext{Theme: app.Theme})
	text := bufferPlain(menu.Surface().Children()[0].Buffer())
	if !strings.Contains(text, "Open workspace Errand") {
		t.Fatalf("no workspace agent action:\n%s", text)
	}
	for _, label := range []string{"Suggestions", "When I ask", "As I type", "Suggestion settings"} {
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
	for _, size := range [][2]int{{132, 38}, {50, 22}, {36, 16}} {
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
			if column("OAuth usage") != left || column("Home") != left || column("Work") != left ||
				column("96% left")+1 != column("7% left") {
				t.Fatalf("misaligned usage menu at %v:\n%s", size, text)
			}
			if size[0] >= 50 && column("Weekly  96%") != column("Weekly   7%") {
				t.Fatalf("window names moved with the remaining percentage:\n%s", text)
			}
			if nerd {
				if strings.Contains(text, "Pin ") || strings.Contains(text, "Unpin ") || strings.Contains(text, ui.CheckIcon.Nerd) ||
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

// TestErrandHeaderNativeCapture expects a real click on the header icon.
// F9 exits after the capture driver has opened its menu.
func TestErrandHeaderNativeCapture(t *testing.T) {
	if os.Getenv("CRUDE_VISUAL_ERRAND_HEADER") != "1" {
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
	fixture := &errandHeaderVisual{App: app, chat: chat, source: source}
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

type errandHeaderVisual struct {
	captureShell
	chat, source window.TabID
	preset       int
	menuOpened   bool
}

func (*errandHeaderVisual) Init() tea.Cmd { return tickCmd() }

func (m *errandHeaderVisual) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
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
