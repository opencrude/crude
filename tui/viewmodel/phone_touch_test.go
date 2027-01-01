package viewmodel

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/internal/termstream"
	"crude/tui/hostterm"
	filepickerscreen "crude/tui/screens/filepicker"
	"crude/tui/screens/markdownview"
	"crude/tui/screens/navdrawer"
	"crude/tui/screens/shellfooter"
	"crude/tui/screens/shellheader"
	"crude/tui/screens/termdock"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/workspace"
)

// hostOnBrowser binds the app to a browser terminal whose keyboard requests
// arrive on the returned channel. The viewer starts with a mouse.
func hostOnBrowser(t *testing.T, app *App) <-chan bool {
	t.Helper()
	requests := make(chan bool, 64)
	app.ConfigureHostedTerminal(&hostterm.Terminal{Context: t.Context(), NerdFont: true, ShapeCells: true, Keyboard: func(mode byte) { requests <- mode != 0 }})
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

// drawerRow is the screen rect of a row that shows whole. It scrolls the
// drawer's list to a row further down, as a finger does.
func drawerRow(t *testing.T, app *App, label string) ui.Rect {
	t.Helper()
	x, y := app.drawer.window.Position()
	for range 80 {
		for _, row := range app.drawer.screen.Children() {
			if b := row.Bounds(); row.Semantics().Label == label && (!app.touchViewer() || b.H >= ui.PhoneTargetRows) {
				return ui.Rect{X: x + b.X, Y: y + b.Y, W: b.W, H: b.H}
			}
		}
		app.Update(tea.MouseWheelMsg{X: x + 6, Y: y + 8, Button: tea.MouseWheelDown})
		app.View()
	}
	t.Fatalf("drawer has no %q row", label)
	return ui.Rect{}
}

// A finger on a phone-size screen gets every cell: no frame margins, an
// app bar with Back, the file's name and Save, a tab bar of four
// destinations that tile its width, and no shortcut hints. A mouse at the
// same size keeps the desktop chrome.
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
	header, _ := app.rootHost.ScreenRect(shellheader.ScreenID)
	footer, _ := app.rootHost.ScreenRect(shellfooter.ScreenID)
	if header != (ui.Rect{W: 44, H: 3}) || footer != (ui.Rect{Y: 25, W: 44, H: 3}) {
		t.Fatalf("phone bars: header %+v, footer %+v", header, footer)
	}
	if touch := app.mainPaneBounds(); touch != (ui.Rect{Y: 3, W: 44, H: 22}) {
		t.Fatalf("phone content %+v does not fill the space between the bars", touch)
	}
	back := app.headerScreen.ActionBounds("phone.leave-page")
	save := app.headerScreen.ActionBounds("phone.save")
	if back.X != 0 || back.H != 3 || save.Empty() || save.X+save.W > 44 || !strings.Contains(shellBufferRow(app, 1), "sample.txt") {
		t.Fatalf("phone app bar %q: Back %+v, Save %+v", shellBufferRow(app, 1), back, save)
	}
	x := 0
	for _, action := range []string{"phone.chats", "phone.files", "git", "terminals"} {
		r, ok := app.footerSegmentRect(action)
		if !ok || r.X != x || r.Y != 25 || r.H != 3 {
			t.Fatalf("tab %s: %+v (mounted %v), want a slot from %d", action, r, ok, x)
		}
		x += r.W
	}
	if x != 44 {
		t.Fatalf("the tab bar stops at %d", x)
	}
	if paint := app.View().RenderContent(); strings.Contains(paint, "Ctrl+") {
		t.Fatalf("a finger sees shortcut hints:\n%s", paint)
	}
	// The whole slot of a tab takes the press; Back returns to the file.
	files, _ := app.footerSegmentRect("phone.files")
	rowJourneyClick(t, app, files.X+files.W-1, files.Y+files.H-1, tea.MouseLeft)
	if !app.sidebarHostVisible() || app.activity.view != activityFiles {
		t.Fatal("the edge of the Files slot did not open Files")
	}
	if menu := app.headerScreen.ActionBounds("navigation.open"); menu.X != 0 || menu.Empty() {
		t.Fatalf("the Files list has no menu at the start of the app bar: %+v", menu)
	}
	// The drawer lists the open file; its row shows the file again.
	app.openNavigationDrawer()
	settleDrawer(t, app)
	file := drawerRow(t, app, "sample.txt")
	rowJourneyClick(t, app, file.X+file.W/2, file.Y, tea.MouseLeft)
	if app.sidebarHostVisible() || app.drawerOpen() {
		t.Fatal("the drawer's file row did not show the file")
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
	// The drawer holds the workspace, the open tabs and the tools; the tab
	// bar holds Agents, Files, Git and Terminal.
	projection := app.drawer.screen.Projection()
	labels := []string{projection.Title, projection.Header.Label}
	for _, section := range append(projection.Sections, navdrawer.Section{Items: projection.Pinned}) {
		labels = append(labels, section.Title)
		for _, item := range section.Items {
			labels = append(labels, item.Label)
		}
	}
	for _, label := range []string{filepath.Base(root), "Switch workspace", "Open", "sample.txt", "Tools", "Problems", "Workspace", "Command Palette", "Remote", "Errand", "Settings"} {
		if !slices.Contains(labels, label) {
			t.Fatalf("drawer is missing %q: %q", label, labels)
		}
	}
	rowJourneyKey(t, app, tea.KeyEsc)
	settleDrawer(t, app)
	tab, _ := app.footerSegmentRect("phone.files")
	rowJourneyClick(t, app, tab.X+1, tab.Y+1, tea.MouseLeft)
	menu := app.headerScreen.ActionBounds("navigation.open")
	rowJourneyClick(t, app, menu.X+1, menu.Y, tea.MouseLeft)
	settleDrawer(t, app)
	file := drawerRow(t, app, "sample.txt")
	if file.H != ui.PhoneTargetRows {
		t.Fatalf("a touch row is %d lines tall", file.H)
	}
	rowJourneyClick(t, app, file.X+file.W/2, file.Y+file.H-1, tea.MouseLeft)
	if app.drawerOpen() || app.sidebarHostVisible() || app.EditorState.ActiveView != paths[0] {
		t.Fatal("the last line of the file's row did not show the file")
	}

	// Menu opens it from a list; a tap on the darkened page only closes it.
	editor := app.EditorState.Tabs[paths[0]].Editor
	caret, _ := editor.Caret()
	app.Update(hostterm.GestureMsg{Name: termstream.GestureSwipeRight})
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

// The drawer stays under a finger that drags it, both ways. A slow drag
// settles where the finger moved it to, a flick needs no distance, and a
// sheet in front keeps the drawer away.
func TestPhoneDrawerFollowsTheFinger(t *testing.T) {
	root := t.TempDir()
	app := newEditorPaintApp(t, root)
	wsOf(app).RootPath = root
	app.registerOverlayHandlers()
	hostOnBrowser(t, app)
	app.Update(tea.WindowSizeMsg{Width: 45, Height: 47})
	useFinger(t, app, true)
	w := app.drawerWidth()
	drag := func(columns int) {
		app.Update(hostterm.GestureMsg{Name: termstream.GestureDrag, Columns: float64(columns)})
		app.View()
	}
	release := func(name string) {
		app.Update(hostterm.GestureMsg{Name: name})
		if app.drawer.window != nil {
			settleDrawer(t, app)
		}
	}
	edge := func() int { // the columns of the sheet on screen
		x, _ := app.drawer.window.Position()
		return x + w
	}

	drag(-3)
	if app.drawer.window != nil {
		t.Fatal("a drag to the left opened the drawer")
	}
	for _, columns := range []int{1, 7, 20, 12, w + 6} {
		drag(columns)
		if got, want := edge(), min(columns, w); got != want {
			t.Fatalf("a finger %d columns from its start holds %d columns of the drawer, want %d", columns, got, want)
		}
		if app.drawer.animating() {
			t.Fatal("the drawer slides on its own under a finger")
		}
	}
	drag(w / 2)
	release(termstream.GestureDragEnd)
	if !app.drawerOpen() || edge() != w {
		t.Fatal("a drag of half the drawer did not open it")
	}

	// The open drawer follows the finger out. A short drag springs back.
	for _, columns := range []int{-5, -9, -4} {
		drag(columns)
		if got := edge(); got != w+columns {
			t.Fatalf("a finger %d columns to the left holds %d columns of the drawer", -columns, got)
		}
	}
	release(termstream.GestureDragEnd)
	if !app.drawerOpen() || edge() != w {
		t.Fatal("a short drag closed the drawer")
	}
	drag(-w / 2)
	release(termstream.GestureDragEnd)
	if app.drawer.window != nil {
		t.Fatal("a drag of half the drawer did not close it")
	}
	drag(4)
	release(termstream.GestureDragEnd)
	if app.drawer.window != nil {
		t.Fatal("a drag of four columns opened the drawer")
	}
	drag(4)
	release(termstream.GestureSwipeRight)
	if !app.drawerOpen() || edge() != w {
		t.Fatal("a flick did not open the drawer")
	}
	drag(-4)
	release(termstream.GestureSwipeLeft)
	if app.drawer.window != nil {
		t.Fatal("a flick did not close the drawer")
	}

	app.toggleCommandPalette()
	app.View()
	drag(10)
	if app.drawer.window != nil {
		t.Fatal("a drag over a sheet pulled the drawer in")
	}
}

// The drawer manages the open files as a tab strip does: the end of a row
// closes its file and keeps the drawer open, a long press opens the tab's
// menu, and a long list folds until the person asks for all of it. The
// workspace name opens the workspaces.
func TestPhoneDrawerManagesOpenFiles(t *testing.T) {
	root := t.TempDir()
	app := newEditorPaintApp(t, root)
	wsOf(app).RootPath = root
	app.registerOverlayHandlers()
	hostOnBrowser(t, app)
	openEditorTabs(t, app, "a.txt", "b.txt", "c.txt", "d.txt", "e.txt", "f.txt", "g.txt", "h.txt")
	app.Update(tea.WindowSizeMsg{Width: 44, Height: 47})
	useFinger(t, app, true)
	app.openNavigationDrawer()
	settleDrawer(t, app)
	open := func() []string {
		var labels []string
		for _, item := range app.drawer.screen.Projection().Sections[0].Items {
			labels = append(labels, item.Label)
		}
		return labels
	}
	// h.txt is on screen, so it shows although the list is folded.
	if got := open(); !slices.Equal(got, []string{"a.txt", "b.txt", "c.txt", "d.txt", "h.txt", "Show all 8"}) {
		t.Fatalf("folded open files: %q", got)
	}
	all := drawerRow(t, app, "Show all 8")
	rowJourneyClick(t, app, all.X+all.W/2, all.Y+1, tea.MouseLeft)
	if got := open(); len(got) != 8 || !app.drawerOpen() {
		t.Fatalf("Show all: %q (drawer open %v)", got, app.drawerOpen())
	}

	closing := drawerRow(t, app, "Close b.txt")
	rowJourneyClick(t, app, closing.X+closing.W/2, closing.Y+1, tea.MouseLeft)
	app.View()
	if got := open(); len(got) != 7 || slices.Contains(got, "b.txt") || !app.drawerOpen() {
		t.Fatalf("closing b.txt left %q (drawer open %v)", got, app.drawerOpen())
	}
	if app.EditorState.ActiveView != filepath.Join(root, "h.txt") {
		t.Fatalf("closing another file changed the one on screen to %q", app.EditorState.ActiveView)
	}

	row := drawerRow(t, app, "c.txt")
	rowJourneyClick(t, app, row.X+10, row.Y+1, tea.MouseRight)
	st, _, frame := app.contextMenuLevel(0)
	if frame == nil || st.Title != "c.txt" || !st.Sheet {
		t.Fatal("a long press did not open the menu of c.txt")
	}
	app.closeContextMenu()

	header := drawerRow(t, app, "Switch workspace")
	rowJourneyClick(t, app, header.X+6, header.Y+1, tea.MouseLeft)
	if app.drawerOpen() || !app.sidebarHostVisible() || app.activity.view != activityWorkspaces {
		t.Fatal("the workspace name did not open the workspaces")
	}
}

// The app bar shows how the phone's own connection does and has the remote
// color; a tap opens the details as a sheet.
func TestPhoneAppBarShowsTheConnection(t *testing.T) {
	root := t.TempDir()
	app := newEditorPaintApp(t, root)
	wsOf(app).RootPath = root
	app.registerOverlayHandlers()
	hostOnBrowser(t, app)
	openEditorTabs(t, app, "sample.txt")
	app.Update(tea.WindowSizeMsg{Width: 44, Height: 40})
	useFinger(t, app, true)
	glyph := func() string {
		app.View()
		r := app.headerScreen.ActionBounds(shellheader.ConnectionSignalAction)
		if r.Empty() {
			t.Fatal("the app bar has no connection signal")
		}
		return strings.TrimRight(strings.TrimSpace(string([]rune(shellBufferRow(app, 1))[r.X:r.X+r.W])), ui.LargeIconEndMark)
	}
	if got := glyph(); got != "\U000f08bf" {
		t.Fatalf("a connection without a sample shows %q", got)
	}
	for rtt, want := range map[time.Duration]string{20 * time.Millisecond: "\U000f08be", 150 * time.Millisecond: "\U000f08bd", 400 * time.Millisecond: "\U000f08bc"} {
		app.viewer.hosted.SetRoundTrip(rtt)
		app.Update(hostterm.RoundTripMsg{RoundTrip: rtt})
		if got := glyph(); got != want {
			t.Fatalf("a round trip of %v shows %q, want %q", rtt, got, want)
		}
	}
	if bar := app.mainSurf.Buffer().Get(0, 0).BG; !bar.Equal(app.rootHost.Tokens().Color(ui.ColorPopupBg)) {
		t.Fatal("the app bar has a color of its own")
	}
	r := app.headerScreen.ActionBounds(shellheader.ConnectionSignalAction)
	rowJourneyClick(t, app, r.X+r.W/2, r.Y+1, tea.MouseLeft)
	fw := app.overlayHost.Window(ui.OverlayConnectionHealth)
	if fw == nil {
		t.Fatal("a tap on the signal opened nothing")
	}
	x, y := fw.Position()
	if w, h := fw.Size(); x != 0 || w != 44 || y+h != 40 {
		t.Fatalf("the connection details are not a sheet: %d,%d %dx%d", x, y, w, h)
	}
	rowJourneyClick(t, app, 20, 1, tea.MouseLeft)
	if app.overlayHost.Window(ui.OverlayConnectionHealth) != nil {
		t.Fatal("a tap above the sheet did not close it")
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
	// Closing the drawer is navigation: the keyboard stays down until the
	// next tap in text.
	for quiet := time.After(300 * time.Millisecond); ; {
		select {
		case show := <-requests:
			if show {
				t.Fatal("closing the drawer brought the keyboard back")
			}
			continue
		case <-quiet:
		}
		break
	}
	rowJourneyClick(t, app, pane.X+pane.W/2, pane.Y+pane.H/2, tea.MouseLeft)
	awaitKeyboard(t, requests, true, "the next tap in the editor")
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
	// The drawer's Workspace row opens the same page as a footer press.
	workspace := drawerRow(t, app, "Workspace")
	rowJourneyClick(t, app, workspace.X+workspace.W/2, workspace.Y, tea.MouseLeft)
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

// A phone gives a viewer's document the whole width. Its tools, with the
// editor's Undo, Redo and Find, open as a sheet from the app bar: Undo
// reverts the last edit, and Find spans the phone and brings up the
// keyboard for the query.
func TestPhoneFileToolsSheet(t *testing.T) {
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
	md := app.activeMarkdown()
	if md == nil || !md.Tools().InAppBar() {
		t.Fatal("the phone kept the viewer's tool rail")
	}
	pane := app.mainPaneBounds()
	if preview := md.PreviewRect(); preview.X != pane.X || preview.W != pane.W {
		t.Fatalf("the document %+v does not take the pane's width %+v", preview, pane)
	}

	rowJourneyClick(t, app, pane.X+pane.W/2, pane.Y+pane.H/2, tea.MouseLeft)
	awaitKeyboard(t, requests, true, "a tap in the document")
	before := app.EditorState.Editor.Value()
	_, cmd := app.Update(tea.KeyPressMsg{Code: 'x', Text: "x"})
	runAppCommand(t, app, cmd)
	app.View()
	if app.EditorState.Editor.Value() == before {
		t.Fatal("typing did not edit the document")
	}
	openTools := func() (*ui.ComponentWidget, int, int) {
		t.Helper()
		tools := app.headerScreen.ActionBounds("phone.tools")
		if tools.Empty() {
			t.Fatal("the app bar has no Tools")
		}
		rowJourneyClick(t, app, tools.X+tools.W/2, tools.Y, tea.MouseLeft)
		st, win, frame := app.contextMenuLevel(0)
		if frame == nil || st.Title != "Tools" || !st.Sheet {
			t.Fatal("Tools did not open its sheet")
		}
		x, y := win.Position()
		return frame, x, y
	}
	tap := func(frame *ui.ComponentWidget, x, y int, label string) {
		t.Helper()
		col, lines := menuRowLines(t, frame, x, y, label)
		rowJourneyClick(t, app, col, lines[len(lines)/2], tea.MouseLeft)
	}

	frame, x, y := openTools()
	awaitKeyboard(t, requests, false, "opening Tools")
	tap(frame, x, y, "Undo")
	if got := app.EditorState.Editor.Value(); got != before {
		t.Fatalf("Undo in the sheet left %q, want %q", got, before)
	}

	frame, x, y = openTools()
	tap(frame, x, y, "Find")
	fw := app.windowManager.Window(string(ui.OverlayFindReplace))
	if fw == nil {
		t.Fatal("Find did not open")
	}
	if fx, _ := fw.Position(); fx != 0 {
		t.Fatalf("the find bar starts at column %d", fx)
	}
	w, h := fw.Size()
	if w != app.width {
		t.Fatalf("the find bar is %d columns on a %d-column phone", w, app.width)
	}
	awaitKeyboard(t, requests, true, "opening Find")
	// The bar docks between the app bar and the document, so that no match
	// hides behind it.
	app.View()
	_, y = fw.Position()
	if y != app.headerRows() || app.mainPaneBounds().Y != y+h {
		t.Fatalf("the find bar at row %d, %d rows tall, covers the document at %+v", y, h, app.mainPaneBounds())
	}
	for quiet := time.After(300 * time.Millisecond); ; {
		select {
		case show := <-requests:
			if !show {
				t.Fatal("Find put the keyboard away again")
			}
			continue
		case <-quiet:
		}
		break
	}

	cw := fw.Content.(*ui.ComponentWidget)
	closeBar, ok := ui.FindReplaceActionBounds(cw, "find.close")
	if !ok || closeBar.H != ui.PhoneTargetRows {
		t.Fatalf("the find bar has no Close target: %+v", closeBar)
	}
	rowJourneyClick(t, app, closeBar.X+closeBar.W/2, y+closeBar.Y, tea.MouseLeft)
	app.View()
	if app.find.replace != nil || app.mainPaneBounds() != pane {
		t.Fatalf("Close left the document at %+v, want %+v", app.mainPaneBounds(), pane)
	}
}

// A phone shows the folder picker as a sheet as wide as the screen and
// anchored to its bottom edge, below the app bar, as it shows dialogs.
func TestPhoneFolderPickerIsASheet(t *testing.T) {
	root := t.TempDir()
	app := newEditorPaintApp(t, root)
	wsOf(app).RootPath = root
	app.registerOverlayHandlers()
	hostOnBrowser(t, app)
	app.Update(tea.WindowSizeMsg{Width: 44, Height: 40})
	useFinger(t, app, true)
	app.openPicker(root, filepickerscreen.ModeFolder)
	app.View()
	fw := app.overlayHost.Window(ui.OverlayFilePicker)
	if fw == nil {
		t.Fatal("the folder picker did not open")
	}
	x, y := fw.Position()
	w, h := fw.Size()
	if x != 0 || w != app.width || y+h != app.height || y < app.headerRows() || fw.Resizable() {
		t.Fatalf("the picker is at %d,%d size %dx%d (resizable %v) on a %dx%d phone", x, y, w, h, fw.Resizable(), app.width, app.height)
	}
}

// Every place of the drawer takes the whole phone. A panel that was open,
// such as Performance, never stays over the file, the list or the page that
// the person chose next, and the app bar names what is on screen.
func TestPhoneDrawerPlacesReplaceEachOther(t *testing.T) {
	root := t.TempDir()
	app := newEditorPaintApp(t, root)
	wsOf(app).RootPath = root
	hostOnBrowser(t, app)
	if err := os.WriteFile(filepath.Join(root, "notes.txt"), []byte("notes\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	openEditorTabs(t, app, "notes.txt")
	app.Update(tea.WindowSizeMsg{Width: 45, Height: 47})
	useFinger(t, app, true)
	title := func() string { t.Helper(); app.View(); return strings.TrimSpace(shellBufferRow(app, 1)) }

	app.perfDashboard() // mounts the panel, as its first opening does
	for _, panel := range []string{termdock.PanelPerformance, termdock.PanelProblems, termdock.PanelWorkspace} {
		app.toggleWorkspacePanel(panel)
		if app.phonePanel() != panel || !strings.Contains(title(), panelTitles[panel]) || strings.Contains(title(), "notes.txt") {
			t.Fatalf("with %s open the app bar reads %q", panel, title())
		}
		if tab := app.activePhoneTab(); tab != phoneTabNone {
			t.Fatalf("%s belongs to tab %d", panel, tab)
		}
		app.openNavigationDrawer()
		settleDrawer(t, app)
		file := drawerRow(t, app, "notes.txt")
		rowJourneyClick(t, app, file.X+file.W/2, file.Y, tea.MouseLeft)
		if app.phonePanel() != "" || !strings.Contains(title(), "notes.txt") {
			t.Fatalf("%s stayed over the file: %q", panel, title())
		}
	}

	app.toggleWorkspacePanel(termdock.PanelPerformance)
	app.toggleActivity(activityRemotes)
	if app.phonePanel() != "" || !strings.Contains(title(), "Remote") {
		t.Fatalf("the panel stayed over Remotes: %q", title())
	}
}

// Settings is one place on a phone: a list of pages with icons, and a page
// with a way back to the list. The drawer has its one Settings row, not a
// row for each page the person opened. A number field asks for the digits.
func TestPhoneSettingsAreOnePlace(t *testing.T) {
	root := t.TempDir()
	app := newEditorPaintApp(t, root)
	wsOf(app).RootPath = root
	app.registerOverlayHandlers()
	hostOnBrowser(t, app)
	openEditorTabs(t, app, "a.txt")
	app.Update(tea.WindowSizeMsg{Width: 44, Height: 47})
	useFinger(t, app, true)
	page, _ := app.openSettingsPage("auto-review", "")
	if page == nil {
		t.Fatal("the page did not open")
	}
	page.FocusField("auto-permission-confidence")
	app.View()
	if mode := app.softKeyboardMode(); mode != termstream.KeyboardNumber {
		t.Fatalf("a number field asks for keyboard %d", mode)
	}

	app.openNavigationDrawer()
	settleDrawer(t, app)
	for _, item := range app.drawer.screen.Projection().Sections[0].Items {
		if item.Label != "a.txt" {
			t.Fatalf("the open files list %q", item.Label)
		}
	}
	row := drawerRow(t, app, "Settings")
	if !slices.ContainsFunc(app.drawer.screen.Projection().Pinned, func(item navdrawer.Item) bool { return item.Label == "Settings" && item.Active }) {
		t.Fatal("Settings is not marked while one of its pages shows")
	}
	rowJourneyClick(t, app, row.X+10, row.Y+1, tea.MouseLeft)
	if app.drawerOpen() || !app.sidebarHostVisible() || app.activity.view != activitySettings {
		t.Fatal("the Settings row did not go to the list of pages")
	}
	for _, item := range app.settingsSidebarItems() {
		if item.Label != "" && !item.Header && item.Icon == "" {
			t.Errorf("%s has no icon", item.Label)
		}
	}
	if len(app.settings.pages) != 1 {
		t.Fatal("the list of pages closed the page it leads to")
	}

	// Leaving Settings closes its page. Otherwise it would come up again when
	// the last file closes, and nothing on a phone could close it.
	app.showPhoneList(activityFiles)
	app.Update(TickMsg(time.Now()))
	if len(app.settings.pages) != 0 || !app.sidebarHostVisible() || app.activity.view != activityFiles {
		t.Fatalf("Files left %d Settings pages open; list %v of %v", len(app.settings.pages), app.sidebarHostVisible(), app.activity.view)
	}
	app.openSettingsPage("auto-review", "")
	app.openNavigationDrawer()
	settleDrawer(t, app)
	file := drawerRow(t, app, "a.txt")
	rowJourneyClick(t, app, file.X+4, file.Y+1, tea.MouseLeft)
	if len(app.settings.pages) != 0 || app.sidebarHostVisible() || !strings.HasSuffix(app.EditorState.ActiveView, "a.txt") {
		t.Fatalf("the file left %d Settings pages open; list %v, view %q", len(app.settings.pages), app.sidebarHostVisible(), app.EditorState.ActiveView)
	}
}

// A question on a phone takes its own answer from the keyboard of the phone.
// The write-in is in the session deck, which has a host of its own.
func TestPhoneQuestionWriteInOpensKeyboard(t *testing.T) {
	app, prompt := questionDockJourneyApp(t)
	requests := hostOnBrowser(t, app)
	app.Update(tea.WindowSizeMsg{Width: 45, Height: 47})
	useFinger(t, app, true)
	questionDockPaint(app)
	questionDockClickText(t, app, app.sessions.deckRect, "Which release")
	select {
	case show := <-requests:
		if show {
			t.Fatal("a tap on the question brought up the keyboard")
		}
	case <-time.After(200 * time.Millisecond):
	}
	questionDockClickText(t, app, app.sessions.deckRect, "Type your answer")
	awaitKeyboard(t, requests, true, "a tap in the write-in")
	questionDockSend(t, app, tea.KeyPressMsg{Code: 'x', Text: "x"})
	if got := prompt.question.Answer(0); got != "x" {
		t.Fatalf("the answer is %q, want the typed text", got)
	}
}

// A phone on its side has few rows. The question comes first; the message
// field is back when the question is gone or the phone stands up.
func TestPhoneOnItsSideShowsTheQuestion(t *testing.T) {
	app, _ := questionDockJourneyApp(t)
	hostOnBrowser(t, app)
	app.Update(tea.WindowSizeMsg{Width: 94, Height: 15})
	useFinger(t, app, true)
	questionDockPaint(app)
	if !app.phoneSideways() {
		t.Fatal("setup: the phone is not on its side")
	}
	for _, text := range []string{"Which release", "Type your answer", "Skip"} {
		if _, _, ok := presentedTextAt(app, text); !ok {
			t.Fatalf("%q does not show:\n%s", text, ansi.Strip(app.View().RenderContent()))
		}
	}
}

// Find on a phone on its side is one row, so the chat and the whole message
// field stay.
func TestPhoneOnItsSideFindsInOneRow(t *testing.T) {
	app, _ := newRealShellApp(t)
	selectDeckSession(t, app, &workspace.Session{SessionID: "find"}, "agent")
	hostOnBrowser(t, app)
	app.Update(tea.WindowSizeMsg{Width: 94, Height: 17})
	useFinger(t, app, true)
	app.openChatFind()
	questionDockPaint(app)
	_, find, ok := presentedTextAt(app, "Find")
	_, words, found := presentedTextAt(app, "Aa")
	if !ok || !found || find != words {
		t.Fatalf("the query is on row %d and its filters on row %d", find, words)
	}
	g := app.ensureMainPanes().groups[app.Win.ActiveGroup()]
	if g.input.H != phoneFieldRows || g.chat.H < 3 {
		t.Fatalf("the chat has %d rows and the message field %d", g.chat.H, g.input.H)
	}
}

// Back of the device goes up one place, as Back in the app bar does. In a
// chat it keeps the draft, the open question and the run, which Esc clears,
// leaves or offers to stop.
func TestPhoneDeviceBackGoesUpOnePlace(t *testing.T) {
	app, prompt := questionDockJourneyApp(t)
	hostOnBrowser(t, app)
	app.Update(tea.WindowSizeMsg{Width: 45, Height: 47})
	useFinger(t, app, true)
	draft := app.composer.input.Value()
	back := func() {
		t.Helper()
		questionDockSend(t, app, hostterm.GestureMsg{Name: termstream.GestureBack})
		settleDrawer(t, app)
	}

	questionDockClickInput(t, app, prompt)
	questionDockSend(t, app, tea.KeyPressMsg{Code: 'x', Text: "x"})
	back()
	if !app.sidebarHostVisible() || app.activity.view != activityAgents {
		t.Fatal("Back in a chat did not show the agents")
	}
	questionDockAssertRetained(t, app, prompt, "x", draft)
	if len(app.agents.stopping) != 0 {
		t.Fatal("Back offered to stop the agent")
	}
	back() // the first screen: Back stays on it
	if !app.sidebarHostVisible() || app.activity.view != activityAgents {
		t.Fatal("Back left the first screen")
	}

	// A sheet or the drawer closes first; the screen under it stays.
	files, _ := app.footerSegmentRect("phone.files")
	rowJourneyClick(t, app, files.X+1, files.Y, tea.MouseLeft)
	app.openNavigationDrawer()
	settleDrawer(t, app)
	back()
	if app.drawerOpen() || !app.sidebarHostVisible() || app.activity.view != activityFiles {
		t.Fatal("Back did not close only the drawer")
	}
	back()
	if app.activity.view != activityAgents {
		t.Fatal("Back in Files did not go to the agents")
	}
}
