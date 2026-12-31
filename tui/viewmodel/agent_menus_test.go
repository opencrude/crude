package viewmodel

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
	"crude/tui/window"
	"crude/workspace"
)

func menuSection(menu *ui.ContextMenuState, label string) (ui.ContextMenuSection, bool) {
	if menu == nil {
		return ui.ContextMenuSection{}, false
	}
	for _, section := range menu.Sections {
		if section.SectionLabel == label {
			return section, true
		}
	}
	return ui.ContextMenuSection{}, false
}

func menuRow(t *testing.T, section ui.ContextMenuSection, label string) ui.ContextMenuItem {
	t.Helper()
	for _, item := range section.Items {
		if item.Label == label {
			return item
		}
	}
	t.Fatalf("missing %q in %q", label, section.SectionLabel)
	return ui.ContextMenuItem{}
}

func preparedRows(menu *ui.ContextMenuState) []ui.ContextMenuItem {
	if menu.Prepare != nil {
		load := menu.Prepare
		menu.Prepare = nil
		load(menu)
	}
	var rows []ui.ContextMenuItem
	for _, section := range menu.Sections {
		rows = append(rows, section.Items...)
	}
	return rows
}

// The tab rail starts and restores agents in the pane that was clicked: New
// agent, New incognito chat, New agent with (a searchable list of the roles
// and profiles that can lead a session) and Restore agent (a searchable list
// of minimized and earlier agents with their state).
func TestTabRailStartsAndRestoresAgents(t *testing.T) {
	one := newRemoteJourneyShell(t, remoteJourneyRuntime(t, "http://127.0.0.1:1"), t.TempDir())
	app := one.app
	first := remoteJourneyCreate(t, one)
	app.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	_ = app.View()
	rail := func() *ui.ContextMenuState {
		t.Helper()
		tab := app.Win.TabByTitle(app.agentTabTitle(first))
		if tab == nil {
			t.Fatal("agent tab is missing")
		}
		x, y := paneTabPoint(t, app, tab.ID)
		menu := app.buildTabBarContextMenu(tea.Mouse{X: x, Y: y})
		if menu == nil {
			t.Fatal("no tab menu")
		}
		return menu
	}
	agents, ok := menuSection(rail(), "Chats")
	if !ok {
		t.Fatal("the tab menu has no Chats section")
	}
	var labels []string
	for _, item := range agents.Items {
		labels = append(labels, item.Label)
	}
	if strings.Join(labels, ",") != "New chat,New incognito chat,New chat with,Open a chat" {
		t.Fatalf("agent rows = %q", labels)
	}
	if row := menuRow(t, agents, "New chat"); row.Detail != ui.FormatShortcut(app.actionRegistry.HintFor("pane.new-session")) {
		t.Fatalf("New chat shows %q", row.Detail)
	}
	with := menuRow(t, agents, "New chat with").Submenu
	if with == nil || with.SearchPlaceholder == "" {
		t.Fatal("New chat with is not a searchable submenu")
	}
	var roles []string
	for _, row := range preparedRows(with) {
		roles = append(roles, row.Label)
	}
	if !slices.Contains(roles, "Main Agent") || !slices.Contains(roles, "Researcher") || !slices.Contains(roles, "Crafter") || slices.Contains(roles, "Errand") {
		t.Fatalf("New chat with lists %q", roles)
	}
	if restore := menuRow(t, agents, "Open a chat"); !restore.Disabled || restore.Submenu != nil {
		t.Fatalf("Open a chat without agents to restore: %+v", restore)
	}
	group := app.Win.GroupOf(app.Win.TabByTitle(app.agentTabTitle(first)).ID)
	roots := func() []string {
		var ids []string
		for _, root := range app.ws.AgentMgr().Orchestrators() {
			if !workspace.SessionIsErrand(app.ws.SessionsByAgent()[root.ID]) {
				ids = append(ids, root.ID)
			}
		}
		return ids
	}

	// New incognito chat: private before its tab appears, in this pane.
	menuRow(t, agents, "New incognito chat").Action()
	var private string
	remoteJourneyUntil(t, []remoteJourneyShell{one}, func() bool {
		for _, id := range roots() {
			if id != first && agentTabPresent(app, id) {
				private = id
			}
		}
		return private != ""
	})
	if owner := app.ws.SessionForAgent(private); owner == nil || !owner.Incognito {
		t.Fatal("New incognito chat opened a saved agent")
	}
	if app.Win.GroupOf(app.Win.TabByTitle(app.agentTabTitle(private)).ID) != group {
		t.Fatal("the new agent did not open in the clicked pane")
	}

	// New agent with Researcher leads the new session with that role.
	agents, _ = menuSection(rail(), "Chats")
	for _, row := range preparedRows(menuRow(t, agents, "New chat with").Submenu) {
		if row.Label == "Researcher" {
			row.Action()
		}
	}
	var researcher string
	remoteJourneyUntil(t, []remoteJourneyShell{one}, func() bool {
		for _, id := range roots() {
			if owner := app.ws.SessionForAgent(id); id != first && id != private && owner != nil && owner.Settings != nil {
				researcher = id
			}
		}
		return researcher != ""
	})
	if role := app.ws.SessionForAgent(researcher).Settings.Effective.SessionMainAgent; role != "researcher" {
		t.Fatalf("New chat with Researcher started %q", role)
	}

	// Restore agent lists a minimized agent with its state and opens it.
	app.minimizeAgent(first)
	_ = app.View()
	tab := app.Win.TabByTitle(app.agentTabTitle(private))
	x, y := paneTabPoint(t, app, tab.ID)
	agents, _ = menuSection(app.buildTabBarContextMenu(tea.Mouse{X: x, Y: y}), "Chats")
	restore := menuRow(t, agents, "Open a chat").Submenu
	if restore == nil || restore.SearchPlaceholder == "" {
		t.Fatal("Open a chat is not a searchable submenu")
	}
	minimized, ok := menuSection(restore, "Today")
	if !ok || len(minimized.Items) != 1 || minimized.Items[0].ID != "agent:"+first {
		t.Fatalf("Open a chat = %+v", restore.Sections)
	}
	minimized.Items[0].Action()
	remoteJourneyUntil(t, []remoteJourneyShell{one}, func() bool { return agentTabPresent(app, first) })
	if app.Win.GroupOf(app.Win.TabByTitle(app.agentTabTitle(first)).ID) != group {
		t.Fatal("the restored agent did not open in the clicked pane")
	}
}

// A blank tab rail and an empty pane offer the same agent rows as a tab.
func TestBlankRailAndEmptyPaneShareAgentRows(t *testing.T) {
	app, _ := newInputContractEditorApp(t, "rail.go")
	app.paintShellFrame()
	group := app.Win.ActiveGroup()
	tab := app.Win.ActiveTab()
	x, y := paneTabPoint(t, app, tab.ID)
	g := app.panes.layout.groups[group]
	r, _ := app.screenRectOf(g.tabs.ID())
	// The menu of + is the menu of its arrow, also on a right-click.
	for _, button := range []ui.Rect{g.tabs.NewButtonBounds(), g.tabs.NewMenuBounds()} {
		if menu := app.buildTabBarContextMenu(tea.Mouse{X: r.X + button.X + 1, Y: y}); button.Empty() || menu == nil || menu.Title != "New tab" {
			t.Fatalf("the menu at %+v is %+v", button, menu)
		}
	}
	blankX := -1
	for cx := r.X + g.tabs.NewButtonBounds().X - 1; cx > x; cx-- {
		if at, index := app.paneRailAt(cx, y); at == group && index < 0 {
			blankX = cx
			break
		}
	}
	if blankX < 0 {
		t.Fatal("the tab strip has no blank cell")
	}
	blank := app.buildTabBarContextMenu(tea.Mouse{X: blankX, Y: y})
	if blank == nil || blank.Title != "Pane" {
		t.Fatalf("blank rail menu = %+v (tab at %d,%d)", blank, x, y)
	}
	for _, menu := range []*ui.ContextMenuState{blank, app.paneContextMenu(app.Win.ActiveGroup())} {
		agents, ok := menuSection(menu, "Chats")
		if !ok || len(agents.Items) != 4 || agents.Items[0].Label != "New chat" || agents.Items[3].Label != "Open a chat" {
			t.Fatalf("%s menu agents = %+v", menu.Title, agents.Items)
		}
		// This workspace connection cannot enroll Incognito agents.
		if !menuRow(t, agents, "New incognito chat").Disabled {
			t.Fatal("Incognito offered without a connection that supports it")
		}
	}
	if _, ok := menuSection(blank, "Chats"); !ok || window.GroupID(0) == group {
		t.Fatal("no group")
	}
}
