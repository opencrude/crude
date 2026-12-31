package viewmodel

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"crude/core/remoteconn"
	"crude/core/shellport"
	"crude/tui/screens/activitybar"
	"crude/tui/screens/activitylist"
)

func remoteSidebarFixture(t *testing.T, width, height int) (*App, *fakeRemoteManager) {
	t.Helper()
	app := newFullTestApp(t)
	wsOf(app).Logger = stubLogger{}
	app.Update(tea.WindowSizeMsg{Width: width, Height: height})
	manager := &fakeRemoteManager{snapshot: remoteconn.Snapshot{Connections: []remoteconn.Connection{
		{ID: "alpha", Name: "Alpha", URL: "https://alpha.example", Fingerprint: remoteTestPin},
		{ID: "beta", Name: "Beta", URL: "https://beta.example:7340", Fingerprint: remoteTestPin},
	}}}
	app.SetRemoteManager(manager, remoteconn.Local)
	app.remotes.snapshot = manager.snapshot
	app.setActivity(activityRemotes, true)
	app.setFocusTree()
	app.paintShellFrame()
	return app, manager
}

func remoteSidebarPoint(t *testing.T, app *App, id string, subtitle bool) tea.Mouse {
	t.Helper()
	app.paintShellFrame()
	list, _ := app.rootHost.ScreenRect(activitylist.ListID)
	pane, _ := app.rootHost.ScreenRect(activitylist.ScreenID)
	for y := list.Y; y < list.Y+list.H; y++ {
		item, hit := app.activity.list.ItemAtLocalY(y - pane.Y)
		if hit && item.ID == id {
			if subtitle {
				y++
			}
			return tea.Mouse{X: list.X + 2, Y: y}
		}
	}
	t.Fatalf("connection %q is not visible", id)
	return tea.Mouse{}
}

func TestConnectionsSidebarContextMenuTargetsClickedConnection(t *testing.T) {
	for _, size := range [][2]int{{160, 40}, {60, 24}} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			app, _ := remoteSidebarFixture(t, size[0], size[1])
			// Beta's subtitle owns the same menu as its name, even with the
			// browsing cursor elsewhere.
			point := remoteSidebarPoint(t, app, "remote:beta", true)
			_, cmd := app.Update(tea.MouseClickMsg{X: point.X, Y: point.Y, Button: tea.MouseRight})
			runAppCommand(t, app, cmd)
			menu := app.LastContextMenu
			if menu == nil || menu.Title != "Beta" {
				t.Fatalf("right click opened the wrong destination menu: %+v", menu)
			}
			for _, label := range []string{"Open folder…", "Test connection", "Remove…"} {
				if item := menuItem(t, menu, label); item.Disabled || item.Action == nil {
					t.Fatalf("connection action %q unavailable", label)
				}
			}
			if _, shown := contextMenuItem(menu, "Refresh connections"); shown {
				t.Fatal("the connection row offered a panel-wide action")
			}
			for _, section := range menu.Sections {
				for _, item := range section.Items {
					if strings.Contains(item.Label, "file") || strings.Contains(item.Label, "shortcut") || strings.Contains(item.Label, "folder") && item.Label != "Open folder…" {
						t.Fatalf("Connections leaked another sidebar's action %q", item.Label)
					}
				}
			}
			app.closeContextMenu()
			activateMenuItem(t, menu, "Remove…")
			if top := app.overlayHost.Top(); top == nil || top.ID != remoteRemoveOverlay {
				t.Fatal("right-click Remove did not ask about Beta")
			}
			app.overlayHost.Close(remoteRemoveOverlay)
			pane, shown := app.rootHost.ScreenRect(activitylist.ScreenID)
			if !shown {
				t.Fatal("Connections panel is not mounted")
			}
			panel := app.buildActivityRegionContextMenu(tea.Mouse{X: pane.X + 1, Y: pane.Y})
			for _, label := range []string{"Add a connection", "Pair a device", "Refresh connections"} {
				if item := menuItem(t, panel, label); item.Disabled || item.Action == nil {
					t.Fatalf("panel action %q unavailable", label)
				}
			}
			local := app.buildActivityRegionContextMenu(remoteSidebarPoint(t, app, "remote:local", false))
			for _, section := range local.Sections {
				for _, item := range section.Items {
					if item.Label == "Pair again…" || item.Label == "Remove…" || item.Label == "Test connection" {
						t.Fatalf("Local offered saved-connection operation %q", item.Label)
					}
				}
			}
			app.remotes.current = "beta"
			active := app.buildActivityRegionContextMenu(remoteSidebarPoint(t, app, "remote:beta", false))
			if _, shown := contextMenuItem(active, "Remove…"); shown || menuItem(t, active, "Disconnect").Disabled {
				t.Fatal("active connection removal/disconnect policy bypassed")
			}
			app.remotes.current = remoteconn.Local
			app.workspaces.switchGen.Add(1)
			activateMenuItem(t, menu, "Remove…")
			if app.overlayHost.Window(remoteRemoveOverlay) != nil {
				t.Fatal("stale context menu acted in a replacement workspace lifetime")
			}
		})
	}
}

func TestConnectionsRefreshUsesWorkspaceLoadingContract(t *testing.T) {
	app, manager := remoteSidebarFixture(t, 120, 35)
	pane, shown := app.rootHost.ScreenRect(activitylist.ScreenID)
	if !shown {
		t.Fatal("Connections panel is not mounted")
	}
	_, cmd := app.Update(tea.MouseClickMsg{X: pane.X + 1, Y: pane.Y, Button: tea.MouseRight})
	runAppCommand(t, app, cmd)
	menu := app.LastContextMenu
	app.closeContextMenu()
	results := make(chan tea.Msg, 2)
	restore := installDetachedMessageSinkForTest(app, func(msg tea.Msg) { results <- msg })
	defer restore()
	manager.snapshotErr = errors.New("catalog unavailable")
	activateMenuItem(t, menu, "Refresh connections")
	if !app.remotes.loading || !app.wantsFastTick() || app.refreshRemotes() != nil {
		t.Fatal("refresh failed to start the shared animation or admitted duplicate work")
	}
	app.SpinFrame = 100
	app.paintShellFrame()
	progress, ok := app.rootHost.ScreenRect(activitylist.ProgressID)
	list, _ := app.rootHost.ScreenRect(activitylist.ListID)
	if !ok {
		t.Fatal("Connections did not mount the standard progress rule")
	}
	first := app.mainSurf.Buffer().Clone()
	for _, text := range []string{"Refresh connections", "Loading", "Refreshing"} {
		if strings.Contains(bufferPlain(first), text) {
			t.Fatalf("refresh injected a dedicated control/text row %q", text)
		}
	}
	app.SpinFrame = 1500
	app.paintShellFrame()
	changed := false
	for x := progress.X; x < progress.X+progress.W; x++ {
		changed = changed || first.Get(x, progress.Y).FG != app.mainSurf.Buffer().Get(x, progress.Y).FG
	}
	if !changed {
		t.Fatal("Connections loading rule did not animate")
	}
	app.Tree.Visible = false
	if app.wantsFastTick() {
		t.Fatal("hidden Connections kept requesting animation frames")
	}
	app.Tree.Visible = true
	app.setActivity(activityAgents, true)
	if app.wantsFastTick() {
		t.Fatal("Connections loading leaked into Agents")
	}
	app.setActivity(activityRemotes, true)
	if !app.wantsFastTick() {
		t.Fatal("returning to Connections lost pending animation")
	}
	select {
	case result := <-results:
		app.Update(result)
	case <-time.After(2 * time.Second):
		t.Fatal("refresh did not deliver its completion")
	}
	app.paintShellFrame()
	text := bufferPlain(app.mainSurf.Buffer())
	if app.wantsFastTick() || app.remotes.loading || !strings.Contains(text, "Beta") || !strings.Contains(text, "Couldn’t refresh") {
		t.Fatal("failed refresh lost usable connections or failed to settle visibly")
	}
	if got, _ := app.rootHost.ScreenRect(activitylist.ListID); got != list {
		t.Fatal("refresh changed list geometry")
	}
	manager.snapshotErr = nil
	runAppCommand(t, app, app.refreshRemotes())
	app.paintShellFrame()
	if app.remotes.loadError != "" || strings.Contains(bufferPlain(app.mainSurf.Buffer()), "Couldn’t refresh") {
		t.Fatal("successful refresh left the old failure visible")
	}
	for _, item := range app.remoteConnectionItems() {
		if item.ID == "remote.refresh" {
			t.Fatal("dedicated Refresh row survived")
		}
	}
}

func TestConnectionsRailMenuHasOnlyEffectiveNavigation(t *testing.T) {
	app, _ := remoteSidebarFixture(t, 120, 35)
	menu := app.buildActivityRailContextMenu(activitybar.ViewRemotes)
	menuItem(t, menu, "Add a connection")
	menuItem(t, menu, "Pair a device")
	menuItem(t, menu, "Refresh connections")
	for _, section := range menu.Sections {
		for _, item := range section.Items {
			if item.Label == "Unpin shortcut" || item.Label == "Move up" || item.Label == "Move down" {
				t.Fatalf("mandatory Connections offered ineffective action %q", item.Label)
			}
		}
	}
}

func TestConnectionRowsSeparateStateFromAddress(t *testing.T) {
	app, _ := remoteSidebarFixture(t, 120, 28)
	app.remotes.errors["beta"] = "The host refused this device"
	for _, item := range app.remoteConnectionItems() {
		switch item.ID {
		case "remote:local":
			if !item.Active || item.Detail != "" || item.Subtitle != "This computer" {
				t.Fatalf("local row: %+v", item)
			}
		case "remote:alpha":
			if item.Detail != "" || item.Subtitle != "alpha.example" {
				t.Fatalf("saved row: %+v", item)
			}
		case "remote:beta":
			if item.Detail != "Offline" || item.Subtitle != "beta.example:7340" || !strings.Contains(item.Tooltip, "refused") {
				t.Fatalf("failed row: %+v", item)
			}
		}
	}
}

func TestConnectionLeadingCellAndSubtitleToggleTheSameActions(t *testing.T) {
	app, _ := remoteSidebarFixture(t, 120, 32)
	for _, subtitle := range []bool{false, true} {
		point := remoteSidebarPoint(t, app, "remote:local", subtitle)
		point.X--
		app.Update(tea.MouseClickMsg{X: point.X, Y: point.Y, Button: tea.MouseLeft})
		app.Update(tea.MouseReleaseMsg{X: point.X, Y: point.Y, Button: tea.MouseLeft})
		app.paintShellFrame()
		if app.remotes.expanded[remoteconn.Local] == subtitle || strings.Contains(bufferPlain(app.mainSurf.Buffer()), "Open folder…") == subtitle {
			t.Fatalf("the whole row should toggle Local's actions:\n%s", bufferPlain(app.mainSurf.Buffer()))
		}
	}
	for _, item := range app.remoteConnectionItems() {
		if item.Foldable {
			t.Fatalf("unexpected second disclosure target on %q", item.Label)
		}
	}
}

// An open connection shows its whole address and closes its action tree on
// the last action. The scheme is not shown (every connection uses HTTPS) and
// the round trip is the row's state, so the port stays visible in a narrow
// sidebar.
func TestConnectionRowShowsTheAddressAndClosesItsTree(t *testing.T) {
	app, _ := remoteSidebarFixture(t, 120, 28)
	app.remotes.snapshot.Connections[1].URL = "https://185.7.219.84:7340"
	app.remotes.status["beta"] = shellport.RemoteStatus{State: "connected", RTT: 238 * time.Millisecond}
	app.remotes.expanded["beta"] = true
	app.refreshActivityList()
	frame := frameText(app)
	var label, address string
	for line := range strings.SplitSeq(frame, "\n") {
		if strings.Contains(line, "Beta") {
			label = line
		}
		if strings.Contains(line, "185.7.219.84") {
			address = line
		}
	}
	if !strings.Contains(label, "238 ms") || !strings.Contains(address, "185.7.219.84:7340") || strings.Contains(frame, "https://") {
		t.Fatalf("the row must show the round trip and the whole address:\n%s", frame)
	}
	var tree []string
	for line := range strings.SplitSeq(frame, "\n") {
		for _, label := range []string{"Open folder…", "Test connection", "Remove…"} {
			if strings.Contains(line, label) {
				branch := strings.Fields(strings.SplitN(line, label, 2)[0])
				tree = append(tree, branch[len(branch)-1])
			}
		}
	}
	if strings.Join(tree, " ") != "├─ ├─ └─" {
		t.Fatalf("action tree %q, want the last action to close it:\n%s", tree, frame)
	}
}

func TestRemotesWithoutManagerShowsNextStep(t *testing.T) {
	app := newFullTestApp(t)
	app.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	app.setActivity(activityRemotes, true)
	for _, width := range []int{24, 12, 38} {
		app.setSidebarWidth(width)
		app.paintShellFrame()
		r, ok := app.rootHost.ScreenRect(activitylist.ListID)
		if !ok {
			t.Fatal("missing Remotes list")
		}
		var lines []string
		for y := r.Y; y < r.Y+r.H; y++ {
			lines = append(lines, string([]rune(rowText(app, y))[r.X:r.X+r.W]))
		}
		text := strings.Join(strings.Fields(strings.Join(lines, " ")), " ")
		if !strings.Contains(text, "Open the Crude app.") {
			t.Errorf("Remotes at %d: %q", width, text)
		}
	}
}
