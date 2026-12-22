package viewmodel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/internal/termstream"
	"crude/tui/hostterm"
	"crude/tui/screens/markdownview"
	"crude/tui/screens/shellfooter"
	"crude/tui/screens/shellheader"
	"crude/tui/screens/termdock"
	"crude/tui/theme"
	"crude/tui/ui"
)

// hostOnBrowser binds the app to a browser terminal whose keyboard requests
// arrive on the returned channel. The viewer starts with a mouse.
func hostOnBrowser(t *testing.T, app *App) <-chan bool {
	t.Helper()
	requests := make(chan bool, 64)
	app.ConfigureHostedTerminal(&hostterm.Terminal{Context: t.Context(), NerdFont: true, Keyboard: func(show bool) { requests <- show }})
	return requests
}

func useFinger(t *testing.T, app *App, touch bool) {
	t.Helper()
	_, cmd := app.Update(hostterm.ViewerMsg{Touch: touch})
	runAppCommand(t, app, cmd)
	app.View()
}

// awaitKeyboard waits until the shell asks the viewer for the keyboard
// state want. Requests are newest-wins, so older ones may come first.
func awaitKeyboard(t *testing.T, requests <-chan bool, want bool, what string) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case show := <-requests:
			if show == want {
				return
			}
		case <-deadline:
			t.Fatalf("%s: the keyboard request %v never came", what, want)
		}
	}
}

// settleDrawer completes a slide without advancing the idle shell clock.
func settleDrawer(t *testing.T, app *App) {
	t.Helper()
	app.drawer.startedAt = app.drawer.startedAt.Add(-time.Second)
	app.Update(drawerFrameMsg{app.drawer.screen})
	app.View()
}

func drawerRow(t *testing.T, app *App, label string) ui.Rect {
	t.Helper()
	for _, row := range app.drawer.screen.Children() {
		if row.Semantics().Label == label {
			x, y := app.drawer.window.Position()
			b := row.Bounds()
			return ui.Rect{X: x + b.X, Y: y + b.Y, W: b.W, H: b.H}
		}
	}
	t.Fatalf("drawer has no %q row", label)
	return ui.Rect{}
}

// A finger on a phone-size screen gets every cell: no frame margins, a centred
// header and a dock with wide destinations, and no
// shortcut hints. A mouse at the same size keeps the desktop chrome.
func TestPhoneTouchChromeGivesTheScreenToContent(t *testing.T) {
	root := t.TempDir()
	app := newEditorPaintApp(t, root)
	wsOf(app).RootPath = root
	app.registerOverlayHandlers()
	hostOnBrowser(t, app)
	openEditorTabs(t, app, "sample.txt")
	app.Theme.Spacing.Frame = theme.Insets{Top: 1, Bottom: 1, Left: 2, Right: 2}
	app.Update(tea.WindowSizeMsg{Width: 44, Height: 28})
	app.View()
	mouse := app.mainPaneBounds()
	if header, _ := app.rootHost.ScreenRect(shellheader.ScreenID); header.H != 2 || header.Y != 1 {
		t.Fatalf("a mouse lost the desktop header: %+v", header)
	}

	useFinger(t, app, true)
	touch := app.mainPaneBounds()
	header, _ := app.rootHost.ScreenRect(shellheader.ScreenID)
	footer, _ := app.rootHost.ScreenRect(shellfooter.ScreenID)
	if header != (ui.Rect{W: 44, H: 3}) || footer != (ui.Rect{Y: 26, W: 44, H: 2}) {
		t.Fatalf("phone bars: header %+v, footer %+v", header, footer)
	}
	menu := app.headerScreen.ActionBounds("navigation.open")
	brand := app.headerScreen.ActionBounds(shellheader.ConnectionAction)
	if row := shellBufferRow(app, 1); !strings.HasPrefix(row, "  \ueb94 Crude") || menu.X != 0 || menu.H != header.H || menu.W != brand.X {
		t.Fatalf("phone title %q, menu %+v, wordmark %+v", row, menu, brand)
	}
	if touch.W != 44 || touch.H != mouse.H+1 {
		t.Fatalf("phone content %+v did not get the margins and rules of %+v", touch, mouse)
	}
	var shares []ui.Rect
	for _, action := range []string{"phone.files", "phone.agents", "footer-more"} {
		r, ok := app.footerSegmentRect(action)
		if !ok || r.Y != 26 || r.H != 2 || r.W < 7 {
			t.Fatalf("dock destination %s: %+v (mounted %v)", action, r, ok)
		}
		shares = append(shares, r)
	}
	if save, ok := app.footerSegmentRect("phone.save"); !ok || save.X < shares[2].X+shares[2].W {
		t.Fatalf("Save is not at the end of the dock: %+v", save)
	}
	paint := app.View().RenderContent()
	if strings.Contains(paint, "Ctrl+") {
		t.Fatalf("a finger sees shortcut hints:\n%s", paint)
	}
	// The whole share of a destination takes the press.
	files := shares[0]
	rowJourneyClick(t, app, files.X+files.W-1, files.Y, tea.MouseLeft)
	if !app.sidebarHostVisible() || app.activity.view != activityFiles {
		t.Fatal("the edge of the Files share did not open Files")
	}
	rowJourneyClick(t, app, files.X, files.Y+1, tea.MouseLeft)
	if app.sidebarHostVisible() {
		t.Fatal("Files in the dock did not go back to the editor")
	}

	useFinger(t, app, false)
	if app.mainPaneBounds() != mouse {
		t.Fatalf("a mouse did not get the desktop chrome back: %+v, want %+v", app.mainPaneBounds(), mouse)
	}
}

// The drawer slides in over a darkened workspace from a swipe or Menu. A
// tap on a row goes there; a tap on the darkened workspace, Esc and a swipe
// to the left close it without pressing what lies behind.
func TestPhoneDrawerSlidesAndNavigates(t *testing.T) {
	root := t.TempDir()
	app := newEditorPaintApp(t, root)
	wsOf(app).RootPath = root
	app.registerOverlayHandlers()
	hostOnBrowser(t, app)
	paths := openEditorTabs(t, app, "sample.txt")
	app.Update(tea.WindowSizeMsg{Width: 44, Height: 28})
	useFinger(t, app, true)

	_, firstFrame := app.Update(hostterm.GestureMsg{Name: termstream.GestureSwipeRight})
	app.View()
	if !app.drawerOpen() {
		t.Fatal("a swipe to the right did not open the drawer")
	}
	if x, _ := app.drawer.window.Position(); x >= 0 || x <= -app.drawerWidth() || firstFrame == nil || !app.drawer.framePending {
		t.Fatalf("the drawer did not start its slide off screen: x=%d", x)
	}
	runAppCommand(t, app, firstFrame)
	app.View()
	if x, _ := app.drawer.window.Position(); x != 0 || app.drawer.framePending {
		t.Fatalf("settled drawer at x=%d, pending frame %v", x, app.drawer.framePending)
	}
	paint := app.View().RenderContent()
	for _, label := range []string{filepath.Base(root), "Files", "Agents", "Errand", "Terminal", "Git", "Command Palette", "Settings"} {
		if !strings.Contains(paint, label) {
			t.Fatalf("drawer is missing %q:\n%s", label, paint)
		}
	}
	agents := drawerRow(t, app, "Agents")
	if agents.H != 2 {
		t.Fatalf("a touch row is %d lines tall", agents.H)
	}
	rowJourneyClick(t, app, agents.X+agents.W/2, agents.Y+1, tea.MouseLeft)
	if app.drawerOpen() || !app.sidebarHostVisible() || app.activity.view != activityAgents {
		t.Fatal("the second line of the Agents row did not open Agents")
	}
	back := app.headerScreen.ActionBounds("navigation.back")
	menuOnRight := app.headerScreen.ActionBounds("navigation.open")
	title := shellBufferRow(app, 1)
	if back.X != 0 || back.W < 6 || back.H != 3 || menuOnRight.X < 35 || !strings.Contains(title, "Back") || !strings.Contains(title, "Agents") || strings.Contains(title, "Menu") {
		t.Fatalf("phone header %q: Back %+v, Menu %+v", title, back, menuOnRight)
	}
	rowJourneyClick(t, app, back.X, back.Y+2, tea.MouseLeft)
	if app.sidebarHostVisible() {
		t.Fatal("the lower leading edge of Back did not return to the editor")
	}

	// Menu opens it too; a tap on the darkened editor only closes it.
	editor := app.EditorState.Tabs[paths[0]].Editor
	caret, _ := editor.Caret()
	menu := app.headerScreen.ActionBounds("navigation.open")
	rowJourneyClick(t, app, menu.X+1, menu.Y, tea.MouseLeft)
	settleDrawer(t, app)
	rowJourneyClick(t, app, 42, 3, tea.MouseLeft)
	if app.drawerOpen() || app.drawer.window != nil {
		t.Fatal("a tap beside the drawer did not close it")
	}
	if after, _ := editor.Caret(); after != caret {
		t.Fatalf("the tap that closed the drawer moved the caret: %+v -> %+v", caret, after)
	}

	// Esc and a swipe to the left slide it out.
	for _, close := range []tea.Msg{tea.KeyPressMsg{Code: tea.KeyEsc}, hostterm.GestureMsg{Name: termstream.GestureSwipeLeft}} {
		app.openNavigationMenu()
		settleDrawer(t, app)
		_, cmd := app.Update(close)
		runAppCommand(t, app, cmd)
		app.View()
		if app.drawerOpen() || cmd == nil {
			t.Fatalf("%T did not run the slide out", close)
		}
		if app.drawer.window != nil || app.overlayHost.IsOpen(navDrawerOverlay) {
			t.Fatalf("%T left the drawer open", close)
		}
	}

	// A screen that grows past phone width has no drawer.
	app.openNavigationMenu()
	app.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	app.View()
	if app.drawer.window != nil || app.overlayHost.IsOpen(navDrawerOverlay) {
		t.Fatal("the drawer stayed open on a desktop-size screen")
	}
}

// A finger gets the on-screen keyboard when the focus moves into text and
// loses it when the focus leaves text, like a native app.
func TestPhoneKeyboardFollowsTextFocus(t *testing.T) {
	root := t.TempDir()
	app := newEditorPaintApp(t, root)
	wsOf(app).RootPath = root
	app.registerOverlayHandlers()
	requests := hostOnBrowser(t, app)
	openEditorTabs(t, app, "sample.txt")
	app.Update(tea.WindowSizeMsg{Width: 44, Height: 28})
	useFinger(t, app, true)
	pane := app.mainPaneBounds()
	rowJourneyClick(t, app, pane.X+pane.W/2, pane.Y+pane.H/2, tea.MouseLeft)
	if app.focusTarget() != FocusEditor {
		t.Fatalf("a tap in the editor focused %v", app.focusTarget())
	}
	awaitKeyboard(t, requests, true, "a tap in the editor")
	app.Update(hostterm.GestureMsg{Name: termstream.GestureSwipeRight})
	awaitKeyboard(t, requests, false, "opening the drawer")
	_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	runAppCommand(t, app, cmd)
	settleDrawer(t, app)
	awaitKeyboard(t, requests, true, "closing the drawer")
	files, _ := app.footerSegmentRect("phone.files")
	rowJourneyClick(t, app, files.X+1, files.Y, tea.MouseLeft)
	if app.focusTarget() != FocusTree {
		t.Fatalf("Files focused %v", app.focusTarget())
	}
	awaitKeyboard(t, requests, false, "opening Files")
}

// The live Markdown view is the editor, so a tap in it places the caret and
// asks for the keyboard. Only an SVG drawing, which takes no typing, keeps
// the keyboard down.
func TestPhoneKeyboardOpensForLiveMarkdown(t *testing.T) {
	root := t.TempDir()
	app := newEditorPaintApp(t, root)
	wsOf(app).RootPath = root
	app.registerOverlayHandlers()
	requests := hostOnBrowser(t, app)
	if err := os.WriteFile(filepath.Join(root, "notes.md"), []byte("# Notes\n\nText.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	openEditorTabs(t, app, "notes.md")
	app.Update(tea.WindowSizeMsg{Width: 44, Height: 28})
	useFinger(t, app, true)
	pane := app.mainPaneBounds()
	md := app.activeMarkdown()
	if md == nil || md.Mode() != markdownview.Preview || md.Live() == nil {
		t.Fatal("the Markdown file did not open in its live view")
	}
	rowJourneyClick(t, app, pane.X+pane.W/2, pane.Y+pane.H/2, tea.MouseLeft)
	if app.focusTarget() != FocusEditor || app.markdownPreviewOwnsKeys() || app.activeLive() == nil {
		t.Fatalf("the tap did not focus the live document (focus %v)", app.focusTarget())
	}
	awaitKeyboard(t, requests, true, "a tap in the live Markdown view")
	if !app.setMarkdownMode(markdownview.Source) {
		t.Fatal("the Markdown tab did not switch to its source")
	}
	rowJourneyClick(t, app, pane.X+pane.W/2, pane.Y+pane.H/2, tea.MouseLeft)
	if !app.softKeyboardWanted() {
		t.Fatal("a tap in the Markdown source did not want the keyboard")
	}
}

func TestPhoneWorkspaceWithoutRetiredPage(t *testing.T) {
	root := t.TempDir()
	app := newEditorPaintApp(t, root)
	wsOf(app).RootPath = root
	app.registerOverlayHandlers()
	hostOnBrowser(t, app)
	openEditorTabs(t, app, "sample.txt")
	app.Update(tea.WindowSizeMsg{Width: 44, Height: 28})
	useFinger(t, app, true)
	if strings.Contains(app.View().RenderContent(), "Tabs") {
		t.Fatal("obsolete shortcut on the touch dock")
	}
	app.openNavigationDrawer()
	settleDrawer(t, app)
	if strings.Contains(app.View().RenderContent(), "Open tabs") {
		t.Fatal("obsolete drawer entry")
	}
	app.closeDrawerNow()
	app.View()
	more, ok := app.footerSegmentRect("footer-more")
	if !ok {
		t.Fatal("More is missing")
	}
	rowJourneyClick(t, app, more.X+more.W/2, more.Y, tea.MouseLeft)
	// More dispatches the same message as a direct footer press.
	messages := make(chan tea.Msg, 8)
	t.Cleanup(installDetachedMessageSinkForTest(app, func(msg tea.Msg) { messages <- msg }))
	chooseMenuItem(t, app, "Workspace")
	select {
	case msg := <-messages:
		_, cmd := app.Update(msg)
		runAppCommand(t, app, cmd)
	case <-time.After(3 * time.Second):
		t.Fatal("Workspace was not dispatched")
	}
	app.View()
	if len(app.Win.FloatingGroupIDs()) != 0 || app.mainPaneBounds().W != 44 {
		t.Fatal("Workspace does not fill the phone")
	}
	if app.hub.screen.Page("tabs") != nil || !strings.Contains(app.View().RenderContent(), "Notices") {
		t.Fatal("wrong workspace pages")
	}
}

func TestPhoneAgentDetailsFromHeader(t *testing.T) {
	app := newFullTestApp(t)
	wsOf(app).Logger = stubLogger{}
	id := addBackendTestOrchestrator(t, app)
	t.Cleanup(wsOf(app).CloseAllSessions)
	app.switchToAgentView(id)
	hostOnBrowser(t, app)
	paneJourneySize(app, 44, 28)
	useFinger(t, app, true)
	clickAgentSelector(t, app, shellheader.AgentAction)
	chooseMenuItem(t, app, "Agent details")
	app.View()
	if len(app.Win.FloatingGroupIDs()) != 0 || !app.panelShown(termdock.PanelWorkspace) || app.hub.agents.detail == nil || app.hub.agents.detail.item.ID != "agent:"+id {
		t.Fatal("phone details did not open in the Workspace panel")
	}
	rowJourneyKey(t, app, tea.KeyEsc)
	if app.hub.agents.detail != nil || !app.panelShown(termdock.PanelWorkspace) {
		t.Fatal("Back did not restore the Agents list")
	}
}
