package viewmodel

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/core/shellport"
	"crude/tui/rendering"
	"crude/tui/screens/agentrail"
	"crude/tui/screens/termdock"
	"crude/tui/screens/workspacehub"
	"crude/tui/ui"
	"crude/types/accounting"
	"crude/types/setting"
	"crude/types/statuscenter"
	"crude/workspace"
)

// railApp is a shell with an agent program, a service and the program that
// Crude drives itself, which has no session of its own.
func railApp(t *testing.T) *App {
	t.Helper()
	app, ws := newRealShellApp(t)
	config := testAccountConfig()
	config.Accounts = map[string]provider.Account{
		"router": {ID: "router", ProviderID: "openrouter", Label: "Router", APIKey: "key", Connection: provider.Template{Name: "OpenRouter", ProviderURL: "http://127.0.0.1:1", APIStandard: "openai", AuthType: provider.AuthProtocol}},
		"claude": {ID: "claude", ProviderID: "acp", Label: "Claude", Connection: provider.Template{Name: "Claude", ProviderURL: "acp:claude-acp", APIStandard: provider.AgentProtocolID, AuthType: provider.AuthNone}},
	}
	ws.SetBackendConfig(config, t.TempDir())
	app.activity.agents.known = false
	return app
}

// offlineModels answers a question for models without a server or an agent
// program: the real one downloads and starts the program.
type offlineModels struct{ shellport.Workspace }

func (offlineModels) PrepareAccountModels(string, string, string, string) func(context.Context) ([]setting.ModelEntry, error) {
	return func(context.Context) ([]setting.ModelEntry, error) { return nil, errors.New("offline") }
}

// The rail shows who is signed in, agent programs first, while the window has
// room for it and the person wants it.
func TestAgentRailNeedsAccountsAndRoom(t *testing.T) {
	app := railApp(t)
	app.Update(tea.WindowSizeMsg{Width: 150, Height: 40})
	_ = app.View()
	if app.agentRailWidth() == 0 {
		t.Fatal("a wide window has no rail")
	}
	var names []string
	for _, agent := range app.activity.agents.accounts {
		names = append(names, agent.Name)
	}
	if got := strings.Join(names, ","); got != "Claude,Router" {
		t.Fatalf("the rail has %s", got)
	}
	app.Update(tea.WindowSizeMsg{Width: agentRailShell - 1, Height: 40})
	_ = app.View()
	if app.agentRailWidth() != 0 {
		t.Fatal("a narrow window gives its columns to the rail")
	}
}

// Without a model for the main agent, + asks which account starts the agent
// and keeps the message of the start page. A named role is not such a request.
func TestNewAgentAsksForAnAccount(t *testing.T) {
	app := railApp(t)
	app.registerOverlayHandlers()
	if _, ok := app.chooseAgentAccount(newAgentRequest{lead: sessionLead{role: "crafter"}, first: "hello"}); ok {
		t.Fatal("a named role asks for an account")
	}
	if _, ok := app.chooseAgentAccount(newAgentRequest{first: "hello"}); !ok || !app.overlayHost.IsOpen(ui.OverlayContextMenu) {
		t.Fatal("nothing asks for the account")
	}
	_ = app.View()
	st, _, _ := app.contextMenuLevel(0)
	labels := menuLabels(st)
	for _, want := range []string{"Claude", "Router", "Choose for every new chat…"} {
		if !strings.Contains(labels, want) {
			t.Errorf("no %q in %s", want, labels)
		}
	}
}

// The menu of a logo starts both kinds of agent on its account and tells what
// each window of the plan has left.
func TestAgentRailMenuTellsWhatThePlanHasLeft(t *testing.T) {
	app := railApp(t)
	app.Update(tea.WindowSizeMsg{Width: 150, Height: 40})
	_ = app.View()
	first := app.activity.agents.accounts[0]
	usage := &usageAccount{id: first.ID, supported: true}
	app.errand.usage.accounts = []*usageAccount{usage}
	app.showHeaderUsage(usage, accounting.PlanUsage{ReadAt: time.Now(), Windows: []accounting.PlanWindow{{Minutes: 300, UsedPercent: 18}, {Minutes: 7 * 24 * 60, UsedPercent: 57}}}, false)
	menu := app.agentRailMenu(ui.RailStride)
	text := ""
	for _, section := range menu.Sections {
		for _, item := range section.Items {
			text += item.Label + "|" + item.Detail + "\n"
		}
	}
	for _, want := range []string{"New chat|\n", "New incognito chat|", "5-hour|82% left", "Weekly|43% left", "Account settings|", "Manage accounts|", "Hide this bar|"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in\n%s", want, text)
		}
	}
}

// Windows Terminal keeps a blank strip at its right side. The logos and the
// footer then end one column nearer to it, on one line.
func TestTerminalGutterMovesTheRightEdge(t *testing.T) {
	ends := func(gutter int) (logo, footer int) {
		app := railApp(t)
		app.Theme.Spacing.Gutter = gutter
		app.Update(tea.WindowSizeMsg{Width: 150, Height: 40})
		_ = app.View()
		lines := strings.Split(ansi.Strip(app.View().RenderContent()), "\n")
		end := func(y int) int { return rendering.VisibleWidth(strings.TrimRight(lines[y], " ")) }
		rail, _ := app.screenRectOf(agentrail.ScreenID)
		return end(rail.Y + ui.RailStride), end(len(lines) - 1)
	}
	logo, footer := ends(0)
	if moved, below := ends(1); moved != logo+1 || below != footer+1 {
		t.Fatalf("logo %d to %d, footer %d to %d", logo, moved, footer, below)
	}
}

// The menu beside + starts everything that a tab can hold.
func TestNewTabMenuStartsEveryKindOfTab(t *testing.T) {
	app := railApp(t)
	labels := menuLabels(app.newTabMenu(app.Win.ActiveGroup()))
	for _, want := range []string{"New chat", "New incognito chat", "New chat with", "Open a chat", "New terminal", "New file", "Open file…"} {
		if !strings.Contains(labels, want) {
			t.Errorf("no %q in %s", want, labels)
		}
	}
}

// The search of the menu beside + also finds an open tab, and takes the words to
// the file names. The menu at rest shows neither.
func TestNewTabMenuSearchFindsOpenTabsAndFiles(t *testing.T) {
	app := railApp(t)
	app.registerOverlayHandlers()
	app.Update(tea.WindowSizeMsg{Width: 150, Height: 40})
	openEditorTabs(t, app, "alpha.go", "beta.go")
	runAppCommand(t, app, app.openMenuFor(ui.Rect{X: 100, Y: 3, W: 1, H: 1}, app.newTabMenu(app.Win.ActiveGroup())))
	_ = app.View()
	shown := func() string {
		_, _, frame := app.contextMenuLevel(0)
		var rows []string
		for _, row := range ui.ContextMenuList(frame).Items() {
			rows = append(rows, row.Label)
		}
		return strings.Join(rows, "|")
	}
	if rows := shown(); strings.Contains(rows, "alpha.go") || strings.Contains(rows, "file names") {
		t.Fatalf("the menu at rest shows what only a search needs: %s", rows)
	}
	for _, r := range "alph" {
		_, cmd := app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
		runAppCommand(t, app, cmd)
	}
	if rows := shown(); !strings.Contains(rows, "Open tabs|alpha.go") || strings.Contains(rows, "beta.go") || !strings.Contains(rows, "Find in file names") {
		t.Fatalf("the search shows %s", rows)
	}
	_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, app, cmd)
	if tab := app.Win.ActiveTab(); tab == nil || !strings.Contains(tab.Title, "alpha.go") {
		t.Fatalf("Enter opened %+v", tab)
	}
}

// A main agent without an account is the common first start. The core answers
// that it needs one, and the + asks instead of opening Settings.
func TestNewAgentWithoutAnAccountAsksInsteadOfSettings(t *testing.T) {
	app := railApp(t)
	app.registerOverlayHandlers()
	for _, result := range []workspace.NewSessionResult{{Error: "no account", NeedsAccount: true}, {Error: "no model", NeedsModel: true}} {
		app.sessions.lifecyclePending = true
		app.applyRemoteSession(remoteSessionReadyMsg{owner: app.ws, sequence: app.sessions.lifecycleSequence, result: &result})
		if !app.overlayHost.IsOpen(ui.OverlayContextMenu) || app.activeSettingsPage() != nil {
			t.Fatalf("%+v: the account menu is open: %v, Settings: %v", result, app.overlayHost.IsOpen(ui.OverlayContextMenu), app.activeSettingsPage() != nil)
		}
		app.overlayHost.Close(ui.OverlayContextMenu)
	}
}

// With the logos at the right edge the star is only Errand: each logo shows its
// own plan. A narrow window has no logos, and the star shows the plan again.
func TestPlansMoveFromTheStarToTheRail(t *testing.T) {
	app := railApp(t)
	usage := &usageAccount{id: "claude", name: "Claude", supported: true}
	show := func(width int) (star bool, logo agentrail.Agent) {
		app.Update(tea.WindowSizeMsg{Width: width, Height: 40})
		app.errand.usage.accounts, app.errand.usage.selected = []*usageAccount{usage}, usage
		app.showHeaderUsage(usage, accounting.PlanUsage{ReadAt: time.Now(), Windows: []accounting.PlanWindow{{Minutes: 300, UsedPercent: 18}}}, false)
		_ = app.View()
		errand, _ := app.errandState()
		return errand.Metered, app.activity.agents.accounts[0]
	}
	if star, logo := show(150); star || !logo.Metered || logo.Left != 82 {
		t.Fatalf("a wide window: star %t, logo %+v", star, logo)
	}
	if star, _ := show(agentRailShell - 1); !star {
		t.Fatal("a narrow window shows the plan nowhere")
	}
}

// Every list of agents says what each one runs on: its account and its model.
func TestAgentListsNameAccountAndModel(t *testing.T) {
	agents := setting.Agents{
		Categories:    map[string]setting.Category{"default": {AccountID: "router", Model: "gpt-main"}, "researcher": {}, "crafter": {AccountID: "claude", Model: "opus"}, "errand": {AccountID: "claude", Model: session.AgentDefaultModel}},
		AgentProfiles: map[string]setting.AgentProfile{"docs": {Category: "researcher"}},
	}
	accounts := map[string]provider.Account{
		"router": {ID: "router", ProviderID: "openrouter", Label: "Router"}, "second": {ID: "second", ProviderID: "openrouter", Label: "Second"},
		"claude": {ID: "claude", ProviderID: "acp", Label: "Claude", Connection: provider.Template{APIStandard: provider.AgentProtocolID}},
	}
	for id, want := range map[string]string{"default": "Router · gpt-main", "researcher": "Router · gpt-main", "crafter": "Claude · opus", "errand": "Claude", "profile/docs": "Router · gpt-main"} {
		var lead sessionLead
		lead.account, lead.model = roleModel(agents, id)
		if got := leadFacts(accounts, lead); got != want {
			t.Errorf("%s shows %q, want %q", id, got, want)
		}
	}
	app := railApp(t)
	defaults := setting.App{Agents: agents, Accounts: accounts}
	app.activity.agents.used = map[string]accountWork{"claude": {at: 5, model: "sonnet"}}
	for id, want := range map[string]string{"router": "gpt-main", "second": "gpt-main", "claude": "sonnet"} {
		if got := app.accountModel(id, defaults); got != want {
			t.Errorf("account %s works with %q, want %q", id, got, want)
		}
	}
}

// level opens the next level of a menu row, as its arrow does.
func level(t *testing.T, item ui.ContextMenuItem) *ui.ContextMenuState {
	t.Helper()
	if item.Submenu == nil {
		t.Fatalf("%q has no next level", item.Label)
	}
	if item.Submenu.Prepare != nil {
		item.Submenu.Prepare(item.Submenu)
	}
	return item.Submenu
}

// An agent opens its accounts and ACP programs, and each of these its models. A
// click on the agent takes it as it is. The choice is marked at every level, and
// Settings keep theirs.
func TestAnAgentOpensItsAccountsAndTheseTheirModels(t *testing.T) {
	app := railApp(t)
	app.ws = offlineModels{app.ws}
	app.agents.models = map[string][]setting.ModelEntry{"router": {{ID: "beta", Name: "Beta"}, {ID: "alpha", Name: "Alpha"}}}
	var picked sessionLead
	current := sessionLead{}
	menu := func() []ui.ContextMenuItem {
		return app.leadRows(&current, func(lead sessionLead) func() { return func() { picked = lead } })
	}
	list := &ui.ContextMenuState{Sections: []ui.ContextMenuSection{{Items: menu()}}}
	if labels := menuLabels(list); strings.Contains(labels, "Claude") || strings.Contains(labels, "Router") || strings.Contains(labels, "Errand") {
		t.Fatalf("the first level has %s", labels)
	}
	crafter := menuItem(t, list, "Crafter")
	crafter.Action()
	if picked != (sessionLead{role: "crafter", name: "Crafter"}) {
		t.Fatalf("a click took %+v", picked)
	}
	accounts := level(t, crafter)
	if labels := menuLabels(accounts); labels != "[Crafter on] Router Claude" {
		t.Fatalf("the second level has %s", labels)
	}
	if labels := menuLabels(level(t, menuItem(t, accounts, "Claude"))); !strings.HasPrefix(labels, "[Claude] Its own model") {
		t.Fatalf("the models of a program are %s", labels)
	}
	models := level(t, menuItem(t, accounts, "Router"))
	if labels := menuLabels(models); strings.Contains(labels, "Its own model") || !strings.Contains(labels, "Enter model ID…") {
		t.Fatalf("the models of an account are %s", labels)
	}
	menuItem(t, models, "Beta").Action()
	if picked != (sessionLead{role: "crafter", name: "Crafter", account: "router", model: "beta"}) {
		t.Fatalf("the model took %+v", picked)
	}
	current = picked
	list.Sections[0].Items = menu()
	crafter = menuItem(t, list, "Crafter")
	if !crafter.Checked || crafter.Detail != "Router · beta" || menuItem(t, list, "Main Agent").Checked {
		t.Fatalf("the row of the choice is %+v", crafter)
	}
	accounts = level(t, crafter)
	router := menuItem(t, accounts, "Router")
	if !router.Checked || router.Detail != "beta" || !menuItem(t, level(t, router), "Beta").Checked {
		t.Fatalf("the account of the choice is %+v", router)
	}
	if saved := app.ws.LoadAppSettings().Agents.Categories["crafter"]; saved.Model == "beta" {
		t.Fatal("the choice changed the settings")
	}
}

// The models of an account come when a person opens them. The last answer shows
// until then, and the search and the open level stay when the new one arrives.
func TestModelsArriveInTheOpenLevel(t *testing.T) {
	app := railApp(t)
	app.registerOverlayHandlers()
	app.Update(tea.WindowSizeMsg{Width: 150, Height: 40})
	menu := app.modelsMenu("router", "", false, func(string) func() { return func() {} })
	runAppCommand(t, app, app.openMenuFor(ui.Rect{X: 10, Y: 3, W: 1, H: 1}, menu))
	_ = app.View()
	if labels := menuLabels(menu); !strings.Contains(labels, "Loading models…") && !strings.Contains(labels, "Cannot load") {
		t.Fatalf("the level at rest has %s", labels)
	}
	fill := func(models []setting.ModelEntry, _ ...ui.ContextMenuItem) {
		menu.Sections[0].Items = nil
		for _, model := range models {
			menu.Sections[0].Items = append(menu.Sections[0].Items, ui.ContextMenuItem{Label: model.ID})
		}
	}
	app.applyMenuModels(menuModelsMsg{owner: app.ws, account: "router", menu: menu, fill: fill, models: []setting.ModelEntry{{ID: "fresh"}}})
	if text := ansi.Strip(app.View().RenderContent()); !strings.Contains(text, "fresh") {
		t.Fatalf("the open level does not show the new models:\n%s", text)
	}
	if len(app.agents.models["router"]) != 1 {
		t.Fatal("the next menu has to load the models again")
	}
	app.applyMenuModels(menuModelsMsg{owner: app.ws, account: "router", menu: menu, fill: fill, err: errors.New("offline")})
	if len(menu.Sections[0].Items) != 1 {
		t.Fatal("an error took the known models away")
	}
}

// The start page keeps the agent, the account and the model of a person until
// the account is removed.
func TestStartPageKeepsTheChosenAgent(t *testing.T) {
	app := railApp(t)
	app.openLauncher()
	app.agents.models = map[string][]setting.ModelEntry{"router": {{ID: "beta", Name: "Beta"}}}
	menu := app.launcherLeadMenu()
	menu.Prepare(menu)
	menuItem(t, level(t, menuItem(t, level(t, menuItem(t, menu, "Crafter")), "Router")), "Beta").Action()
	if place := app.launcherPlace(); place.Lead != "Crafter" || place.Model != "Router · beta" {
		t.Fatalf("the prompt names %+v", place)
	}
	menu.Prepare(menu)
	if !menuItem(t, menu, "Crafter").Checked || menuItem(t, menu, "Main Agent").Checked {
		t.Fatal("the menu does not mark the agent that leads")
	}
	app.launcher.lead.account = "gone"
	if place := app.launcherPlace(); place.Lead != "Crafter" || strings.Contains(place.Model, "beta") {
		t.Fatalf("a removed account still leads: %+v", place)
	}
}

// A normal account is on the rail only for its usage, and a click on it starts
// nothing. A program starts an agent and lists its older sessions.
func TestRailHasProgramsAndPlans(t *testing.T) {
	app := railApp(t)
	app.registerOverlayHandlers()
	app.Update(tea.WindowSizeMsg{Width: 150, Height: 40})
	_ = app.View()
	if agents := app.activity.rail.AgentsAt(2 * ui.RailStride); agents != nil {
		t.Fatalf("an account without usage is on the rail: %+v", agents)
	}
	if labels := menuLabels(app.agentRailMenu(ui.RailStride)); !strings.Contains(labels, "New chat New incognito chat Older sessions") {
		t.Fatalf("the menu of a program has %s", labels)
	}
	usage := &usageAccount{id: "router", name: "Router", supported: true}
	app.errand.usage.accounts = []*usageAccount{usage}
	app.showHeaderUsage(usage, accounting.PlanUsage{ReadAt: time.Now(), Windows: []accounting.PlanWindow{{Minutes: 300, UsedPercent: 18}}}, false)
	_ = app.View()
	r, ok := app.screenRectOf(ui.NewID(agentrail.ScreenID, "router"))
	if !ok {
		t.Fatal("an account with usage is not on the rail")
	}
	for _, msg := range []tea.Msg{tea.MouseClickMsg{X: r.X + 2, Y: r.Y, Button: tea.MouseLeft}, tea.MouseReleaseMsg{X: r.X + 2, Y: r.Y, Button: tea.MouseLeft}} {
		_, command := app.Update(msg)
		runAppCommand(t, app, command)
	}
	st, _, _ := app.contextMenuLevel(0)
	if app.sessions.lifecyclePending || st == nil || !app.overlayHost.IsOpen(ui.OverlayContextMenu) {
		t.Fatal("the click did not open the usage")
	}
	if labels := menuLabels(st); strings.Contains(labels, "New chat") || !strings.Contains(labels, "5-hour") || !strings.Contains(labels, "Account settings") {
		t.Fatalf("the menu of an account has %s", labels)
	}
}

// The lower end of the rail has MCP servers, background jobs and Notices. The
// footer has their counts only without the rail.
func TestRailOpensActivityPages(t *testing.T) {
	app := railApp(t)
	app.Update(tea.WindowSizeMsg{Width: 150, Height: 42})
	app.ws.Status().Notify(statuscenter.NotificationRecord{Summary: "Look here"})
	counts := func() int {
		n := 0
		for _, segment := range app.footerStatusSegments() {
			if strings.HasPrefix(segment.Action, "workspace.") {
				n++
			}
		}
		return n
	}
	app.Update(tea.WindowSizeMsg{Width: agentRailShell - 1, Height: 42})
	_ = app.View()
	if counts() != 1 {
		t.Fatal("a narrow window lost the count of Notices")
	}
	app.Update(tea.WindowSizeMsg{Width: 150, Height: 42})
	app.forceFrame()
	_ = app.View()
	if counts() != 0 {
		t.Fatal("the footer repeats the counts of the rail")
	}
	r, ok := app.screenRectOf(ui.NewID(agentrail.ScreenID, "notices"))
	if !ok {
		t.Fatal("the rail has no Notices")
	}
	last, _ := app.screenRectOf(agentrail.ScreenID)
	if r.Y+r.H != last.Y+last.H {
		t.Fatalf("Notices end at row %d of a rail that ends at %d", r.Y+r.H, last.Y+last.H)
	}
	for _, msg := range []tea.Msg{tea.MouseClickMsg{X: r.X + 2, Y: r.Y + 1, Button: tea.MouseLeft}, tea.MouseReleaseMsg{X: r.X + 2, Y: r.Y + 1, Button: tea.MouseLeft}} {
		_, command := app.Update(msg)
		runAppCommand(t, app, command)
	}
	if !app.workspacePageShown(workspacehub.TabNotices) {
		t.Fatal("the click did not open Notices")
	}
}

func TestRailTogglesOnlyItsVisiblePage(t *testing.T) {
	for _, placement := range []string{"dock", "tab", "window"} {
		t.Run(placement, func(t *testing.T) {
			app := railApp(t)
			app.Update(tea.WindowSizeMsg{Width: 150, Height: 42})
			app.forceFrame()
			app.View()
			press := func(tab workspacehub.Tab) {
				t.Helper()
				r, ok := app.screenRectOf(ui.NewID(agentrail.ScreenID, string(tab)))
				if !ok || r.Empty() {
					t.Fatalf("missing %s", tab)
				}
				x, y := r.X+r.W/2, r.Y+r.H/2
				for _, msg := range []tea.Msg{tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft}, tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft}} {
					_, cmd := app.Update(msg)
					runAppCommand(t, app, cmd)
				}
				app.View()
			}
			for _, tab := range []workspacehub.Tab{workspacehub.TabTools, workspacehub.TabJobs, workspacehub.TabNotices} {
				press(tab)
				if !app.workspacePageShown(tab) {
					t.Fatalf("first press did not open %s", tab)
				}
				if placement == "tab" {
					app.openPanelAsTab(termdock.PanelWorkspace)
				} else if placement == "window" {
					app.openPanelAsWindow(termdock.PanelWorkspace)
				}
				app.View()
				other := workspacehub.TabJobs
				if tab == other {
					other = workspacehub.TabNotices
				}
				press(other)
				if !app.workspacePageShown(other) {
					t.Fatalf("switch from %s to %s closed the panel", tab, other)
				}
				press(tab)
				if !app.workspacePageShown(tab) {
					t.Fatalf("switch back to %s failed", tab)
				}
				press(tab)
				if app.workspaceHubShown() || app.panelTab(termdock.PanelWorkspace) != nil {
					t.Fatalf("second press left %s open", tab)
				}
				r, _ := app.screenRectOf(ui.NewID(agentrail.ScreenID, string(tab)))
				rail, _ := app.screenRectOf(agentrail.ScreenID)
				if place, ok := app.activity.rail.PlaceAt(r.Y - rail.Y); !ok || place.Open {
					t.Fatalf("closed %s still marked active", tab)
				}
			}
		})
	}
}
