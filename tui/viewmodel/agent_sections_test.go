package viewmodel

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/collaboration"
	"crude/agent/memory"
	"crude/tui/screens/activitylist"

	"crude/tui/ui"
	"crude/workspace"
	"crude/workspace/agentstate"
)

// newAgentsViewApp is a real local workspace with saved agents in its
// registry and the Agents view on screen.
func newAgentsViewApp(t *testing.T, prompts ...string) *App {
	t.Helper()
	app := newTransitionApp(t)
	app.Theme.Tree.Config.UseNerdFont = new(false)
	app.rootHost.Tokens().Rebuild(app.Theme)
	_, _ = app.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	for index, prompt := range prompts {
		id := "saved-" + string(rune('a'+index))
		seedWorkspaceSession(t, app, id, "Original request: "+prompt)
		saveAgentHistory(t, app, id, prompt, "Investigated the workspace", "completed")
	}
	// The core publishes a new registry after a session changes; the shell
	// marks its cache stale (applyReplicaChanges) and reads it once.
	app.workspaces.sessions.stale = true
	app.setActivity(activityAgents, true)
	return app
}

// agentsPanel presents a frame and returns the painted rows of the Agents
// panel without the divider column, trimmed on the right.
func agentsPanel(t *testing.T, app *App) []string {
	t.Helper()
	app.paintShellFrame()
	rect, ok := app.rootHost.ScreenRect(activitylist.ScreenID)
	if !ok || rect.Empty() {
		t.Fatal("the Agents panel is not on screen")
	}
	rows := make([]string, rect.H)
	for y := range rect.H {
		line := []rune(rowTextFrom(app, rect.Y+y, rect.X))
		rows[y] = strings.TrimRight(string(line[:min(len(line), rect.W-1)]), " ")
	}
	return rows
}

func panelRow(rows []string, text string) int {
	for y, row := range rows {
		if strings.Contains(row, text) {
			return y
		}
	}
	return -1
}

func clickAgentsPanel(t *testing.T, app *App, rows []string, text string) {
	t.Helper()
	y := panelRow(rows, text)
	if y < 0 {
		t.Fatalf("the Agents panel does not show %q:\n%s", text, strings.Join(rows, "\n"))
	}
	rect, _ := app.rootHost.ScreenRect(activitylist.ScreenID)
	x := rect.X + len([]rune(rows[y][:strings.Index(rows[y], text)]))
	_, cmd := app.Update(tea.MouseClickMsg{X: x, Y: rect.Y + y, Button: tea.MouseLeft})
	runAppCommand(t, app, cmd)
	_, cmd = app.Update(tea.MouseReleaseMsg{X: x, Y: rect.Y + y, Button: tea.MouseLeft})
	runAppCommand(t, app, cmd)
}

// clickAgentsFold taps the fold chevron at the end of the row of label.
func clickAgentsFold(t *testing.T, app *App, rows []string, label string) {
	t.Helper()
	y := panelRow(rows, label)
	if y < 0 {
		t.Fatalf("the Agents panel does not show %q:\n%s", label, strings.Join(rows, "\n"))
	}
	runes := []rune(rows[y])
	x := -1
	for i, r := range runes {
		if r == '▾' || r == '▴' {
			x = i
		}
	}
	if x < 0 {
		t.Fatalf("%q has no fold chevron at its end: %q", label, rows[y])
	}
	rect, _ := app.rootHost.ScreenRect(activitylist.ScreenID)
	_, cmd := app.Update(tea.MouseClickMsg{X: rect.X + x, Y: rect.Y + y, Button: tea.MouseLeft})
	runAppCommand(t, app, cmd)
	_, cmd = app.Update(tea.MouseReleaseMsg{X: rect.X + x, Y: rect.Y + y, Button: tea.MouseLeft})
	runAppCommand(t, app, cmd)
}

// Open and saved chats share a list. A saved chat occurs once, by title.
func TestAgentsViewShowsCurrentAndPreviousAgents(t *testing.T) {
	app := newAgentsViewApp(t, "Fix compiler warnings", "Improve documentation")
	if err := wsOf(app).WorkspaceDB.SetAgentName("saved-a", "Ada"); err != nil {
		t.Fatal(err)
	}
	app.workspaces.sessions.stale = true
	rows := agentsPanel(t, app)
	if panelRow(rows, "Search") != 0 || panelRow(rows, newChatTitle) != 1 || panelRow(rows, "Current agents") != -1 || panelRow(rows, "Previous agents") != -1 {
		t.Fatalf("search, start and chats: %v", rows)
	}
	titled, unnamed := panelRow(rows, "Fix compiler"), panelRow(rows, "Improve docum")
	if titled < 3 || unnamed < 3 || titled-unnamed != 1 && unnamed-titled != 1 || panelRow(rows, "Original request") >= 0 {
		t.Fatalf("expected adjacent titles, not prompts: %v", rows)
	}

	item, ok := app.activity.list.ItemAtLocalY(titled)
	if !ok || item.ID != sidebarItemPreviousPrefix+"saved-a" || !strings.Contains(item.Tooltip, "Ada") || !strings.Contains(item.Tooltip, "now") || strings.Contains(rows[titled], "Ada ·") {
		t.Fatalf("name and recency must move with the chat: %+v", item)
	}
	// A registry change reaches the open view without a new attachment.
	seedWorkspaceSession(t, app, "saved-new", "A long prompt that is not a title")
	saveAgentHistory(t, app, "saved-new", "Ship the release", "Checked the release build", "blocked")
	m := workspace.AgentNotice{Type: workspace.NoticeMemorySaved, SummaryChanged: true}
	app.presentAgentNotice(m)
	if rows = agentsPanel(t, app); panelRow(rows, "Ship the rel") < 3 {
		t.Fatalf("a new saved agent did not appear:\n%s", strings.Join(rows, "\n"))
	}
	app.RemoveOrchestrator("agent-1")
	rows = agentsPanel(t, app)
	if panelRow(rows, newChatTitle) != 1 || panelRow(rows, "Active") >= 0 || strings.TrimSpace(rows[4]) == "" || panelRow(rows, "Ship the rel") < 3 {
		t.Fatalf("empty group reserved rows: %v", rows)
	}
}

func TestWorkingChatMovesFirstWithoutHidingSavedChats(t *testing.T) {
	app := newAgentsViewApp(t, "Fix compiler warnings")
	if panelRow(agentsPanel(t, app), "Fix compiler") < 0 {
		t.Fatal("saved chat missing")
	}
	node := app.ws.AgentMgr().AddOrchestrator("busy", &agentstate.State{Streaming: true})
	for frame := range 3 {
		rows := agentsPanel(t, app)
		first, ok := app.activity.list.ItemAtLocalY(4)
		if panelRow(rows, "Active") != 3 || !ok || first.ID != "agent:busy" || !first.Busy || panelRow(rows, "Fix compiler") <= 4 {
			t.Fatalf("frame %d lost the working or saved chat: %+v %v", frame, first, rows)
		}
	}
	node.State.Streaming = false
	if rows := agentsPanel(t, app); panelRow(rows, "Active") >= 0 || panelRow(rows, "Fix compiler") < 0 {
		t.Fatalf("old working group survived: %v", rows)
	}
}

func TestAgentsSearchFindsCurrentAndPreviousAgents(t *testing.T) {
	app := newAgentsViewApp(t, "Fix compiler warnings", "Improve documentation")
	app.ws.AgentMgr().AddOrchestrator("busy", &agentstate.State{Streaming: true})
	if rows := agentsPanel(t, app); panelRow(rows, "Active") < 0 || panelRow(rows, "Fix compiler") < 0 {
		t.Fatal("working and saved chats must both be visible")
	}
	app.setFocusTree()
	app.rootHost.Focus(activitylist.FilterID)
	for _, r := range "compiler" {
		_, cmd := app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
		runAppCommand(t, app, cmd)
	}
	rows := agentsPanel(t, app)
	if panelRow(rows, "Fix compiler") < 0 || panelRow(rows, "Improve docum") >= 0 || panelRow(rows, "Active") >= 0 || panelRow(rows, newChatTitle) != 1 {
		t.Fatalf("search did not filter chats: %v", rows)
	}
	if item, ok := app.activity.list.SelectedItem(); !ok || item.ID != sidebarItemPreviousPrefix+"saved-a" {
		t.Fatalf("search selected %+v", item)
	}
	for range "compiler" {
		_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
		runAppCommand(t, app, cmd)
	}
	if rows = agentsPanel(t, app); panelRow(rows, "Fix compiler") < 0 || panelRow(rows, "Improve docum") < 0 || panelRow(rows, "Active") < 0 || panelRow(rows, newChatTitle) != 1 {
		t.Fatalf("clearing the search did not restore the groups:\n%s", strings.Join(rows, "\n"))
	}
}

// Ctrl+Alt+S and Enter, or one click as on a workspace row, open a saved
// agent from Previous agents. It becomes this run's agent and leaves
// Previous agents.
func TestPreviousAgentOpensFromTheAgentsView(t *testing.T) {
	for _, keyboard := range []bool{true, false} {
		t.Run(mapBool(keyboard, "keyboard", "mouse"), func(t *testing.T) {
			app := newAgentsViewApp(t, "Fix compiler warnings")
			if keyboard {
				app.setActivity(activityFiles, true)
				_, cmd := app.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl | tea.ModAlt})
				runAppCommand(t, app, cmd)
				agentsPanel(t, app)
				if app.activity.view != activityAgents || app.rootHost.Focused() != activitylist.ListID {
					t.Fatalf("Ctrl+Alt+S did not focus the Agents view: view=%v focus=%q", app.activity.view, app.rootHost.Focused())
				}
				if item, ok := app.activity.list.SelectedItem(); !ok || item.ID != sidebarItemPreviousPrefix+"saved-a" {
					t.Fatalf("keyboard is not on the saved agent: %+v", item)
				}
				_, cmd = app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
				runAppCommand(t, app, cmd)
			} else {
				// The reported defect: one click only selected the row.
				clickAgentsPanel(t, app, agentsPanel(t, app), "Fix compiler")
			}
			if app.ActiveSession == nil || app.ActiveSession.SessionID != "saved-a" {
				t.Fatalf("the saved agent did not open: %+v", app.ActiveSession)
			}
			requireSingleLiveChat(t, app, "saved-a")
			if row := findSidebarAgent(t, app, app.AgentView.ActiveID()); !row.Active {
				t.Fatalf("Current agents does not mark the opened agent: %+v", row)
			}
		})
	}
}

// A saved agent's menu opens it, offers reviewed cleanup, and copies its
// details. The view's own commands follow. A closed agent cannot be stopped.
func TestPreviousAgentMenu(t *testing.T) {
	app := newAgentsViewApp(t, "Fix compiler warnings")
	rows := agentsPanel(t, app)
	rect, _ := app.rootHost.ScreenRect(activitylist.ScreenID)
	menu := app.buildAgentSidebarContextMenu(tea.Mouse{X: rect.X + 3, Y: rect.Y + panelRow(rows, "Fix compiler")})
	if menu == nil {
		t.Fatal("a saved agent has no menu")
	}
	var labels []string
	var open func()
	clearAvailable := false
	for _, section := range menu.Sections {
		for _, item := range section.Items {
			labels = append(labels, item.Label)
			switch {
			case !item.Disabled && item.Label == "Open chat":
				open = item.Action
			case !item.Disabled && item.Label == "Delete chat…":
				clearAvailable = item.Action != nil
			}
		}
	}
	got := strings.Join(labels, ",")
	if got != "Open chat,Rename chat…,Delete chat…,Copy title,Copy agent name,Copy first prompt,Details,New chat,New incognito chat,New chat with,Show all chats,Select,Select all" || open == nil || !clearAvailable {
		t.Fatalf("menu=%s open=%v clear=%v", got, open != nil, clearAvailable)
	}
	answers := make(chan tea.Msg, 8)
	asyncIOStateFor(app).detachedMessageSink = func(msg tea.Msg) { answers <- msg }
	open()
	// The saved agent opens off Update; its answer comes back as a message.
	select {
	case msg := <-answers:
		_, cmd := app.Update(msg)
		runAppCommand(t, app, cmd)
	case <-time.After(8 * time.Second):
	}
	if app.ActiveSession == nil || app.ActiveSession.SessionID != "saved-a" {
		t.Fatal("Open agent did not open the saved agent")
	}
}

func saveAgentHistory(t *testing.T, app *App, id, title, summary, outcome string) {
	t.Helper()
	if err := wsOf(app).WorkspaceDB.Memory.SaveSessionSummary(t.Context(), memory.SessionSummary{
		SessionID: id, Title: title, Summary: summary, Outcome: outcome, TurnCount: 3,
	}); err != nil {
		t.Fatal(err)
	}
}

func TestAgentsSearchAndHoverUseSavedSummaryAndFindFoldedChildren(t *testing.T) {
	app := newAgentsViewApp(t, "Fix compiler warnings")
	_, _ = app.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	saveAgentHistory(t, app, "saved-a", "Fix compiler warnings", "Removed a redundant link flag", "completed")
	for _, reg := range []collaboration.AgentRegistration{
		{ID: "saved-root", SessionID: "saved-a"},
		{ID: "saved-child", SessionID: "child-log", ParentID: "saved-root"},
		{ID: "saved-grandchild", SessionID: "grandchild-log", ParentID: "saved-child"},
	} {
		if _, err := wsOf(app).Collaboration.RegisterAgent(t.Context(), reg); err != nil {
			t.Fatal(err)
		}
	}
	app.presentAgentNotice(workspace.AgentNotice{Type: workspace.NoticeMemorySaved, SummaryChanged: true})
	mgr := app.ws.AgentMgr()
	mgr.AddOrchestrator("root", agentstate.New("root", nil, nil))
	mgr.AddSubAgent("child", "root", "Link flag review", "", "researcher", &agentstate.State{Streaming: true})
	app.handleHostAction(&ui.Action{ID: activitylist.ActionToggleFold, Payload: findSidebarAgent(t, app, "root")})
	rows := agentsPanel(t, app)
	if panelRow(rows, "Link flag") >= 0 || !findSidebarAgent(t, app, "root").Busy {
		t.Fatalf("folded root lost its working status or showed its child: %v", rows)
	}
	app.setFocusTree()
	app.rootHost.Focus(activitylist.FilterID)
	for _, ch := range "link flag" {
		_, cmd := app.Update(tea.KeyPressMsg{Code: ch, Text: string(ch)})
		runAppCommand(t, app, cmd)
	}
	rows = agentsPanel(t, app)
	y := panelRow(rows, "Fix compiler")
	if y < 0 || panelRow(rows, "Link flag") < 0 {
		t.Fatalf("search did not find both summary and folded child: %v", rows)
	}
	rect, _ := app.rootHost.ScreenRect(activitylist.ScreenID)
	x := rect.X + 5
	_, _ = app.Update(tea.MouseMotionMsg{X: x, Y: rect.Y + y})
	target := app.tooltipTargetAt(x, rect.Y+y)
	if target == nil || !strings.HasPrefix(target.text, "Fix compiler warnings\n") || !strings.Contains(target.text, "test-model") || strings.Count(target.text, "\n") != 1 {
		t.Fatalf("the card is not the whole title and one line of facts: %+v", target)
	}
	row := findSidebarAgent(t, app, "child")
	logo := app.chatIcon(mgr.Node("child"))
	if row.Icon != logo || !row.Busy || row.Detail == "" || strings.Contains(row.Tooltip, "Tab closed") {
		t.Fatalf("running child without a tab was painted as minimized: %+v", row)
	}
	app.MinimizeAgent("child")
	if row = findSidebarAgent(t, app, "child"); row.Icon != logo || !row.Busy || row.Detail == "" || !strings.Contains(row.Tooltip, "Tab closed") {
		t.Fatalf("explicitly minimized child lost its running state: %+v", row)
	}
	for range "link flag" {
		_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
		runAppCommand(t, app, cmd)
	}
	if rows = agentsPanel(t, app); panelRow(rows, "Link flag") >= 0 || !app.agents.folded["root"] {
		t.Fatal("search changed the saved fold choice")
	}
}

func TestSavedChatWithoutSummaryUsesOnlyFirstSentence(t *testing.T) {
	app := newAgentsViewApp(t)
	seedWorkspaceSession(t, app, "without-title", "A first prompt is long enough. Other details stay off the row")
	app.workspaces.sessions.stale = true
	rows := agentsPanel(t, app)
	if panelRow(rows, "A first prompt") < 0 || panelRow(rows, "Other details") >= 0 {
		t.Fatalf("first sentence fallback failed: %v", rows)
	}
}

func TestPreviousAgentsShowSavedTreeAndFindFoldedDescendants(t *testing.T) {
	app := newAgentsViewApp(t, "Release notes", "Unrelated work")
	if err := wsOf(app).WorkspaceDB.SetAgentName("saved-a", "Mira"); err != nil {
		t.Fatal(err)
	}
	for _, reg := range []collaboration.AgentRegistration{
		{ID: "root-1", SessionID: "saved-a", Name: "Mira"},
		{ID: "root-2", SessionID: "saved-a", Name: "Mira"},
		{ID: "archive-child", SessionID: "child-log", ParentID: "root-1", Name: "Review API"},
		{ID: "archive-grandchild", SessionID: "grandchild-log", ParentID: "archive-child", Name: "Find broken links", State: collaboration.AgentClosed},
		{ID: "archive-sibling", SessionID: "sibling-log", ParentID: "root-2", Name: "Review copy", State: collaboration.AgentClosed},
	} {
		if _, err := wsOf(app).Collaboration.RegisterAgent(t.Context(), reg); err != nil {
			t.Fatal(err)
		}
	}
	app.workspaces.sessions.stale = true
	rows := agentsPanel(t, app)
	if y := panelRow(rows, "Release notes"); y < 0 || !strings.Contains(rows[y], "3 ▾") || panelRow(rows, "Review API") >= 0 {
		t.Fatalf("saved family must start folded with its count: %v", rows)
	}
	clickAgentsFold(t, app, rows, "Release notes")
	rows = agentsPanel(t, app)
	clickAgentsFold(t, app, rows, "Review API")
	rows = agentsPanel(t, app)
	root, child, grandchild := panelRow(rows, "Release notes"), panelRow(rows, "Review API"), panelRow(rows, "Find broken links")
	if root < 0 || child != root+1 || grandchild != child+1 || panelRow(rows, "Review copy") != grandchild+1 ||
		!strings.Contains(rows[child], "├─") || !strings.Contains(rows[grandchild], "│  └─") {
		t.Fatalf("saved tree is missing or out of order: %v", rows)
	}
	clickAgentsFold(t, app, rows, "Release notes")
	rows = agentsPanel(t, app)
	if panelRow(rows, "Review API") >= 0 || panelRow(rows, "Review copy") >= 0 {
		t.Fatalf("fold left saved descendants visible: %v", rows)
	}
	app.setFocusTree()
	app.rootHost.Focus(activitylist.FilterID)
	const query = "brokne  links"
	// Misspell and transpose letters with irregular spaces. Restore the
	// ancestor chain without opening the whole family.
	for _, ch := range query {
		_, cmd := app.Update(tea.KeyPressMsg{Code: ch, Text: string(ch)})
		runAppCommand(t, app, cmd)
	}
	rows = agentsPanel(t, app)
	if panelRow(rows, "Release notes") < 0 || panelRow(rows, "Review API") < 0 || panelRow(rows, "Find broken links") < 0 ||
		panelRow(rows, "Review copy") >= 0 || panelRow(rows, "Unrelated work") >= 0 {
		t.Fatalf("search did not reveal the match and its ancestors only: %v", rows)
	}
	for range query {
		_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
		runAppCommand(t, app, cmd)
	}
	if rows = agentsPanel(t, app); panelRow(rows, "Review API") >= 0 || panelRow(rows, "Release notes") < 0 {
		t.Fatalf("search did not restore the fold: %v", rows)
	}
	for _, ch := range "mria" {
		_, cmd := app.Update(tea.KeyPressMsg{Code: ch, Text: string(ch)})
		runAppCommand(t, app, cmd)
	}
	if rows = agentsPanel(t, app); panelRow(rows, "Release notes") < 0 || panelRow(rows, "Review API") >= 0 || panelRow(rows, "Unrelated work") >= 0 {
		t.Fatalf("name typo did not find just the main agent: %v", rows)
	}
	for range "mria" {
		_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
		runAppCommand(t, app, cmd)
	}
	rows = agentsPanel(t, app)
	clickAgentsFold(t, app, rows, "Release notes")
	rows = agentsPanel(t, app)
	// One click on a saved subagent opens its parent's conversation.
	clickAgentsPanel(t, app, rows, "Find broken links")
	if app.ActiveSession == nil || app.ActiveSession.SessionID != "saved-a" {
		t.Fatal("saved child did not open its parent")
	}
	requireSingleLiveChat(t, app, "saved-a")
	if rows = agentsPanel(t, app); panelRow(rows, "Review API") >= 0 {
		t.Fatalf("saved branch remained visible: %v", rows)
	}
}

func requireSingleLiveChat(t *testing.T, app *App, id string) {
	t.Helper()
	agentsPanel(t, app)
	live := 0
	for _, item := range app.sidebarChats() {
		if item.ID == sidebarItemPreviousPrefix+id {
			t.Fatalf("reopened session %q still has a saved row", id)
		}
		if item.ID == "agent:"+app.AgentView.ActiveID() {
			live++
		}
	}
	if app.ActiveSession == nil || app.ActiveSession.SessionID != id || live != 1 {
		t.Fatalf("expected one live row for %s, got %d", id, live)
	}
}
