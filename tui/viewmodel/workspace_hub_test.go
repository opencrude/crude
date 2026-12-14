package viewmodel

import (
	"context"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/core/shellport"
	historyscreen "crude/tui/screens/localhistory"
	"crude/tui/screens/statusoverview"
	"crude/tui/screens/termdock"
	"crude/tui/screens/workspacehub"
	"crude/tui/ui"
	"crude/types/statuscenter"
)

type sessionSelectionWorkspace struct {
	shellport.Workspace
	previewed, cleared []string
}

func (w *sessionSelectionWorkspace) PreviewSessionClear(_ context.Context, id string) (coreprotocol.SessionClearPlan, error) {
	w.previewed = append(w.previewed, id)
	return coreprotocol.SessionClearPlan{SessionID: id, Label: id}, nil
}

func (w *sessionSelectionWorkspace) ClearSession(_ context.Context, request coreprotocol.SessionClearRequest) error {
	w.cleared = append(w.cleared, request.SessionID)
	return nil
}

func TestWorkspaceSessionSelectionToolbar(t *testing.T) {
	app := newTransitionApp(t)
	for _, name := range []string{"Amber", "Blue", "Coral"} {
		seedWorkspaceSession(t, app, name, "Project "+name)
	}
	owner := &sessionSelectionWorkspace{Workspace: app.ws}
	app.ws = owner
	app.registerOverlayHandlers()
	questionDockSend(t, app, tea.WindowSizeMsg{Width: 160, Height: 36})
	app.toggleWorkspacePanel(termdock.PanelWorkspace)
	clickHubTab(t, app, "Sessions")
	for _, name := range []string{"Amber", "Coral"} {
		x, y, ok := presentedTextAt(app, "Project "+name)
		if !ok {
			t.Fatalf("no saved session %s", name)
		}
		questionDockSend(t, app, tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft, Mod: tea.ModCtrl})
		questionDockSend(t, app, tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft, Mod: tea.ModCtrl})
	}
	for _, label := range []string{"2 selected", "[ Clear 2 sessions… ]", "[ Deselect all ]", "[x]", "[ ]"} {
		if _, _, ok := presentedTextAt(app, label); !ok {
			t.Fatalf("no %q in selected Sessions:\n%s", label, bufferPlain(app.mainSurf.Buffer()))
		}
	}
	// Browsing a different row must not retarget a group operation.
	app.hub.sessions.Select("session:Blue")
	clickPresentedPromptText(t, app, "[ Show details ]")
	if !app.hub.sessions.IsExpanded("session:Amber") || !app.hub.sessions.IsExpanded("session:Coral") || app.hub.sessions.IsExpanded("session:Blue") {
		t.Fatal("Show details used the cursor instead of the two checked sessions")
	}
	questionDockSend(t, app, tea.WindowSizeMsg{Width: 86, Height: 26})
	hub, ok := app.screenRectOf(workspacehub.HubID)
	if !ok || !strings.Contains(paneJourneyText(app, hub), "2 selected") || !strings.Contains(paneJourneyText(app, hub), "[ Actions 2 ]") {
		t.Fatalf("compact selection lost its count or actions in %v:\n%s", hub, paneJourneyText(app, hub))
	}
	// Size the actual panel, not the terminal that also holds the sidebar.
	questionDockSend(t, app, tea.WindowSizeMsg{Width: app.width - hub.W + 78, Height: 26})
	if _, _, ok := presentedTextAt(app, "[ Clear 2 sessions… ]"); !ok {
		hub, _ := app.screenRectOf(workspacehub.HubID)
		t.Fatalf("the primary group action disappeared in %v:\n%s", hub, paneJourneyText(app, hub))
	}
	clickPresentedPromptText(t, app, "[ More ]")
	paneChooseMenu(t, app, "Hide details", true)
	if app.hub.sessions.IsExpanded("session:Amber") || app.hub.sessions.IsExpanded("session:Coral") {
		t.Fatal("the overflow action missed a checked session")
	}
	questionDockSend(t, app, tea.WindowSizeMsg{Width: 160, Height: 36})
	clickPresentedPromptText(t, app, "[ Clear 2 sessions… ]")
	slices.Sort(owner.previewed)
	if !slices.Equal(owner.previewed, []string{"Amber", "Coral"}) || !app.overlayHost.IsOpen(sessionClearOverlay) || len(owner.cleared) != 0 {
		t.Fatalf("previewed %v, cleared %v", owner.previewed, owner.cleared)
	}
	questionDockSend(t, app, tea.KeyPressMsg{Code: tea.KeyEsc})
	clickPresentedPromptText(t, app, "[ Deselect all ]")
	if len(owner.cleared) != 0 || len(owner.previewed) != 2 || app.rootHost.Focused() != statusoverview.ListID {
		t.Fatalf("Deselect changed data or lost focus: %v, %v, %s", owner.cleared, owner.previewed, app.rootHost.Focused())
	}
	if _, _, ok := presentedTextAt(app, "[x]"); ok {
		t.Fatal("deselection left a check column")
	}
	x, y, ok := presentedTextAt(app, "Project Blue")
	if !ok {
		t.Fatal("deselect hid the session")
	}
	questionDockSend(t, app, tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseRight})
	paneChooseMenu(t, app, "Select", true)
	if _, _, ok := presentedTextAt(app, "[ Clear 1 session… ]"); !ok {
		t.Fatal("Select in the row menu did not show the selection bar")
	}
	list, _ := app.screenRectOf(statusoverview.ListID)
	questionDockClick(t, app, list.X+1, y)
	if len(app.hub.sessions.MarkedItems()) != 0 || app.hub.sessions.IsExpanded("session:Blue") {
		t.Fatal("last checkbox did not return to browsing")
	}
}

func TestWorkspaceNoticeSelectionAcrossResize(t *testing.T) {
	app := newFullTestApp(t)
	app.registerOverlayHandlers()
	questionDockSend(t, app, tea.WindowSizeMsg{Width: 140, Height: 34})
	for _, title := range []string{"First update", "Keep this update", "Last update"} {
		app.ws.Status().Notify(statuscenter.NotificationRecord{Summary: title})
	}
	app.toggleWorkspacePanel(termdock.PanelWorkspace)
	questionDockPaint(app)
	app.hub.notices.FocusList()
	questionDockSend(t, app, tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
	x, y, ok := presentedTextAt(app, "Keep this update")
	if !ok {
		t.Fatal("notification missing")
	}
	list, ok := app.screenRectOf(statusoverview.ListID)
	if !ok || x <= list.X {
		t.Fatal("missing notices list")
	}
	questionDockClick(t, app, list.X+1, y)
	clickPresentedPromptText(t, app, "[ Mark unread ]")
	if got := app.ws.Status().UnreadCount(); got != 2 {
		t.Fatalf("Mark unread affected %d notices", got)
	}
	clickPresentedPromptText(t, app, "[ Mark read ]")
	if got := app.ws.Status().UnreadCount(); got != 0 {
		t.Fatalf("%d notices remain unread", got)
	}
	// A phone-width panel spans the screen; 40 columns leave no room for
	// the separate selection buttons, so they fold into Actions.
	questionDockSend(t, app, tea.WindowSizeMsg{Width: 40, Height: 21})
	clickPresentedPromptText(t, app, "[ Actions 2 ]")
	paneChooseMenu(t, app, "Dismiss", true)
	remaining := app.ws.Status().Notifications(false)
	if len(remaining) != 1 || remaining[0].Summary != "Keep this update" {
		t.Fatalf("wrong notices after compact dismissal: %+v", remaining)
	}
	if _, _, ok := presentedTextAt(app, "[x]"); ok || len(app.hub.notices.MarkedItems()) != 0 {
		t.Fatal("dismissed notices still contribute to the selection")
	}
}

// clickHubTab clicks the painted label of one Workspace panel tab, as a
// user does.
func clickHubTab(t *testing.T, app *App, label string) {
	t.Helper()
	app.paintShellFrame()
	strip, ok := app.screenRectOf(workspacehub.StripID)
	if !ok || strip.Empty() {
		t.Fatal("the Workspace panel tab strip is not on screen")
	}
	row := rowText(app, strip.Y)
	at := strings.Index(row, label)
	if at < 0 {
		t.Fatalf("the tab strip does not show %q: %q", label, row)
	}
	x := utf8.RuneCountInString(row[:at])
	_, cmd := app.Update(tea.MouseClickMsg{X: x + 1, Y: strip.Y, Button: tea.MouseLeft})
	runAppCommand(t, app, cmd)
	app.paintShellFrame()
}

func TestWorkspacePagesUseTheEntireStripWidth(t *testing.T) {
	for _, size := range [][2]int{{148, 36}, {52, 21}, {44, 28}, {32, 20}} {
		app := newFullTestApp(t)
		app.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		app.toggleWorkspacePanel(termdock.PanelWorkspace)
		for _, tab := range workspacehub.Tabs {
			app.hub.screen.SetActive(tab)
			app.syncWorkspacePanels()
			app.paintShellFrame()
			hub, ok := app.screenRectOf(workspacehub.HubID)
			if !ok || hub.Empty() {
				t.Fatal("missing hub")
			}
			body := app.hub.screen.Page(tab).Bounds()
			if body.X != 0 || body.Y != ui.StripHeight || body.W != hub.W || body.Y+body.H != hub.H {
				t.Errorf("%s: extra page padding: %v in %v", tab, body, hub)
			}
			var id ui.ComponentID
			switch tab {
			case workspacehub.TabNotices, workspacehub.TabTabs, workspacehub.TabSessions:
				id = statusoverview.SearchID
			case workspacehub.TabBoard:
				id = "boardbrowser/tabs"
			case workspacehub.TabMemory:
				id = "memorybrowser/tabs"
			case workspacehub.TabHistory:
				id = historyscreen.FilterID
			case workspacehub.TabStorage, workspacehub.TabOverview:
				if c := app.mainSurf.Buffer().Get(hub.X, hub.Y+ui.StripHeight); c.Char == 0 || c.Char == ' ' {
					t.Errorf("%s starts with blank space: %q", tab, paneJourneyText(app, hub))
				}
				continue
			}
			r, ok := app.screenRectOf(id)
			if !ok || r.Empty() || r.X != hub.X || r.Y != hub.Y+ui.StripHeight || id != historyscreen.FilterID && r.W != hub.W {
				t.Errorf("%s: %s %v not aligned with %v", tab, id, r, hub)
			}
		}
	}
}

func TestWorkspacePagesReturnKeyboardToStrip(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 160, 40
	app.toggleWorkspacePanel(termdock.PanelWorkspace)
	for _, tab := range []string{"Notices", "Board", "Memory"} {
		clickHubTab(t, app, tab)
		rowJourneyKey(t, app, tea.KeyEnter)
		if app.rootHost.Focused() == workspacehub.StripID {
			t.Fatalf("Enter did not enter %s", tab)
		}
		for i := 0; i < 16 && app.rootHost.Focused() != workspacehub.StripID; i++ {
			rowJourneyKey(t, app, tea.KeyTab)
		}
		if app.rootHost.Focused() != workspacehub.StripID {
			t.Fatalf("Tab trapped focus in %s at %s", tab, app.rootHost.Focused())
		}
	}
	app.ws.Status().Notify(statuscenter.NotificationRecord{Summary: "Notice while reading Memory"})
	app.syncWorkspacePanels()
	app.paintShellFrame()
	strip, ok := app.screenRectOf(workspacehub.StripID)
	if !ok || !strings.Contains(rowText(app, strip.Y), "Notices (1)") || !app.memoryBrowserVisible() {
		t.Fatal("an unread notice did not update the tab count while leaving Memory open")
	}
	clickHubTab(t, app, "Notices")
	if app.ws.Status().UnreadCount() != 0 || !strings.Contains(bufferPlain(app.mainSurf.Buffer()), "Notice while reading Memory") {
		t.Fatal("reading Notices did not show and acknowledge the notice")
	}
}

// In its own window the Workspace panel keeps keyboard focus between keys:
// Tab walks the Local History controls, and the strip, and
// returns to the list. A pane window's focus is read from its own host.
func TestWorkspacePanelWindowTabWalksEveryControl(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 160, 40
	app.AddOrchestrator("root")
	runAppCommand(t, app, app.openLocalHistory())
	app.paintShellFrame()
	if app.focusedHistoryControl() != historyscreen.EventsID {
		t.Fatalf("Local History opened with focus on %q", app.focusedHistoryControl())
	}
	seen := map[ui.ComponentID]bool{}
	for range 8 {
		before := app.focusedHistoryControl()
		_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyTab})
		runAppCommand(t, app, cmd)
		after := app.focusedHistoryControl()
		if after == before {
			t.Fatalf("Tab did not move focus from %q", before)
		}
		seen[after] = true
	}
	for _, want := range []ui.ComponentID{workspacehub.StripID, historyscreen.FilterID, historyscreen.EventsID} {
		if !seen[want] {
			t.Fatalf("Tab never reached %q; reached %v", want, seen)
		}
	}
}

// closeWorkspacePanelWindow closes the Workspace panel's window as its ×
// does.
func closeWorkspacePanelWindow(app *App) tea.Cmd {
	if tab := app.panelTab(termdock.PanelWorkspace); tab != nil && app.Win.IsFloating(tab.Group) {
		return app.closePaneWindowTabs(tab.Group)
	}
	return nil
}

// expandHubTabsRow clicks the first rows of the Workspace panel's Tabs list,
// through the host that mounts it, until row id opens.
func expandHubTabsRow(app *App, id string) bool {
	list, ok := app.screenRectOf(statusoverview.ListID)
	if !ok || list.Empty() {
		return false
	}
	host := app.hostOf(statusoverview.ListID)
	for y := list.Y; y < list.Y+4 && !app.hub.tabs.IsExpanded(id); y++ {
		host.Handle(tea.MouseClickMsg{X: list.X + 4, Y: y, Button: tea.MouseLeft})
	}
	return app.hub.tabs.IsExpanded(id)
}
