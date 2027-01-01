package viewmodel

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/sessiondb"
	"crude/agent/sessionimport"
	"crude/core/shellport"
	"crude/internal/terminalvt"
	"crude/internal/testterminal"
	"crude/tui/screens/agentrail"
	"crude/tui/screens/details"
	"crude/tui/screens/gitpanel"
	"crude/tui/screens/termdock"
	"crude/tui/screens/workspacehub"
	"crude/tui/ui"
	"crude/tui/viewstate"
	"crude/types/setting"
	"crude/workspace"
	"crude/workspace/gitrepo"
	"crude/workspace/projectstore"
	"crude/workspace/terminalruntime"
)

func detailsTestApp(t *testing.T, width int) *App {
	t.Helper()
	app := railApp(t)
	app.registerOverlayHandlers()
	app.Update(tea.WindowSizeMsg{Width: width, Height: 36})
	app.View()
	return app
}

func detailsKey(t *testing.T, app *App, code rune, mod tea.KeyMod) {
	t.Helper()
	_, cmd := app.Update(tea.KeyPressMsg{Code: code, Mod: mod})
	runAppCommand(t, app, cmd)
	app.View()
}

func detailsShortcut(t *testing.T, app *App) {
	t.Helper()
	detailsKey(t, app, 'i', tea.ModCtrl|tea.ModAlt)
}

func detailsRect(t *testing.T, app *App, id ui.ComponentID) ui.Rect {
	t.Helper()
	r, ok := app.rootHost.ScreenRect(id)
	if id == details.ScreenID {
		r, ok = app.detailsRect()
	}
	if !ok || r.Empty() {
		t.Fatalf("%s is not mounted", id)
	}
	return r
}

func TestDetailsPanelRailFocusAndGeometry(t *testing.T) {
	app := detailsTestApp(t, 160)
	if _, ok := app.detailsRect(); ok {
		t.Fatal("open before request")
	}
	before := app.mainPaneBounds()
	focus := app.rootHost.Focused()
	rail := detailsRect(t, app, agentrail.ScreenID)
	button := detailsRect(t, app, agentrail.DetailsID)
	tip := func(id ui.ComponentID, want string) {
		t.Helper()
		source, ok := app.rootHost.Component(id).(ui.TooltipSource)
		if !ok {
			t.Fatalf("no tooltip on %s", id)
		}
		if label, _, visible := source.Tooltip(); !visible || label != want {
			t.Fatalf("%s tooltip %q", id, label)
		}
	}
	tip(agentrail.DetailsID, "Show details")
	if button.Y != rail.Y {
		t.Fatal("not the first rail control")
	}
	rowJourneyClick(t, app, button.X+1, button.Y, tea.MouseLeft)
	app.View()
	r := detailsRect(t, app, details.ScreenID)
	tip(agentrail.DetailsID, "Hide details")
	tip(details.CloseID, "Close")
	main := app.mainPaneBounds()
	if r.W != 36 || r.X+r.W != rail.X || main.X+main.W+1 != r.X || before.W-main.W != 37 || app.rootHost.Focused() != focus {
		t.Fatalf("rail %+v, details %+v, main %+v -> %+v, focus %s -> %s", rail, r, before, main, focus, app.rootHost.Focused())
	}
	if body := paneJourneyText(app, r); !strings.Contains(body, "Workspace settings") || !strings.Contains(body, "Folder") || !strings.Contains(body, app.workspaceName()) {
		t.Fatal(body)
	}
	detailsShortcut(t, app)
	if app.rootHost.Focused() != details.ListID {
		t.Fatal("shortcut closed instead of moving in")
	}
	detailsKey(t, app, tea.KeyEsc, 0)
	if app.rootHost.Focused() != focus {
		t.Fatalf("Esc left focus on %s", app.rootHost.Focused())
	}
	detailsRect(t, app, details.ScreenID)
	detailsShortcut(t, app)
	detailsShortcut(t, app)
	if _, ok := app.detailsRect(); ok || app.mainPaneBounds() != before || app.rootHost.Focused() != focus {
		t.Fatal("shortcut did not return the original pane")
	}
}

func TestDetailsPanelDrawerAndPhone(t *testing.T) {
	app := detailsTestApp(t, 92)
	before := app.mainPaneBounds()
	detailsShortcut(t, app)
	r := detailsRect(t, app, details.ScreenID)
	if fw := app.details.drawer; fw == nil || fw.Modal() || !fw.Focused() || windowContentHost(fw).Focused() != details.ListID || frameOf(fw).Role() != ui.FramePopover {
		t.Fatal("drawer has no focused popover")
	}
	if app.mainPaneBounds() != before || r.X < before.X || r.X+r.W > app.width {
		t.Fatalf("drawer %+v reduced main %+v -> %+v", r, before, app.mainPaneBounds())
	}
	detailsKey(t, app, tea.KeyF10, tea.ModShift)
	if app.LastContextMenu == nil || !strings.Contains(menuLabels(app.LastContextMenu), "Copy value") {
		t.Fatal("drawer did not open the keyboard menu")
	}
	detailsKey(t, app, tea.KeyEsc, 0)
	detailsKey(t, app, tea.KeyEsc, 0)
	if _, ok := app.detailsRect(); ok || app.overlayHost.IsOpen(detailsOverlay) {
		t.Fatal("Esc left drawer open")
	}
	hostOnBrowser(t, app)
	app.Update(tea.WindowSizeMsg{Width: 44, Height: 24})
	useFinger(t, app, true)
	app.openNavigationDrawer()
	settleDrawer(t, app)
	choice := drawerRow(t, app, "Details")
	rowJourneyClick(t, app, choice.X+4, choice.Y+1, tea.MouseLeft)
	app.View()
	r = detailsRect(t, app, details.ScreenID)
	if r.W != 44 || app.phoneTitle() != "Details" {
		t.Fatalf("phone details %+v title %q", r, app.phoneTitle())
	}
	if rect, ok := app.rootHost.ScreenRect(details.CloseID); ok && !rect.Empty() {
		t.Fatal("phone page kept its desktop close control")
	}
	if body := paneJourneyText(app, r); !strings.Contains(body, app.workspaceName()) || !strings.Contains(body, "Workspace") {
		t.Fatal(body)
	}
	runAppCommand(t, app, app.deviceBack())
	app.View()
	if _, ok := app.detailsRect(); ok {
		t.Fatal("phone Back did not close the page")
	}
}

func TestDetailsPanelPaletteAndRowMenu(t *testing.T) {
	app := detailsTestApp(t, 160)
	home := filepath.Dir(app.ws.RootPath())
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	copied := recordingClipboard(t, app)
	detailsKey(t, app, 'p', tea.ModCtrl|tea.ModAlt)
	for _, c := range "details panel" {
		_, cmd := app.Update(tea.KeyPressMsg{Code: c, Text: string(c)})
		runAppCommand(t, app, cmd)
	}
	app.View()
	if !strings.Contains(frameText(app), "Details Panel") {
		t.Fatal("palette does not list Details Panel")
	}
	detailsKey(t, app, tea.KeyEnter, 0)
	detailsRect(t, app, details.ScreenID)
	detailsKey(t, app, tea.KeyF10, tea.ModShift)
	if menu := app.LastContextMenu; menu == nil || !strings.Contains(menuLabels(menu), "Copy value") || !strings.Contains(menuLabels(menu), "Copy all details") {
		t.Fatal("keyboard copy menu did not open")
	}
	chooseMenuItem(t, app, "Copy value")
	if got := copied(); got != app.ws.RootPath() {
		t.Fatalf("copied path %q, want %q", got, app.ws.RootPath())
	}
	detailsKey(t, app, tea.KeyF10, tea.ModShift)
	chooseMenuItem(t, app, "Copy all details")
	if got := copied(); got != app.workspaceName()+"\nWorkspace\nFolder: "+app.ws.RootPath() {
		t.Fatalf("copied details %q", got)
	}
}

func TestDetailsPanelDragAndViewMemory(t *testing.T) {
	app := detailsTestApp(t, 202)
	detailsShortcut(t, app)
	drag := func(delta, want int) {
		t.Helper()
		r := detailsRect(t, app, detailsDivider)
		x, y := r.X, r.Y+r.H/2
		app.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
		app.View()
		app.Update(tea.MouseMotionMsg{X: x + delta, Y: y, Button: tea.MouseLeft})
		app.presentImmediateFrame()
		app.View()
		app.Update(tea.MouseReleaseMsg{X: x + delta, Y: y, Button: tea.MouseLeft})
		app.View()
		if got := detailsRect(t, app, details.ScreenID).W; got != want || app.rootHost.HasPointerCapture() {
			t.Fatalf("width=%d want %d capture=%v", got, want, app.rootHost.HasPointerCapture())
		}
	}
	drag(-100, 64)
	drag(100, 28)
	drag(-10, 38)
	old := app.captureViewMemory()
	app.Update(tea.WindowSizeMsg{Width: 110, Height: 30})
	app.View()
	if app.details.mount.form != detailsDrawer || app.mainPaneBounds().W < 60 {
		t.Fatalf("main area squeezed: %+v", app.mainPaneBounds())
	}
	if got := app.captureViewMemory().Layout; got.DetailsWidth != 38 || !got.DetailsOpen {
		t.Fatalf("resize changed preference: %+v", got)
	}
	restored := detailsTestApp(t, 202)
	restored.installViewMemory(old)
	restored.View()
	if detailsRect(t, restored, details.ScreenID).W != 38 {
		t.Fatal("wrong restored width")
	}
	close := detailsRect(t, restored, details.CloseID)
	rowJourneyClick(t, restored, close.X+1, close.Y, tea.MouseLeft)
	saved := restored.captureViewMemory().Layout
	if saved.DetailsOpen || saved.DetailsWidth != 38 {
		t.Fatalf("closed view %+v", saved)
	}
	restored.installViewMemory(viewstate.Memory{})
	restored.View()
	if restored.details.open || restored.details.columns() != 36 {
		t.Fatal("empty record did not restore defaults")
	}
}

func TestDetailsPanelNarrowHeaderAndOutsideClick(t *testing.T) {
	app := detailsTestApp(t, 84)
	focus := app.rootHost.Focused()
	r := app.headerScreen.ActionBounds(agentrail.ActionDetails)
	outer := detailsRect(t, app, app.headerScreen.ID())
	if r.Empty() {
		t.Fatal("no header action")
	}
	rowJourneyClick(t, app, outer.X+r.X, outer.Y+r.Y, tea.MouseLeft)
	detailsRect(t, app, details.ScreenID)
	if app.rootHost.Focused() != focus || app.focusedPopup() != nil {
		t.Fatal("pointer took keyboard")
	}
	side := detailsRect(t, app, app.tree.screen.ID())
	clicked := false
	for y := range side.H {
		if strings.Contains(rowText(app, side.Y+y), "main.go") {
			rowJourneyClick(t, app, side.X+5, side.Y+y, tea.MouseLeft)
			clicked = true
			break
		}
	}
	if !clicked || app.focusTarget() != FocusEditor || !app.details.open {
		t.Fatalf("outside click: focus %v details %v", app.focusTarget(), app.details.open)
	}
	detailsKey(t, app, tea.KeyEsc, 0)
	if app.details.open {
		t.Fatal("Esc did not close the drawer")
	}
	editor := app.rootHost.Focused()
	detailsShortcut(t, app)
	detailsShortcut(t, app)
	if app.details.open || app.rootHost.Focused() != editor || app.focusTarget() != FocusEditor {
		t.Fatal("drawer shortcut did not restore editor focus")
	}
	detailsShortcut(t, app)
	fw := app.details.drawer
	if fw == nil {
		t.Fatal("missing drawer")
	}
	x, y := fw.Position()
	close, ok := windowContentHost(fw).ScreenRect(details.CloseID)
	if !ok || close.Empty() {
		t.Fatal("missing close")
	}
	rowJourneyClick(t, app, x+close.X+1, y+close.Y, tea.MouseLeft)
	if app.details.open || app.rootHost.Focused() != editor {
		t.Fatal("drawer close did not restore editor focus")
	}
}

func TestDetailsPanelWorkspaceActions(t *testing.T) {
	app := detailsTestApp(t, 180)
	app.git.panel.SetSnapshot(gitrepo.Snapshot{Branch: "main", Changes: []gitrepo.Change{{Path: "file"}}})
	detailsShortcut(t, app)
	r := detailsRect(t, app, details.ScreenID)
	body := paneJourneyText(app, r)
	if !strings.Contains(body, "1 file") || !strings.Contains(body, "Branch") || !strings.Contains(body, "main") {
		t.Fatal(body)
	}
	for y := range r.H {
		if row, ok := app.details.mount.screen.RowAt(y); ok && row.ID == "branch" {
			rowJourneyClick(t, app, r.X+4, r.Y+y, tea.MouseRight)
			if app.LastContextMenu == nil || !strings.Contains(menuLabels(app.LastContextMenu), "Copy value") {
				t.Fatal("no menu for the pointed row")
			}
			detailsKey(t, app, tea.KeyEsc, 0)
			break
		}
	}
	detailsKey(t, app, tea.KeyHome, 0)
	detailsKey(t, app, tea.KeyEnter, 0)
	if app.activity.view != activityFiles || app.focusTarget() != FocusTree || !app.details.open {
		t.Fatal("Folder did not open Files beside details")
	}
	detailsShortcut(t, app)
	detailsKey(t, app, tea.KeyDown, 0)
	detailsKey(t, app, tea.KeySpace, 0)
	if !app.gitPanelOpen() || app.git.panel.Mode() != gitpanel.ModeChanges || !app.details.open {
		t.Fatal("Branch did not open Git beside details")
	}
}

type detailsStorageFixture struct {
	shellport.Workspace
	shellport.WorkspaceData
	started chan context.Context
	release chan struct{}
}

func (w *detailsStorageFixture) WorkspaceStorage(ctx context.Context) (projectstore.StorageReport, error) {
	w.started <- ctx
	select {
	case <-ctx.Done():
		return projectstore.StorageReport{}, ctx.Err()
	case <-w.release:
		return projectstore.StorageReport{Categories: []projectstore.StorageCategory{{ID: projectstore.StorageHistory, Bytes: 12 << 20}}}, nil
	}
}
func TestDetailsPanelClosedAndLateRead(t *testing.T) {
	app := detailsTestApp(t, 160)
	owner := &detailsStorageFixture{Workspace: app.ws, started: make(chan context.Context, 1), release: make(chan struct{})}
	app.ws = owner
	defer func() { app.ws = owner.Workspace }()
	now := time.Now()
	for i := range 5 {
		if cmd := app.tickDetails(now.Add(time.Duration(i) * time.Second)); cmd != nil || app.details.mount != nil {
			t.Fatal("closed panel scheduled work")
		}
	}
	cmd := app.toggleDetails(true)
	if cmd == nil {
		t.Fatal("missing storage request")
	}
	app.View()
	msg := detailsHistoryMsg{owner: owner, generation: app.workspaces.switchGen.Load(), read: app.details.read, bytes: 15 << 20}
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	select {
	case ctx := <-owner.started:
		app.closeDetails()
		select {
		case <-ctx.Done():
		case <-time.After(2 * time.Second):
			t.Fatal("close did not cancel")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("read did not start")
	}
	if got := <-done; got != nil {
		t.Fatalf("cancelled read delivered %T", got)
	}
	close(owner.release)
	runAppCommand(t, app, app.toggleDetails(true))
	app.View()
	app.Update(msg)
	msg.read = app.details.read
	msg.generation++
	app.Update(msg)
	msg.generation--
	msg.owner = owner.Workspace
	app.Update(msg)
	app.tickDetails(time.Now().Add(time.Second))
	app.View()
	r := detailsRect(t, app, details.ScreenID)
	if body := paneJourneyText(app, r); !strings.Contains(body, "12 MB") || strings.Contains(body, "15 MB") {
		t.Fatal(body)
	}
	app.hub.storage.SetData(workspacehub.StorageData{Read: time.Now(), Report: projectstore.StorageReport{Categories: []projectstore.StorageCategory{{ID: projectstore.StorageHistory, Bytes: 5 << 20}}}})
	app.tickDetails(time.Now().Add(2 * time.Second))
	app.View()
	if body := paneJourneyText(app, r); !strings.Contains(body, "5 MB") {
		t.Fatal(body)
	}
	app.ws = owner.Workspace
	detailsKey(t, app, tea.KeyEnd, 0)
	detailsKey(t, app, tea.KeyUp, 0)
	detailsKey(t, app, tea.KeyEnter, 0)
	if !app.workspaceHubShown() || app.hub.screen.Active() != workspacehub.TabStorage || !app.termDockOwnsKeys() {
		t.Fatal("History did not focus Storage")
	}
	detailsShortcut(t, app)
	if app.termDockOwnsKeys() || app.rootHost.Focused() != details.ListID {
		t.Fatal("dock kept the keyboard")
	}
	detailsKey(t, app, tea.KeyEsc, 0)
	if !app.termDockOwnsKeys() {
		t.Fatal("Esc did not return to Storage")
	}
}

func TestDetailsPanelMore(t *testing.T) {
	app := detailsTestApp(t, 50)
	if !app.headerScreen.ActionBounds(agentrail.ActionDetails).Empty() {
		t.Fatal("extra header action")
	}
	r, ok := app.footerSegmentRect("footer-more")
	if !ok {
		t.Fatal(frameText(app))
	}
	rowJourneyClick(t, app, r.X+1, r.Y, tea.MouseLeft)
	chooseMenuItem(t, app, "Details")
	detailsRect(t, app, details.ScreenID)
}

func TestDetailsPanelSavedAndOpenChats(t *testing.T) {
	app := detailsTestApp(t, 180)
	ws := wsOf(app)
	if ws.SessionsByID == nil {
		ws.SessionsByID = make(map[string]*workspace.Session)
	}
	ws.SessionsByID["active"] = &workspace.Session{SessionID: "active"}
	ws.SessionsByID["new"] = &workspace.Session{SessionID: "new"}
	defer func() { delete(ws.SessionsByID, "active"); delete(ws.SessionsByID, "new") }()
	cache := &app.workspaces.sessions
	cache.sessions = []sessiondb.SessionMeta{{ID: "empty"}, {ID: "saved", MessageCount: 3}, {ID: "active", TurnCount: 1}}
	cache.byID = map[string]int{"empty": 0, "saved": 1, "active": 2}
	cache.revision++
	cache.readAt = time.Now()
	app.agents.foreign = foreignSessions{owner: app.ws, entries: []sessionimport.Entry{{ID: "external"}, {ID: "imported", Imported: "saved"}}, revision: 1}
	detailsShortcut(t, app)
	if got := app.details.mount.screen.Data().Text(); !strings.Contains(got, "Chats: 4") {
		t.Fatal(got)
	}
	detailsKey(t, app, tea.KeyDown, 0)
	detailsKey(t, app, tea.KeyEnter, 0)
	if app.activity.view != activityAgents || app.focusTarget() != FocusTree || !app.details.open {
		t.Fatal("Chats did not open alongside Details")
	}
}

func TestDetailsPanelDoesNotPasteBehindIt(t *testing.T) {
	app := detailsTestApp(t, 180)
	detailsShortcut(t, app)
	before := app.composer.input.Value()
	_, cmd := app.Update(tea.PasteMsg{Content: "private draft"})
	runAppCommand(t, app, cmd)
	if app.composer.input.Value() != before {
		t.Fatal("paste went behind Details")
	}
}

func TestDetailsPanelTerminalFocus(t *testing.T) {
	app := detailsTestApp(t, 180)
	command, args := testterminal.Command(t, "echo", "READY")
	info, err := createAppTerminal(t, app, terminalruntime.CreateOptions{Command: command, Args: args, CWD: t.TempDir(), Cols: 100, Rows: 20})
	if errors.Is(err, terminalvt.ErrNoCGO) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.discardTerminalUI)
	app.openTerminalAsTab(info.ID)
	app.View()
	runTerminalCommand(t, app, app.drainTerminalCommands())
	service := termSvc(app)
	dirty, cancel, err := service.Subscribe(info.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	waitFor := func(want string) {
		t.Helper()
		timeout := time.NewTimer(5 * time.Second)
		defer timeout.Stop()
		for {
			page, err := service.Rows(info.ID, terminalvt.RowRequest{Start: -1})
			if err != nil {
				t.Fatal(err)
			}
			output := terminalProjectionText(page)
			if strings.Contains(output, "hidden") || strings.Contains(output, "!") {
				t.Fatalf("terminal received input behind Details: %q", output)
			}
			if strings.Contains(output, want) {
				return
			}
			select {
			case <-dirty:
			case <-timeout.C:
				t.Fatalf("terminal missing %q in %q", want, output)
			}
		}
	}
	waitFor("READY")
	if !app.terminalOwnsKeys() {
		t.Fatal("terminal not focused")
	}
	detailsShortcut(t, app)
	if app.terminalOwnsKeys() || app.rootHost.Focused() != details.ListID {
		t.Fatal("terminal still owns the keyboard")
	}
	send := func(msg tea.Msg) {
		t.Helper()
		_, cmd := app.Update(msg)
		runTerminalCommand(t, app, cmd)
		runTerminalCommand(t, app, app.drainTerminalCommands())
	}
	send(tea.KeyPressMsg{Code: '!', Text: "!"})
	send(tea.PasteMsg{Content: "hidden"})
	detailsKey(t, app, tea.KeyEsc, 0)
	if !app.terminalOwnsKeys() || !app.details.open {
		t.Fatal("Esc did not return to the terminal")
	}
	send(tea.KeyPressMsg{Code: 'x', Text: "x"})
	send(tea.PasteMsg{Content: "returned"})
	waitFor("xreturned")
}

func TestDetailsPanelUpdatesOnlyAtDeadline(t *testing.T) {
	app := detailsTestApp(t, 92)
	detailsShortcut(t, app)
	app.git.panel.SetSnapshot(gitrepo.Snapshot{Branch: "feature", Changes: []gitrepo.Change{{Path: "a"}, {Path: "b"}, {Path: "c"}}})
	due := app.details.next
	app.tickDetails(due.Add(-time.Nanosecond))
	app.View()
	if strings.Contains(app.details.mount.screen.Data().Text(), "Branch:") {
		t.Fatal("early refresh")
	}
	app.tickDetails(due)
	app.View()
	if !strings.Contains(app.details.mount.screen.Data().Text(), "Branch: feature\nChanges: 3 files") || app.details.next != due.Add(500*time.Millisecond) {
		t.Fatal("stale workspace")
	}
	app.git.panel.SetSnapshot(gitrepo.Snapshot{Detached: true, Branch: "detached@123456"})
	app.tickDetails(app.details.next)
	app.View()
	if got := app.details.mount.screen.Data().Text(); strings.Contains(got, "Branch:") || strings.Contains(got, "Changes:") {
		t.Fatal(got)
	}
	r := detailsRect(t, app, details.ScreenID)
	for y := range r.H {
		if row, ok := app.details.mount.screen.RowAt(y); ok && row.ID == "settings" {
			if fw := app.windowManager.WindowAt(r.X+5, r.Y+y); fw == nil || fw != app.details.drawer {
				t.Fatal("Settings hit a control under the drawer")
			}
			rowJourneyClick(t, app, r.X+5, r.Y+y, tea.MouseLeft)
			if app.details.open || app.settings.scope != setting.ScopeWorkspace {
				t.Fatalf("Settings: drawer=%v scope=%q", app.details.open, app.settings.scope)
			}
			return
		}
	}
	t.Fatal("no Settings action")
}

func TestDetailsPanelDrawerCoversDockDivider(t *testing.T) {
	app := detailsTestApp(t, 92)
	if !app.terminals.dock.ShowPanel(termdock.PanelWorkspace) {
		t.Fatal("no workspace dock")
	}
	app.View()
	detailsShortcut(t, app)
	r := detailsRect(t, app, details.ScreenID)
	y := app.terminals.dockRect.Y
	if !r.Contains(r.X, y) {
		t.Fatalf("dock %d does not meet drawer %v", y, r)
	}
	for x := r.X + 2; x < r.X+r.W-2; x++ {
		if c := app.compositor.CurrentBuffer().Get(x, y); c.Char > ' ' {
			t.Fatalf("dock shows through drawer: %q at %d,%d", c.Char, x, y)
		}
	}
}
