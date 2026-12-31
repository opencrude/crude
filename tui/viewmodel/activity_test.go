package viewmodel

import (
	"encoding/json"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/filetree"
	"crude/tui/screens/activitybar"
	"crude/tui/screens/activitylist"
	"crude/tui/ui"
	"crude/tui/viewstate"
	"crude/workspace/agentstate"
)

func TestActivityBarAlwaysMounted(t *testing.T) {
	app := newFullTestApp(t)
	app.Tree.Visible = false
	app.paintShellFrame()
	if !app.shellSlotActive(shellActivitySlot) {
		t.Fatal("activity rail must stay mounted when the sidebar content is hidden")
	}
	lay := app.computeLayout()
	if lay.SidebarW != activitybar.Width {
		t.Fatalf("hidden sidebar SidebarW=%d want activity rail %d", lay.SidebarW, activitybar.Width)
	}
}

func TestToggleActivityShowsListAndFocusesSidebar(t *testing.T) {
	app := newFullTestApp(t)
	model := filetree.NewFileTreeModel(t.TempDir())
	app.Tree = NewTreeState(model, 24)
	app.Tree.Visible = true
	app.tree.screen.SetModel(model)

	app.toggleActivity(activityAgents)
	app.paintShellFrame()
	if app.activity.view != activityAgents {
		t.Fatalf("activityView=%v want agents", app.activity.view)
	}
	if !app.Tree.Visible {
		t.Fatal("toggleActivity should reveal sidebar content")
	}
	if app.focusTarget() != FocusTree {
		t.Fatalf("focusTarget=%v want FocusTree", app.focusTarget())
	}
	if id := app.rootHost.HitTest(activitybar.Width+2, 5); id != activitylist.ListID {
		t.Fatalf("HitTest list=%q want %q", id, activitylist.ListID)
	}
}

func TestToggleActivitySameViewHidesContent(t *testing.T) {
	app := newFullTestApp(t)
	model := filetree.NewFileTreeModel(t.TempDir())
	app.Tree = NewTreeState(model, 24)
	app.tree.screen.SetModel(model)
	app.toggleActivity(activityAgents)
	if !app.Tree.Visible {
		t.Fatal("first toggle should show the agents list")
	}
	app.toggleActivity(activityAgents)
	if app.Tree.Visible {
		t.Fatal("second toggle of the same view should hide sidebar content")
	}
}

func TestActivityBarClickSelectsView(t *testing.T) {
	app := newFullTestApp(t)
	model := filetree.NewFileTreeModel(t.TempDir())
	app.Tree = NewTreeState(model, 24)
	app.tree.screen.SetModel(model)
	app.paintShellFrame()

	res := app.rootHost.Handle(tea.MouseClickMsg{
		X: 1, Y: app.shellTopRow() + activitybar.RowStride, Button: tea.MouseLeft,
	})
	if res.Action == nil || res.Action.ID != activitybar.ActionSelect {
		t.Fatalf("action=%v want %s", res.Action, activitybar.ActionSelect)
	}
	view, ok := res.Action.Payload.(activitybar.View)
	if !ok || view != activitybar.ViewAgents {
		t.Fatalf("payload=%v want agents", res.Action.Payload)
	}
	_ = app.handleHostAction(res.Action)
	if app.activity.view != activityAgents {
		t.Fatalf("activityView=%v want agents", app.activity.view)
	}
}

func TestTerminalOverlayIDsAreDynamicKeepRoute(t *testing.T) {
	id := ui.TerminalOverlayID("t1")
	if id != "terminal/t1" {
		t.Fatalf("id=%q", id)
	}
	if !ui.IsTerminalOverlay(id) {
		t.Fatal("expected terminal overlay")
	}
	got, ok := ui.TerminalIDFromOverlay(id)
	if !ok || got != "t1" {
		t.Fatalf("TerminalIDFromOverlay=%q %v", got, ok)
	}
	if ui.IsTerminalOverlay(ui.OverlayCommandPalette) {
		t.Fatal("the command palette is not a terminal overlay")
	}
	if ui.DefaultOverlayPolicy().Outside != ui.OutsideKeepAndRoute {
		t.Fatal("floating terminals use DefaultOverlayPolicy KeepRoute")
	}
}

func TestAgentSidebarProjectsAgentForest(t *testing.T) {
	app := newFullTestApp(t)
	app.Theme.Tree.Config.UseNerdFont = new(true)
	app.rootHost.SetTheme(app.Theme)
	root := app.ws.AgentMgr().AddOrchestrator("root", agentstate.New("root", nil, nil))
	root.Category = "default"
	child := app.ws.AgentMgr().AddSubAgent("child-a", "root", "Research", "model-a", "researcher", agentstate.New("child-a", nil, nil))
	app.ws.AgentMgr().AddSubAgent("child-b", "root", "Build", "model-b", "crafter", agentstate.New("child-b", nil, nil))
	child.State.Running = true

	items := app.chatRows(&app.agents.chats, false)
	if len(items) < 1 || !items[0].Header || items[0].Selectable() {
		t.Fatalf("chat group=%#v", items)
	}
	if len(items) != 4 {
		t.Fatalf("items=%#v", items)
	}
	if row := findSidebarAgent(t, app, "root"); row.Depth != 0 || row.Label != newChatTitle {
		t.Fatalf("root row=%#v", row)
	}
	if row := findSidebarAgent(t, app, "child-a"); row.Depth != 1 || row.TreeLast || row.Label != "Research" {
		t.Fatalf("first child row=%#v", row)
	}
	if row := findSidebarAgent(t, app, "child-b"); row.Depth != 1 || !row.TreeLast || row.Label != "Build" || row.Icon != "\U000f06a9" {
		t.Fatalf("last child row=%#v", row)
	}
	app.AgentView.Minimize("child-b", false)
	// Minimizing hides a tab; it is a word, not an icon that looks like a state.
	if row := findSidebarAgent(t, app, "child-b"); !strings.Contains(row.Tooltip, "Tab closed") || row.Icon != "\U000f06a9" {
		t.Fatalf("minimized child row=%#v", row)
	}
	child.State.Running = false
	if row := findSidebarAgent(t, app, "root"); !row.Folded || len(app.chatRows(&app.agents.chats, false)) != 2 {
		t.Fatal("the automatic disclosure did not fold when the last child stopped")
	}
}

// Idle descendants start folded, but the same disclosure can show them for
// review without changing the saved agent inventory.
func TestAgentSidebarFoldsAndUnfoldsSubtree(t *testing.T) {
	app := newFullTestApp(t)
	root := app.ws.AgentMgr().AddOrchestrator("root", agentstate.New("root", nil, nil))
	root.Category = "default"
	app.ws.AgentMgr().AddSubAgent("child-a", "root", "Research", "model-a", "researcher", agentstate.New("child-a", nil, nil))
	app.ws.AgentMgr().AddSubAgent("child-b", "root", "Build", "model-b", "crafter", agentstate.New("child-b", nil, nil))

	parent := findSidebarAgent(t, app, "root")
	if !parent.Foldable || !parent.Folded || len(app.chatRows(&app.agents.chats, false)) != 2 {
		t.Fatalf("an idle family must start folded: %#v", app.chatRows(&app.agents.chats, false))
	}

	app.handleHostAction(&ui.Action{ID: activitylist.ActionToggleFold, Payload: parent})
	if len(app.chatRows(&app.agents.chats, false)) != 4 || findSidebarAgent(t, app, "child-a").Foldable {
		t.Fatalf("disclosure did not show the idle children: %#v", app.chatRows(&app.agents.chats, false))
	}
	app.handleHostAction(&ui.Action{ID: activitylist.ActionToggleFold, Payload: findSidebarAgent(t, app, "root")})
	folded := app.chatRows(&app.agents.chats, false)
	parent = findSidebarAgent(t, app, "root")
	if len(folded) != 2 || !parent.Folded || parent.Trailing[0] != "2" {
		t.Fatalf("folded parent must hide both children and count them: %#v", folded)
	}
	if !folded[0].Header || folded[0].Selectable() || folded[1].ID != "agent:root" || !folded[1].Selectable() {
		t.Fatalf("only the visible parent can be selected: %+v", folded)
	}

	app.handleHostAction(&ui.Action{ID: activitylist.ActionToggleFold, Payload: parent})
	if again := app.chatRows(&app.agents.chats, false); len(again) != 4 || findSidebarAgent(t, app, "root").Folded {
		t.Fatalf("unfold must restore the children: %#v", again)
	}
}

// A family that the user opened stays open in the next window. It used to
// close, so after an update its subagents were gone until a search.
func TestOpenedAgentFamilyStaysOpenAfterRestart(t *testing.T) {
	window := func() *App {
		app := newFullTestApp(t)
		for _, id := range []string{"opened", "closed", "untouched"} {
			app.ws.AgentMgr().AddOrchestrator(id, agentstate.New(id, nil, nil)).Category = "default"
			app.ws.AgentMgr().AddSubAgent(id+"-child", id, "Child of "+id, "model", "crafter", agentstate.New(id+"-child", nil, nil))
		}
		return app
	}
	before := window()
	toggle := func(id string) {
		before.handleHostAction(&ui.Action{ID: activitylist.ActionToggleFold, Payload: findSidebarAgent(t, before, id)})
	}
	toggle("opened")
	toggle("closed")
	toggle("closed")
	raw, err := json.Marshal(before.captureViewMemory())
	if err != nil {
		t.Fatal(err)
	}
	var memory viewstate.Memory
	if err := json.Unmarshal(raw, &memory); err != nil {
		t.Fatal(err)
	}
	after := window()
	after.installViewMemory(memory)
	for id, folded := range map[string]bool{"opened": false, "closed": true, "untouched": true} {
		if got := findSidebarAgent(t, after, id).Folded; got != folded {
			t.Errorf("after the restart the family %q is folded = %v, want %v", id, got, folded)
		}
	}
}

func TestActivityPanelsShareConfiguredSidebarWidth(t *testing.T) {
	app := newFullTestApp(t)
	app.width = 120
	app.Tree = NewTreeState(filetree.NewFileTreeModel(t.TempDir()), 30)
	app.Tree.Visible = true
	app.tree.screen.SetModel(app.Tree.Model)
	app.activity.view = activityFiles
	fileWidth := app.sidebarPanelWidth()
	app.activity.view = activityAgents
	agentWidth := app.sidebarPanelWidth()
	if fileWidth != 30 || agentWidth != fileWidth || app.Tree.Width != 30 {
		t.Fatalf("file=%d agents=%d stored=%d", fileWidth, agentWidth, app.Tree.Width)
	}
}

// Clicking the icon of the view already on screen collapses the sidebar, and
// clicking again brings it back, for every destination, through the real
// mouse path rather than by calling toggleActivity directly.
func TestRailClickTogglesSidebarForEveryView(t *testing.T) {
	for _, view := range activitybar.Views() {
		t.Run(view.Label(), func(t *testing.T) {
			app := newFullTestApp(t)
			app.width, app.height = 120, 40
			model := filetree.NewFileTreeModel(t.TempDir())
			app.Tree = NewTreeState(model, 24)
			app.tree.screen.SetModel(model)
			// Start collapsed so the sequence reads the same for the
			// default view (Explorer) as for the others.
			app.Tree.Visible = false
			app.paintShellFrame()

			railY := func(v activitybar.View) int {
				if v == activitySettings {
					return app.height - app.chromeBottomRows() - 1
				}
				for i, candidate := range activitybar.Views() {
					if candidate == v {
						return app.shellTopRow() + i*activitybar.RowStride
					}
				}
				t.Fatalf("unknown view %v", v)
				return 0
			}
			click := func(y int) {
				t.Helper()
				m, cmd := app.dispatchMouseClick(tea.MouseClickMsg{X: 2, Y: y, Button: tea.MouseLeft})
				app = m.(*App)
				if cmd != nil {
					cmd()
				}
				app.paintShellFrame()
			}

			click(railY(view))
			if !app.sidebarContentVisible() || app.activity.view != view {
				t.Fatalf("first click should open %s: visible=%v view=%v",
					view.Label(), app.sidebarContentVisible(), app.activity.view)
			}
			click(railY(view))
			if app.sidebarContentVisible() {
				t.Fatalf("clicking the active %s icon must collapse the sidebar", view.Label())
			}
			click(railY(view))
			if !app.sidebarContentVisible() {
				t.Fatalf("clicking %s again must reopen the sidebar", view.Label())
			}
		})
	}
}

// The rail's active marker has to follow the panel, not just the selection:
// a collapsed sidebar that still shows a lit marker looks stuck.
func TestRailMarkerFollowsSidebarVisibility(t *testing.T) {
	app := newFullTestApp(t)
	model := filetree.NewFileTreeModel(t.TempDir())
	app.Tree = NewTreeState(model, 24)
	app.Tree.Visible = true
	app.tree.screen.SetModel(model)

	app.refreshActivityList()
	if !app.activity.bar.PanelOpen() {
		t.Fatal("an open sidebar must mark its rail entry active")
	}
	app.ToggleSidebar()
	app.refreshActivityList()
	if app.activity.bar.PanelOpen() {
		t.Fatal("Ctrl+B collapse must clear the rail's active marker")
	}
}

func TestTerminalPickerDoesNotChangeSidebar(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 120, 40
	model := filetree.NewFileTreeModel(t.TempDir())
	app.Tree = NewTreeState(model, 24)
	app.tree.screen.SetModel(model)
	app.setActivity(activityAgents, true)
	app.paintShellFrame()

	_, cmd := app.Update(tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl | tea.ModAlt})
	runAppCommand(t, app, cmd)
	if app.activity.view != activityAgents || !app.Tree.Visible {
		t.Fatal("terminal picker replaced the selected sidebar")
	}
	if app.overlayHost.Window(ui.OverlayContextMenu) == nil {
		t.Fatal("terminal picker did not open")
	}
}

func TestNewAgentRowActivatesOnSingleClick(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 120, 40
	model := filetree.NewFileTreeModel(t.TempDir())
	app.Tree = NewTreeState(model, 24)
	app.tree.screen.SetModel(model)
	app.setActivity(activityAgents, true)
	app.paintShellFrame()

	rect, ok := app.rootHost.ScreenRect(activitylist.ScreenID)
	if !ok {
		t.Fatal("agents panel is not mounted")
	}
	id := app.activity.list.StartID(0)
	row, ok := app.rootHost.ScreenRect(id)
	if !ok || row.Y != rect.Y+1 || app.rootHost.Component(id).Semantics().Label != newChatTitle {
		t.Fatal("New chat missing below search")
	}
	res := app.rootHost.Handle(tea.MouseClickMsg{X: row.X + 2, Y: row.Y, Button: tea.MouseLeft})
	if res.Action == nil || res.Action.ID != activitylist.ActionStart || res.Action.Payload != id {
		t.Fatalf("single click must start the chat: %+v", res.Action)
	}
}

func TestEveryActivityDestinationHasContextMenu(t *testing.T) {
	app := newFullTestApp(t)
	for _, view := range activitybar.Views() {
		menu := app.buildActivityRailContextMenu(view)
		if menu == nil || len(menu.Sections) < 2 {
			t.Fatalf("view=%v menu=%#v", view, menu)
		}
		if !strings.Contains(menu.Title, view.Label()) {
			t.Fatalf("view=%v title=%q", view, menu.Title)
		}
		menu.Build()
		if len(menu.FlatItems) == 0 {
			t.Fatalf("view=%v has no usable context actions", view)
		}
	}
}

func TestActivityBarGearOpensApplicationSettings(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 120, 40
	model := filetree.NewFileTreeModel(t.TempDir())
	app.Tree = NewTreeState(model, 24)
	app.tree.screen.SetModel(model)
	app.paintShellFrame()

	rect, ok := app.rootHost.ScreenRect(activitybar.ScreenID)
	if !ok || rect.H < activitybar.RowStride*5 {
		t.Fatalf("activity rail too short for a settings gear: %+v", rect)
	}
	y := rect.Y + rect.H - 1
	m, cmd := app.dispatchMouseClick(tea.MouseClickMsg{X: 2, Y: y, Button: tea.MouseLeft})
	app = m.(*App)
	if cmd != nil {
		cmd()
	}
	win := app.activeSettingsPage()
	if win == nil {
		t.Fatal("gear click must open settings")
	}
	if app.Win.ActiveTab().Title != "General" || app.activity.bar.Active() != activitySettings {
		t.Fatal("gear did not select the Settings destination and tab")
	}
}

func TestActivitySettingsContextMenu(t *testing.T) {
	app := newFullTestApp(t)
	menu := app.buildActivitySettingsContextMenu()
	if menu == nil || !strings.Contains(menu.Title, "Settings") {
		t.Fatalf("menu=%#v", menu)
	}
	menu.Build()
	if len(menu.FlatItems) != 2 {
		t.Fatalf("items=%#v", menu.FlatItems)
	}
}
