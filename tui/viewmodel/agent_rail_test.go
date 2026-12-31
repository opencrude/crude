package viewmodel

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/agent/provider"
	"crude/tui/rendering"
	"crude/tui/screens/agentrail"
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
	if _, ok := app.chooseAgentAccount(newAgentRequest{role: "errand", first: "hello"}); ok {
		t.Fatal("a named role asks for an account")
	}
	if _, ok := app.chooseAgentAccount(newAgentRequest{first: "hello"}); !ok || !app.overlayHost.IsOpen(ui.OverlayContextMenu) {
		t.Fatal("nothing asks for the account")
	}
	_ = app.View()
	st, _, _ := app.contextMenuLevel(0)
	labels := menuLabels(st)
	for _, want := range []string{"Claude", "Router", "Choose for every new agent…"} {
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
	menu := app.agentRailMenu(0)
	text := ""
	for _, section := range menu.Sections {
		for _, item := range section.Items {
			text += item.Label + "|" + item.Detail + "\n"
		}
	}
	for _, want := range []string{"New agent|\n", "New incognito agent|", "5-hour|82% left", "Weekly|43% left", "Account settings|", "Manage accounts|", "Hide this bar|"} {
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
		return end(rail.Y), end(len(lines) - 1)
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
	for _, want := range []string{"New agent", "New incognito agent", "New agent with", "Restore agent", "Claude", "Router", "New terminal", "New file", "Open file…"} {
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

// "New agent with" offers the accounts and agent programs too, not only roles.
func TestNewAgentWithListsAccounts(t *testing.T) {
	app := railApp(t)
	menu := app.newAgentWithMenu(0)
	menu.Prepare(menu)
	if labels := menuLabels(menu); !strings.Contains(labels, "Main Agent") || !strings.Contains(labels, "Claude") || !strings.Contains(labels, "Router") {
		t.Fatalf("the menu has %s", labels)
	}
}

// Every list of agents says what works behind a name: the model of a role and
// the account that it is on, and the model of each account.
func TestAgentListsNameTheModel(t *testing.T) {
	main := setting.Category{AccountID: "router", Model: "gpt-main"}
	agents := setting.Agents{
		Categories:    map[string]setting.Category{"default": main, "researcher": {}, "crafter": {AccountID: "claude", Model: "opus"}},
		AgentProfiles: map[string]setting.AgentProfile{"docs": {Category: "researcher"}},
	}
	accounts := map[string]provider.Account{
		"router": {ID: "router", ProviderID: "openrouter", Label: "Router"}, "second": {ID: "second", ProviderID: "openrouter", Label: "Second"},
		"claude": {ID: "claude", ProviderID: "acp", Label: "Claude", Connection: provider.Template{APIStandard: provider.AgentProtocolID}},
	}
	for id, want := range map[string]string{"default": "gpt-main · Router", "researcher": "gpt-main · Router", "crafter": "opus · Claude", "profile/docs": "gpt-main · Router"} {
		if got := roleFacts(agents, accounts, id); got != want {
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

// The start page offers the accounts and agent programs as well. The one that a
// person picks leads the session, until its account is removed.
func TestStartPageOffersEveryAgent(t *testing.T) {
	app := railApp(t)
	app.openLauncher()
	menu := app.launcherLeadMenu()
	menu.Prepare(menu)
	labels := menuLabels(menu)
	for _, want := range []string{"Main Agent", "Claude", "Router"} {
		if !strings.Contains(labels, want) {
			t.Fatalf("the start page offers %s, without %s", labels, want)
		}
	}
	menuItem(t, menu, "Claude").Action()
	if place := app.launcherPlace(); place.Account != "claude" || place.Lead != "Claude" || place.Role != "" {
		t.Fatalf("the prompt names %+v", place)
	}
	menu.Prepare(menu)
	if !menuItem(t, menu, "Claude").Checked || menuItem(t, menu, "Main Agent").Checked {
		t.Fatal("the menu does not mark the agent that leads")
	}
	app.activity.agents.accounts = nil
	if place := app.launcherPlace(); place.Account != "" || place.Lead != "" {
		t.Fatalf("a removed account still leads: %+v", place)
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
