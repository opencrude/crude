package viewmodel

import (
	"slices"
	"strings"
	"testing"

	"crude/tui/agentnav"

	"crude/workspace/agentstate"
	"crude/workspace/terminalruntime"

	tea "charm.land/bubbletea/v2"

	"crude/internal/testterminal"
	"crude/tui/screens/activitylist"
	"crude/tui/screens/termdock"
	"crude/tui/ui"
	"crude/tui/window"
)

func TestEmptyPaneRailAndBodyShareLayoutCommands(t *testing.T) {
	for _, rail := range []bool{false, true} {
		app, ws := newRealShellApp(t)
		defer ws.Close()
		paneJourneySize(app, 160, 42)
		app.AddOrchestrator("keep")
		tab := app.Win.ActiveTab().ID
		paneOpenTabMenu(t, app, tab)
		tabs, ok := menuSection(app.LastContextMenu, "Tabs")
		var labels []string
		for _, item := range tabs.Items {
			labels = append(labels, item.Label)
		}
		if want := []string{"Close this tab", "Close other tabs", "Close all tabs", "Close tabs to the left", "Close tabs to the right"}; !ok || !slices.Equal(labels, want) {
			t.Fatalf("the tab menu starts with %q, want %q", labels, want)
		}
		paneJourneyKey(app, tea.KeyEsc, 0)
		group := paneJourneyEmptySplit(t, app, ui.Horizontal)
		g := app.panes.layout.groups[group]
		r := g.body
		if rail {
			r, ok = app.screenRectOf(g.tabs.ID())
			if !ok || r.Empty() {
				t.Fatal("empty split lost its tab strip")
			}
		}
		paneJourneyKey(app, '[', tea.ModAlt)
		app.Update(tea.MouseClickMsg{X: r.X + r.W/2, Y: r.Y, Button: tea.MouseRight})
		app.View()
		pane, ok := menuSection(app.LastContextMenu, "Pane")
		if !ok {
			t.Fatalf("rail=%v: missing Pane section", rail)
		}
		for _, label := range []string{"Split right", "Split down", "Layout", "Close pane"} {
			if menuRow(t, pane, label).Disabled {
				t.Fatalf("disabled: %s", label)
			}
		}
		paneChooseMenu(t, app, "Close pane", true)
		if app.Win.HasGroup(group) || app.Win.IndexOf(tab) < 0 {
			t.Fatal("Close pane did not close only the clicked pane")
		}
	}
}

func TestEmptySplitCloseButton(t *testing.T) {
	for _, route := range []string{"mouse", "keyboard", "shortcut"} {
		t.Run(route, func(t *testing.T) {
			app, ws := newRealShellApp(t)
			defer ws.Close()
			paneJourneySize(app, 80, 24)
			home := app.Win.ActiveGroup()
			paneJourneyKey(app, 'l', tea.ModCtrl|tea.ModAlt)
			empty := app.Win.ActiveGroup()
			if empty == home {
				t.Fatal("split shortcut did not select an empty pane")
			}
			body := app.panes.layout.groups[empty].body
			painted := strings.Split(paneJourneyText(app, body), "\n")
			px, py := -1, -1
			for row, text := range painted {
				if col := strings.Index(text, "Close pane"); col >= 0 {
					px, py = body.X+col+1, body.Y+row
					break
				}
			}
			if px < 0 {
				t.Fatalf("empty split did not paint Close pane:\n%s", strings.Join(painted, "\n"))
			}
			for _, action := range []string{"New agent", "Open file", "Restore agent"} {
				if !strings.Contains(strings.Join(painted, "\n"), action) {
					t.Fatalf("empty split lost %q", action)
				}
			}
			switch route {
			case "mouse":
				// Close the empty pane under the pointer, not the focused sibling.
				paneJourneyKey(app, '[', tea.ModAlt)
				_, _ = app.Update(tea.MouseClickMsg{X: px, Y: py, Button: tea.MouseLeft})
				_, _ = app.Update(tea.MouseReleaseMsg{X: px, Y: py, Button: tea.MouseLeft})
				_ = app.View()
			case "keyboard":
				// Reverse traversal wraps from New Session to Close Pane.
				paneJourneyKey(app, tea.KeyTab, tea.ModShift)
				paneJourneyKey(app, tea.KeyEnter, 0)
			case "shortcut":
				paneJourneyKey(app, 'w', tea.ModCtrl)
			}
			if app.Quit || !slices.Equal(app.Win.GroupIDs(), []window.GroupID{home}) ||
				app.Win.ActiveGroup() != home || !app.launcherHostVisible() {
				t.Fatal("closing an empty pane did not return to the remaining workspace home")
			}
			if strings.Contains(paneJourneyText(app, app.panes.layout.groups[home].body), "Close pane") {
				t.Fatal("unsplit workspace home offers a Close pane action")
			}
			paneJourneyKey(app, 'w', tea.ModCtrl)
			if app.Quit || app.Win.ActiveGroup() != home || !app.launcherHostVisible() {
				t.Fatal("Close on unsplit workspace home quit the app or changed the layout")
			}
		})
	}
}

func TestEmptyPaneRestoreAgentStaysInPane(t *testing.T) {
	app, ws := newRealShellApp(t)
	defer ws.Close()
	paneJourneySize(app, 144, 40)
	app.AddOrchestrator("keep")
	app.AddOrchestrator("hidden")
	app.ws.AgentMgr().Node("hidden").Label = "Juniper"
	app.minimizeAgent("hidden")
	paneJourneyKey(app, 'l', tea.ModCtrl|tea.ModAlt)
	group := app.Win.ActiveGroup()
	body := app.panes.layout.groups[group].body
	paneJourneyKey(app, 'r', 0)
	text := paneJourneyText(app, body)
	if app.LastContextMenu != nil || strings.Contains(text, "This pane is empty") || !strings.Contains(text, "Minimized agents") || !strings.Contains(text, "Juniper") || !strings.Contains(text, "Search agents") {
		t.Fatalf("expected the Agents list in place, not a popup:\n%s", text)
	}
	if footer := rowText(app, app.height-1); !strings.Contains(footer, "Enter restore") || strings.Contains(footer, "attach file") {
		t.Fatalf("expected list guidance, got %q", footer)
	}
	for _, key := range "none" {
		paneJourneyKey(app, key, 0)
	}
	if text := paneJourneyText(app, body); strings.Contains(text, "Juniper") || !strings.Contains(text, "none") {
		t.Fatal(text)
	}
	paneJourneyKey(app, tea.KeyEsc, 0)
	paneJourneyRequireText(t, app, group, "Juniper")
	paneJourneyKey(app, tea.KeyEsc, 0)
	paneJourneyRequireText(t, app, group, "This pane is empty")
	r := app.panes.layout.groups[group].empty.actionRects[2]
	rowJourneyClick(t, app, body.X+r.X+3, body.Y+r.Y, tea.MouseLeft)
	app.View()
	paneJourneyRequireText(t, app, group, "Juniper")
	paneJourneyKey(app, tea.KeyEnter, 0)
	if tab := app.Win.TabByTitle(app.agentTabTitle("hidden")); tab == nil || app.Win.GroupOf(tab.ID) != group || app.Win.ActiveGroup() != group {
		t.Fatal("the minimized agent did not open in the receiving pane")
	}
}

func TestEmptyPanePreviousAgentsHaveIndependentSearch(t *testing.T) {
	app := newAgentsViewApp(t, "Fix compiler warnings", "Improve documentation")
	app.AddOrchestrator("keep")
	app.setActivity(activityAgents, true)
	agentsPanel(t, app)
	paneJourneyKey(app, 'l', tea.ModCtrl|tea.ModAlt)
	group := app.Win.ActiveGroup()
	paneJourneyKey(app, 'r', 0)
	_, cmd := app.Update(tea.PasteMsg{Content: "compiler"})
	runAppCommand(t, app, cmd)
	app.View()
	body := app.panes.layout.groups[group].body
	text := paneJourneyText(app, body)
	if !strings.Contains(text, "Fix compiler") || strings.Contains(text, "Improve documentation") || app.activity.list.Query() != "" {
		t.Fatalf("the inline filter did not stay local:\n%s", text)
	}
	y := panelRow(strings.Split(text, "\n"), "Fix compiler")
	rowJourneyClick(t, app, body.X+body.W/2, body.Y+y, tea.MouseLeft)
	app.View()
	if app.ActiveSession == nil || app.ActiveSession.SessionID != "saved-a" || app.Win.ActiveGroup() != group {
		t.Fatal("click did not resume the saved agent in this pane")
	}
}

func TestEmptyPaneRestoreKeepsDestinationDuringResume(t *testing.T) {
	app := newAgentsViewApp(t, "Review changes")
	app.AddOrchestrator("keep")
	agentsPanel(t, app)
	first := app.Win.ActiveGroup()
	paneJourneyKey(app, 'l', tea.ModCtrl|tea.ModAlt)
	group := app.Win.ActiveGroup()
	paneJourneyKey(app, 'r', 0)
	paneJourneyRequireText(t, app, group, "Review changes")
	// Complete the connected lifecycle after the user goes back to work.
	resume := app.remoteSessionCommand("saved-a")
	app.focusMainGroup(first)
	runAppCommand(t, app, resume)
	app.View()
	tab := app.Win.GroupActiveTab(group)
	if tab == nil || !app.isAgentTabTitle(tab.Title) || app.Win.ActiveGroup() != first || app.activeAgentTabID() != "keep" {
		t.Fatalf("resume lost its destination or stole focus: %v, active %v", tab, app.Win.ActiveGroup())
	}
}

func TestEmptyPaneRestoreBackAndSectionClick(t *testing.T) {
	app := newAgentsViewApp(t, "Review changes")
	app.AddOrchestrator("keep")
	agentsPanel(t, app)
	paneJourneyKey(app, 'l', tea.ModCtrl|tea.ModAlt)
	group := app.Win.ActiveGroup()
	g := app.panes.layout.groups[group]
	paneJourneyKey(app, 'r', 0)
	click := func(label string) {
		t.Helper()
		rows := strings.Split(paneJourneyText(app, g.body), "\n")
		y := panelRow(rows, label)
		if y < 0 {
			t.Fatalf("missing %q: %v", label, rows)
		}
		x := len([]rune(strings.SplitN(rows[y], label, 2)[0]))
		rowJourneyClick(t, app, g.body.X+x, g.body.Y+y, tea.MouseLeft)
		app.View()
	}
	click("Previous agents")
	if strings.Contains(paneJourneyText(app, g.body), "Review changes") || panelRow(agentsPanel(t, app), "Review changes") < 0 {
		t.Fatal("folding the pane must leave the sidebar open")
	}
	click("←")
	paneJourneyRequireText(t, app, group, "This pane is empty")
}

func TestPaneTabsMenuMixedBatchCancelAndResume(t *testing.T) {
	app, ws := newRealShellApp(t)
	defer ws.Close()
	paneJourneySize(app, 180, 50)
	leftFile := openEditorTabs(t, app, "left.go")[0]
	app.AddOrchestrator("clicked")
	clicked := app.Win.ActiveTab().ID
	dirtyPath := openEditorTabs(t, app, "dirty.go")[0]
	dirty := app.EditorState.Tabs[dirtyPath].Editor
	dirty.InsertRune('x')
	app.AddOrchestrator("later")
	later := app.Win.ActiveTab().ID
	node := ws.AgentMgr.Node("later")
	node.State.Running, node.State.Streaming = true, true
	tailPath := openEditorTabs(t, app, "tail.go")[0]
	tail := app.Win.ActiveTab().ID
	group := app.Win.ActiveGroup()
	sibling := app.Win.SplitGroup(group, ui.Horizontal, false)
	app.focusMainGroup(sibling)
	neighborPath := openEditorTabs(t, app, "neighbor.go")[0]
	neighbor := app.Win.ActiveTab().ID

	paneOpenTabMenu(t, app, clicked)
	if app.Win.ActiveGroup() != sibling {
		t.Fatal("opening a tab menu focused the clicked pane")
	}
	if selected := app.Win.GroupActiveTab(group); selected == nil || selected.ID != tail {
		t.Fatal("opening a tab menu selected the clicked tab")
	}
	checkTabsSection(t, app, "Close other tabs", "Close tabs to the left", "Close tabs to the right", "Close all tabs")
	paneChooseMenu(t, app, "Close tabs to the right", true)
	if app.editor.dirtyPromptPath != dirtyPath || !dirty.Modified() || app.Win.GroupOf(later) != group || app.Win.GroupOf(tail) != group {
		t.Fatal("batch did not stop at the dirty tab before closing later tabs")
	}
	paneJourneyKey(app, tea.KeyEsc, 0)
	if app.editor.dirtyPromptPath != "" || !dirty.Modified() || app.Win.GroupOf(later) != group || app.Win.GroupOf(tail) != group {
		t.Fatal("Cancel did not preserve the dirty tab and the rest of the batch")
	}
	paneOpenTabMenu(t, app, clicked)
	paneChooseMenu(t, app, "Close tabs to the right", false)
	paneJourneyKey(app, 'd', 0)
	if app.EditorState.Tabs[dirtyPath] != nil || app.EditorState.Tabs[tailPath] != nil ||
		app.Win.IndexOf(later) >= 0 || !app.AgentView.IsHidden("later") {
		t.Fatal("Discard did not close the dirty tab and resume the mixed batch")
	}
	if ws.AgentMgr.Node("later") != node || !node.State.Running || !node.State.Streaming || node.State.Cancelling {
		t.Fatal("closing the agent tab altered its run")
	}
	if !slices.EqualFunc(app.Win.GroupTabs(group), []string{app.editorTabTitle(leftFile), app.agentTabTitle("clicked")},
		func(tab window.Tab, title string) bool { return tab.Title == title }) ||
		app.Win.GroupOf(neighbor) != sibling || app.EditorState.Tabs[neighborPath] == nil {
		t.Fatal("right-only close changed the anchor, its left neighbor, or the other pane")
	}
	if selected := app.Win.GroupActiveTab(group); selected == nil || selected.ID != clicked {
		t.Fatal("remaining selection did not return to the last used tab")
	}
	if active := app.Win.ActiveTab(); active == nil || active.ID != neighbor {
		t.Fatal("closing tabs in the other pane moved focus")
	}
	assertMainTabContentFocus(t, app, FocusEditor)
	paneJourneyKey(app, '[', tea.ModAlt)
	assertMainTabContentFocus(t, app, FocusInput)
}

func TestPaneTabsMenuKeepsAgentDescendantInAnotherPane(t *testing.T) {
	app, ws := newRealShellApp(t)
	defer ws.Close()
	paneJourneySize(app, 160, 40)
	app.AddOrchestrator("parent")
	parentTab := app.Win.ActiveTab().ID
	ws.AgentMgr.AddSubAgent("child", "parent", "Child", "model", "researcher", agentstate.New("child", nil, nil))
	app.restoreAgent("child")
	childTab := app.Win.ActiveTab().ID
	group := app.Win.ActiveGroup()
	sibling := app.Win.SplitGroup(group, ui.Horizontal, false)
	app.Win.MoveTabToGroup(childTab, sibling, 0)
	app.focusMainGroup(sibling)
	paneOpenTabMenu(t, app, parentTab)
	paneChooseMenu(t, app, "Close all tabs", false)
	app.syncAgentWindowTabs()
	_ = app.View()
	if app.Win.IndexOf(parentTab) >= 0 || !app.AgentView.IsHidden("parent") {
		t.Fatal("bulk close did not minimize the parent tab")
	}
	if app.Win.GroupOf(childTab) != sibling || app.AgentView.IsHidden("child") || app.AgentView.ActiveID() != "child" {
		t.Fatal("bulk close affected the descendant in the other pane")
	}
	app.restoreAgent("child")
	if app.Win.TabByTitle(app.agentTabTitle("parent")) != nil {
		t.Fatal("reopening a child reopened its independently minimized parent's tab")
	}
	memory := app.captureViewMemory()
	restored := agentnav.New(ws.AgentMgr)
	restored.Remember(memory.MinimizedAgents, memory.OpenedAgents, memory.MinimizedAgentTabs)
	if !restored.IsHidden("parent") || restored.IsHidden("child") || restored.VisibleCount() != 1 {
		t.Fatal("client view memory did not retain the independent tab choices")
	}
}

func TestPaneTabsMenuResumedBatchSkipsTabMovedToSibling(t *testing.T) {
	app, ws := newRealShellApp(t)
	defer ws.Close()
	paneJourneySize(app, 180, 50)
	app.AddOrchestrator("anchor")
	anchor := app.Win.ActiveTab().ID
	dirtyPath := openEditorTabs(t, app, "dirty.go")[0]
	app.EditorState.Tabs[dirtyPath].Editor.InsertRune('x')
	app.AddOrchestrator("moved")
	moved := app.Win.ActiveTab().ID
	app.AddOrchestrator("stays")
	stays := app.Win.ActiveTab().ID
	group := app.Win.ActiveGroup()
	neighbor := app.Win.SplitGroup(group, ui.Horizontal, false)
	app.focusMainGroup(group)
	paneOpenTabMenu(t, app, anchor)
	paneChooseMenu(t, app, "Close tabs to the right", false)
	if app.editor.dirtyPromptPath != dirtyPath {
		t.Fatal("batch did not open the dirty decision")
	}
	// Model a placement change while the dirty decision is open.
	app.Win.MoveTabToGroup(moved, neighbor, 0)
	paneJourneyKey(app, 'd', 0)
	if app.Win.GroupOf(moved) != neighbor || app.AgentView.IsHidden("moved") ||
		app.Win.IndexOf(stays) >= 0 || !app.AgentView.IsHidden("stays") {
		t.Fatal("resume did not limit the remaining targets to the original pane")
	}
}

func TestPaneTabsMenuClosesComparisonWithoutFollowingItsSource(t *testing.T) {
	app, ws := newRealShellApp(t)
	defer ws.Close()
	paneJourneySize(app, 180, 50)
	paths := openEditorTabs(t, app, "left.go", "source.go")
	group := app.Win.ActiveGroup()
	left := app.Win.TabByTitle(app.editorTabTitle(paths[0])).ID
	source := app.Win.ActiveTab().ID
	review := app.openGitReviewTab(gitReviewResource("test", ""), "Review")
	app.activateGitReviewTab(review)
	neighbor := app.Win.SplitGroup(group, ui.Horizontal, false)
	app.Win.MoveTabToGroup(source, neighbor, 0)
	app.focusMainGroup(group)
	paneOpenTabMenu(t, app, left)
	paneChooseMenu(t, app, "Close tabs to the right", false)
	if app.Win.IndexOf(review.tab) >= 0 || app.git.reviews[review.tab] != nil ||
		app.Win.GroupOf(source) != neighbor || app.Win.ActiveGroup() != group ||
		app.Win.ActiveTab() == nil || app.Win.ActiveTab().ID != left {
		t.Fatal("closing a review changed its source pane or did not release the review")
	}
	assertMainTabContentFocus(t, app, FocusEditor)
}

func TestPaneTabsMenuReturnsTerminalToDockWithoutChangingOpenPanel(t *testing.T) {
	app, ws := newRealShellApp(t)
	defer ws.Close()
	paneJourneySize(app, 160, 45)
	app.AddOrchestrator("anchor")
	anchor := app.Win.ActiveTab().ID
	command, args := testterminal.Command(t, "idle")
	info, err := createAppTerminal(t, app, terminalruntime.CreateOptions{Command: command, Args: args, CWD: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	app.openTerminalAsTab(info.ID)
	terminal := app.Win.ActiveTab().ID
	if !app.terminals.dock.ShowPanel(termdock.PanelWorkspace) {
		t.Fatal("could not open the Notices dock")
	}
	paneOpenTabMenu(t, app, anchor)
	paneChooseMenu(t, app, "Close other tabs", false)
	if app.Win.IndexOf(terminal) >= 0 || !app.terminals.dock.Contains(info.ID) ||
		!app.terminals.dock.IsOpen() || app.terminals.dock.ActivePanel() != termdock.PanelWorkspace {
		t.Fatal("close did not return the terminal to the dock or changed Notices")
	}
	if after, ok := app.terminalInfo(info.ID); !ok || !after.Alive || after.PID != info.PID {
		t.Fatal("closing the terminal tab changed its running PTY")
	}
}

func TestAgentsListOffersTabActionsForItsOwnPane(t *testing.T) {
	app, ws := newRealShellApp(t)
	defer ws.Close()
	paneJourneySize(app, 160, 40)
	app.AddOrchestrator("first")
	first := app.Win.ActiveTab().ID
	app.AddOrchestrator("other")
	other := app.Win.ActiveTab().ID
	node := ws.AgentMgr.Node("other")
	node.State.Running = true
	group := app.Win.ActiveGroup()
	sibling := app.Win.SplitGroup(group, ui.Horizontal, false)
	app.focusMainGroup(sibling)
	neighbor := openEditorTabs(t, app, "neighbor.go")[0]
	paneJourneyKey(app, 'a', tea.ModCtrl|tea.ModShift)
	r, ok := app.rootHost.ScreenRect(activitylist.ListID)
	if !ok || r.Empty() {
		t.Fatal("Agents list is not visible")
	}
	for y := r.Y; y < r.Y+r.H; y++ {
		point := tea.Mouse{X: r.X + 1, Y: y}
		if item, ok := app.activityItemAtMouse(point); ok && item.ID == "agent:first" {
			point.Button = tea.MouseRight
			app.Update(tea.MouseClickMsg(point))
			app.View()
			break
		}
	}
	if app.LastContextMenu == nil {
		t.Fatal("the agent row did not open a menu")
	}
	checkTabsSection(t, app, "Close other tabs", "Close tabs to the left", "Close tabs to the right", "Close all tabs")
	paneChooseMenu(t, app, "Close other tabs", false)
	if app.Win.GroupOf(first) != group || app.Win.TabByID(other) != nil || ws.AgentMgr.Node("other") != node || !node.State.Running || app.EditorState.ActiveView != neighbor || app.Win.ActiveGroup() != sibling {
		t.Fatal("agent menu closed or focused the wrong tab, or stopped the agent")
	}
}

func checkTabsSection(t *testing.T, app *App, labels ...string) {
	t.Helper()
	for _, section := range app.LastContextMenu.Sections {
		if section.SectionLabel == "Tabs" {
			for _, item := range section.Items {
				if strings.Contains(strings.ToLower(item.Label), "file") {
					t.Fatalf("file-only action %q is in the shared Tabs section", item.Label)
				}
			}
			for _, label := range labels {
				if !slices.ContainsFunc(section.Items, func(item ui.ContextMenuItem) bool { return item.Label == label }) {
					t.Fatalf("%q is not a direct action of the Tabs section", label)
				}
			}
			return
		}
	}
	t.Fatal("tab menu has no Tabs section")
}
