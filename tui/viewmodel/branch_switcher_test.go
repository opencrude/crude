package viewmodel

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"crude/workspace/projectstore"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/gitpanel"
	"crude/tui/screens/shellheader"
	"crude/tui/screens/termdock"
	"crude/tui/ui"
)

// The header keeps the branch and the working-tree counts as separate
// clickable segments: the branch opens the branch picker, the counts open Git
// in a window. The footer shows the same counts on its Git button.
func TestHeaderGitSegmentsSplitBranchFromChanges(t *testing.T) {
	app := newFullTestApp(t)
	app.Theme.Tree.Config.UseNerdFont = new(false)
	app.width, app.height = 120, 28
	app.git.panel.SetSnapshot(gitrepo.Snapshot{
		Branch: "main", Ahead: 1, Behind: 2,
		Changes: []gitrepo.Change{{Path: "one"}, {Path: "two"}},
	})
	app.paintShellFrame()

	segments := app.statusHeaderLeftSegments()
	branch := segmentWithAction(segments, "git-branch")
	if branch == nil {
		t.Fatalf("header identity must include the branch segment: %+v", segments)
	}
	changes := segmentWithAction(segments, "git-changes")
	if changes == nil {
		t.Fatalf("header identity must include a separate changes segment: %+v", segments)
	}
	if !strings.Contains(branch.Text, "main") {
		t.Fatalf("branch segment text=%q missing the branch", branch.Text)
	}
	// Each count is a control of its own: it opens what it counts.
	for action, want := range map[string]string{"git-changes": "* 2", "git-outgoing": "↑1", "git-incoming": "↓2"} {
		if count := segmentWithAction(segments, action); count == nil || count.Text != want || count.Tooltip == "" {
			t.Fatalf("%s segment = %+v, want %q", action, count, want)
		}
	}
	if strings.Contains(branch.Text, "*") || strings.Contains(branch.Text, "↑") {
		t.Fatalf("branch segment must not carry working-tree counts: %q", branch.Text)
	}
	if strings.Count(branch.Text, "@")+strings.Count(branch.Text, "") != 1 {
		t.Fatalf("changed-count must not reuse the branch glyph: %q", branch.Text)
	}
	header, footer := rowText(app, 0), rowText(app, app.height-1)
	if !strings.Contains(header, "↑1") || !strings.Contains(header, "↓2") {
		t.Fatalf("header missing tracking: %q", header)
	}
	if !strings.Contains(footer, "Git "+changes.Text+" ↑1 ↓2") {
		t.Fatalf("Git pill disagrees with header: %q", footer)
	}
}

// segmentWithAction returns the first header segment bound to action.
func segmentWithAction(segments []shellheader.Segment, action string) *shellheader.Segment {
	for index := range segments {
		if segments[index].Action == action {
			return &segments[index]
		}
	}
	return nil
}

// Left-click on the header Git segment opens the branch dropdown anchored
// just under the header; right-click keeps the shell region menu contract.
func TestHeaderGitClickOpensBranchDropdown(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 120, 28
	app.git.panel.SetSnapshot(gitrepo.Snapshot{
		RepositoryRoot: t.TempDir(),
		Branch:         "main",
		Branches: []gitrepo.BranchSummary{
			{Name: "main", Current: true},
			{Name: "feature/x"},
			{Name: "origin/main", Remote: true},
		},
	})
	app.paintShellFrame()

	_, cmd := app.Update(shellheader.ActionMsg{Action: "git-branch"})
	if cmd != nil {
		_ = runBranchSwitcherCmd(t, cmd)
	}
	fw := app.windowManager.Window(string(ui.OverlayContextMenu))
	if fw == nil {
		t.Fatal("branch dropdown should open a context menu popup")
	}
	st := app.LastContextMenu
	if st == nil {
		t.Fatal("branch dropdown state missing after open")
	}
	var labels []string
	for _, sec := range st.Sections {
		for _, it := range sec.Items {
			labels = append(labels, it.Label)
		}
	}
	for _, want := range []string{"main", "feature/x", "origin/main", "Pull", "Fetch", "Commit…", "Push…", "Open Git panel", "Review all changes"} {
		if !containsLabel(labels, want) {
			t.Fatalf("dropdown labels=%v missing %q", labels, want)
		}
	}
	// Local/Remote grouping: origin/main must sit under the Remote section.
	remoteOK := false
	for _, sec := range st.Sections {
		if sec.SectionLabel != "Remote" {
			continue
		}
		for _, it := range sec.Items {
			if it.Label == "origin/main" {
				remoteOK = true
			}
		}
	}
	if !remoteOK {
		t.Fatalf("origin/main must list under the Remote section: %+v", st.Sections)
	}
	// Enter on the current branch opens its actions and never checks it out again.
	for _, sec := range st.Sections {
		for _, it := range sec.Items {
			if it.Label == "main" && (it.Action != nil || it.Submenu == nil || !it.Active) {
				t.Fatal("the current branch must have its actions and no switch")
			}
			if it.Label == "feature/x" && (it.Action == nil || it.Submenu == nil) {
				t.Fatal("another branch must switch at once and keep its actions in the submenu")
			}
		}
	}
	// The popup opens directly under its button.
	x, y := fw.Position()
	headerRect, ok := app.rootHost.ScreenRect(shellheader.ScreenID)
	if !ok || headerRect.Empty() {
		t.Fatal("header must be mounted with geometry")
	}
	if y != headerRect.Y+1 {
		t.Fatalf("dropdown y=%d want just below its button (%d)", y, headerRect.Y+1)
	}
	if button := app.headerActionRect("git-branch"); x < headerRect.X || !button.Empty() && (x > button.X || x+4 < button.X) {
		t.Fatalf("dropdown x=%d is not at its button %+v", x, button)
	}
	app.overlayHost.Close(ui.OverlayContextMenu)
}

// No branches (unborn repo / no remotes): fall back to the Git dock panel
// instead of a dead one-item menu.
func TestHeaderGitDropdownFallsBackToPanelWithoutBranches(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 120, 28
	app.git.panel.SetSnapshot(gitrepo.Snapshot{Branch: "main"})
	app.paintShellFrame()

	_, cmd := app.Update(shellheader.ActionMsg{Action: "git-branch"})
	if cmd == nil {
		t.Fatal("fallback must still return the panel toggle command")
	}
	if fw := app.windowManager.Window(string(ui.OverlayContextMenu)); fw != nil {
		t.Fatal("no branches: dropdown must not open, panel toggles instead")
	}
	if !app.gitPanelOpen() {
		t.Fatal("no branches: the Git dock panel must open instead")
	}
}

// Right-click anywhere keeps the region/menu contract: the branch dropdown
// only answers LEFT-click ActionMsgs from the header segment.
func TestHeaderGitRightClickKeepsRegionMenu(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 120, 28
	app.git.panel.SetSnapshot(gitrepo.Snapshot{
		Branch:   "main",
		Branches: []gitrepo.BranchSummary{{Name: "main", Current: true}},
	})
	app.paintShellFrame()

	headerRect, ok := app.rootHost.ScreenRect(shellheader.ScreenID)
	if !ok || headerRect.Empty() {
		t.Fatal("header must be mounted with geometry")
	}
	_, _ = app.dispatchMouseRightClick(tea.MouseClickMsg{X: headerRect.X + 1, Y: headerRect.Y, Button: tea.MouseRight})
	if fw := app.windowManager.Window(string(ui.OverlayContextMenu)); fw != nil {
		t.Fatal("right-click on the header must not open the branch dropdown (no region owns header right-click)")
	}
}

// The workspace root is a header identity segment of its own: clicking it
// lists the recent workspaces and their navigation context-menu commands,
// with the active root disabled like the current branch.
func TestHeaderWorkspacePathClickOpensWorkspaceSwitcher(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 120, 28
	root := t.TempDir()
	wsOf(app).RootPath = root
	app.workspaces.infos = []projectstore.Info{
		{ProjectDir: root, ProjectName: "current"},
		{ProjectDir: filepath.Join(t.TempDir(), "other"), ProjectName: "other"},
	}
	app.paintShellFrame()

	path := segmentWithAction(app.statusHeaderLeftSegments(), "workspace-path")
	if path == nil {
		t.Fatal("the workspace root must be a clickable header segment")
	}
	_, _ = app.Update(shellheader.ActionMsg{Action: "workspace-path"})
	if fw := app.windowManager.Window(string(ui.OverlayContextMenu)); fw == nil {
		t.Fatal("workspace path click must open a workspace switcher popup")
	}
	st := app.LastContextMenu
	if st == nil {
		t.Fatal("workspace switcher state missing after open")
	}
	got := map[string]ui.ContextMenuItem{}
	for _, sec := range st.Sections {
		for _, item := range sec.Items {
			got[item.Label] = item
		}
	}
	for _, want := range []string{"current", "other", "New workspace", "Refresh recent workspaces"} {
		if _, ok := got[want]; !ok {
			t.Fatalf("workspace switcher=%v missing %q", got, want)
		}
	}
	if !got["current"].Active || got["other"].Active || !got["current"].Disabled || got["other"].Disabled {
		t.Fatalf("workspace switcher must disable the current root only: %+v", got)
	}
	fw := app.overlayHost.Window(ui.OverlayContextMenu)
	x, y := fw.Position()
	col, row := windowTextCell(t, fw, "other")
	app.Update(tea.MouseClickMsg{X: x + col, Y: y + row, Button: tea.MouseRight})
	if menu := app.LastContextMenu; menu == nil || menu.Title != "other" || app.settings.preferencePrompt != nil {
		t.Fatal("right-click should show the pointed workspace's actions without opening it")
	}
	windowTextCell(t, app.overlayHost.Window(ui.OverlayContextMenu), "Copy path")
	app.overlayHost.Close(ui.OverlayContextMenu)
}

func TestHeaderWorkspaceSwitcherSearchAndScroll(t *testing.T) {
	app := newFullTestApp(t)
	app.registerOverlayHandlers()
	wsOf(app).Logger = stubLogger{}
	_, _ = app.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	root := filepath.Join("D:/", "catalog-root")
	wsOf(app).RootPath = root
	app.workspaces.infos = []projectstore.Info{{ID: "current", ProjectDir: root, ProjectName: "Current project"}}
	for i := 1; i <= 42; i++ {
		app.workspaces.infos = append(app.workspaces.infos, projectstore.Info{
			ID: fmt.Sprint(i), ProjectName: fmt.Sprintf("Project %02d", i),
			ProjectDir: filepath.Join("D:/workspace-history", "hidden-directory-identifier", fmt.Sprintf("location-%02d", i)),
		})
	}
	openFromHeader := func() ui.Rect {
		t.Helper()
		app.paintShellFrame()
		header, ok := app.rootHost.ScreenRect(shellheader.ScreenID)
		path := app.headerScreen.ActionBounds("workspace-path")
		if !ok || path.Empty() || !strings.Contains(rowText(app, header.Y), "catalog-root") {
			t.Fatalf("workspace path is not on the header: %q", rowText(app, header.Y))
		}
		x := header.X + path.X + path.W/2
		_, cmd := app.Update(tea.MouseClickMsg{X: x, Y: header.Y, Button: tea.MouseLeft})
		runAppCommand(t, app, cmd)
		_, cmd = app.Update(tea.MouseReleaseMsg{X: x, Y: header.Y, Button: tea.MouseLeft})
		runAppCommand(t, app, cmd)
		return header
	}
	header := openFromHeader()
	paintPopup := func() string {
		t.Helper()
		app.forceFrame()
		_ = app.View()
		fw := app.overlayHost.Window(ui.OverlayContextMenu)
		if fw == nil || fw.Surface() == nil || len(fw.Surface().Children()) != 1 {
			t.Fatal("the workspace switcher did not paint")
		}
		return bufferPlain(fw.Surface().Children()[0].Buffer())
	}
	paint := paintPopup()
	if !strings.Contains(paint, "Search workspaces") || !strings.Contains(paint, "Project 01") || strings.Contains(paint, "Project 42") {
		t.Fatalf("popup must start with search and the first page: %s", paint)
	}
	fw := app.overlayHost.Window(ui.OverlayContextMenu)
	frame := fw.Content.(*ui.ComponentWidget)
	bar, ok := frame.Host().ScreenRect(ui.ContextMenuScrollbarID)
	if !ok || bar.Empty() {
		t.Fatal("an overflowing popup must mount a visible scrollbar")
	}
	x, y := fw.Position()
	_, initialHeight := fw.Size()
	// The menu must leave real shell space below it, not just its bottom
	// border. The two workspace commands stay visible on the first page.
	if y+initialHeight >= app.height-app.chromeBottomRows() || initialHeight > 16 ||
		!strings.Contains(paint, "New workspace") || !strings.Contains(paint, "Refresh recent workspaces") {
		t.Fatalf("menu obscures the bottom of the shell or its commands: bounds y=%d height=%d\n%s", y, initialHeight, paint)
	}
	if y != header.Y+1 {
		t.Fatalf("context menu is not anchored under the header: y=%d, header=%+v", y, header)
	}
	_, cmd := app.Update(tea.MouseWheelMsg{X: x + bar.X - 2, Y: y + bar.Y + 1, Button: tea.MouseWheelDown})
	runAppCommand(t, app, cmd)
	list := ui.ContextMenuList(frame)
	if list.Scroll().Offset() == 0 {
		t.Fatal("wheel did not scroll the recents")
	}
	thumb, _ := list.Scroll().ThumbBounds(bar.H)
	_, cmd = app.Update(tea.MouseClickMsg{X: x + bar.X, Y: y + bar.Y + thumb, Button: tea.MouseLeft})
	runAppCommand(t, app, cmd)
	if id, _, captured := frame.Host().CapturedPointer(); !captured || id != ui.ContextMenuScrollbarID {
		t.Fatalf("the scroll thumb did not take pointer capture: id=%q, offset=%d, bar=%+v", id, list.Scroll().Offset(), bar)
	}
	w, _ := fw.Size()
	// Leave the popup horizontally, but keep the motion inside the terminal's
	// actual grid. The thumb must retain capture to the end of its track.
	dragX, dragY := x+w+1, y+bar.Y+bar.H-1
	_, cmd = app.Update(tea.MouseMotionMsg{X: dragX, Y: dragY, Button: tea.MouseLeft})
	runAppCommand(t, app, cmd)
	_, cmd = app.Update(tea.MouseReleaseMsg{X: dragX, Y: dragY, Button: tea.MouseLeft})
	runAppCommand(t, app, cmd)
	paint = paintPopup()
	if list.Scroll().Offset() != list.Scroll().MaxOffset() || !strings.Contains(paint, "Project 42") {
		t.Fatalf("drag did not reveal the end: offset=%d, max=%d\n%s", list.Scroll().Offset(), list.Scroll().MaxOffset(), paint)
	}
	_, cmd = app.Update(tea.PasteMsg{Content: "hidden-directory-idenitfier  location-42"})
	runAppCommand(t, app, cmd)
	paint = paintPopup()
	_, filteredHeight := fw.Size()
	if filteredHeight >= initialHeight || !strings.Contains(paint, "Project 42") || strings.Contains(paint, "Project 01") || !strings.Contains(paint, "New workspace") {
		t.Fatalf("search did not filter the recents by full path or lost the actions: %s", paint)
	}
	_, cmd = app.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	runAppCommand(t, app, cmd)
	if !strings.Contains(paintPopup(), "Search workspaces") {
		t.Fatal("first Escape must clear search, not close the popup")
	}
	_, cmd = app.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	runAppCommand(t, app, cmd)
	if app.overlayHost.IsOpen(ui.OverlayContextMenu) {
		t.Fatal("second Escape must close the popup")
	}
	openFromHeader()
	_, cmd = app.Update(tea.MouseClickMsg{X: app.width - 1, Y: app.height / 2, Button: tea.MouseLeft})
	runAppCommand(t, app, cmd)
	_, cmd = app.Update(tea.MouseReleaseMsg{X: app.width - 1, Y: app.height / 2, Button: tea.MouseLeft})
	runAppCommand(t, app, cmd)
	if app.overlayHost.IsOpen(ui.OverlayContextMenu) {
		t.Fatal("an outside click must dismiss the context menu")
	}
	openFromHeader()
	_, cmd = app.Update(tea.WindowSizeMsg{Width: 80, Height: 14})
	runAppCommand(t, app, cmd)
	paint = paintPopup()
	short := app.overlayHost.Window(ui.OverlayContextMenu)
	_, top := short.Position()
	_, height := short.Size()
	if top+height > app.height-app.chromeBottomRows() || !strings.Contains(paint, "Refresh recent workspaces") {
		t.Fatalf("resizing lost the footer or the menu commands: y=%d height=%d\n%s", top, height, paint)
	}
	_, cmd = app.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	runAppCommand(t, app, cmd)
	_, cmd = app.Update(tea.PasteMsg{Content: "nonexistent"})
	runAppCommand(t, app, cmd)
	_, cmd = app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, app, cmd)
	if !app.overlayHost.IsOpen(ui.OverlayContextMenu) || app.settings.preferencePrompt != nil {
		t.Fatal("Enter with no matches activated a workspace command")
	}
	_, cmd = app.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	runAppCommand(t, app, cmd)
	_, cmd = app.Update(tea.PasteMsg{Content: "location 42"})
	runAppCommand(t, app, cmd)
	_, cmd = app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, app, cmd)
	if p := app.settings.preferencePrompt; p == nil || p.root != app.workspaces.infos[42].ProjectDir {
		t.Fatalf("Enter did not preview the exact filtered workspace: %+v", p)
	}
}

func TestHeaderGitPencilStandsNearItsCount(t *testing.T) {
	app := newFullTestApp(t)
	app.Theme.Tree.Config.UseNerdFont = new(true)
	app.rootHost.SetTheme(app.Theme)
	app.width, app.height = 81, 24
	app.git.panel.SetSnapshot(gitrepo.Snapshot{Branch: "master", Changes: make([]gitrepo.Change, 71)})
	app.paintShellFrame()
	if header := rowText(app, 0); !strings.Contains(header, "\uf040 71") {
		t.Fatalf("one blank cell parts the Git pencil and its count: %q", header)
	}
}

// The change count opens the Git dock panel as its own movable window; the
// branch segment keeps the branch picker.
func TestHeaderChangesClickOpensGitPanelWindow(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 120, 28
	app.git.panel.SetSnapshot(gitrepo.Snapshot{
		Branch:  "main",
		Changes: []gitrepo.Change{{Path: "one"}},
	})
	app.paintShellFrame()

	_, _ = app.Update(shellheader.ActionMsg{Action: "git-changes"})
	if got := app.git.panel.Mode(); got != gitpanel.ModeChanges {
		t.Fatalf("git panel mode=%q want changes", got)
	}
	tab := app.panelTab(termdock.PanelGit)
	if tab == nil || !app.Win.IsFloating(tab.Group) {
		t.Fatalf("change count must open the Git panel in its own window: %+v", tab)
	}
	if !app.panelShown(termdock.PanelGit) {
		t.Fatal("the Git window must be the visible panel")
	}
	if fw := app.windowManager.Window(string(ui.OverlayContextMenu)); fw != nil {
		t.Fatal("change count must not open a dropdown")
	}
}

// Clicking the painted change glyph itself, not a synthetic ActionMsg, must
// open the Git window: the header's hit map has to cover the split segment.
func TestHeaderChangeGlyphClickOpensGitWindow(t *testing.T) {
	app := newFullTestApp(t)
	app.Theme.Tree.Config.UseNerdFont = new(false)
	wsOf(app).Logger = stubLogger{}
	app.width, app.height = 120, 28
	app.git.panel.SetSnapshot(gitrepo.Snapshot{
		Branch:  "main",
		Changes: []gitrepo.Change{{Path: "one"}},
	})
	app.paintShellFrame()
	headerRect, ok := app.rootHost.ScreenRect(shellheader.ScreenID)
	if !ok || headerRect.Empty() {
		t.Fatal("header must be mounted with geometry")
	}
	buf := app.mainSurf.Buffer()
	x := -1
	for col := 0; col < buf.Width(); col++ {
		if buf.Get(col, headerRect.Y).Char == '*' {
			x = col
			break
		}
	}
	if x < 0 {
		t.Fatalf("painted header has no change glyph: %q", rowText(app, headerRect.Y))
	}
	_, cmd := app.Update(tea.MouseClickMsg{X: x, Y: headerRect.Y, Button: tea.MouseLeft})
	runAppCommand(t, app, cmd)
	tab := app.panelTab(termdock.PanelGit)
	if tab == nil || !app.Win.IsFloating(tab.Group) {
		t.Fatalf("clicking the painted change glyph must open the Git window: %+v", tab)
	}
}

func containsLabel(labels []string, want string) bool {
	return slices.Contains(labels, want)
}

// runBranchSwitcherCmd drains the openBranchSwitcher command. The command is
// the context-menu open (synchronous, nil-returning); draining keeps the test
// honest about the Update path returning a command at all.
func runBranchSwitcherCmd(t *testing.T, cmd tea.Cmd) []tea.Msg {
	t.Helper()
	if cmd == nil {
		return nil
	}
	// openContextMenuState returns nil after opening synchronously; tolerate
	// either shape so the test pins behavior, not plumbing.
	if msg := cmd(); msg != nil {
		return []tea.Msg{msg}
	}
	return nil
}

func TestGitPillUsesHeaderNumbersAndWords(t *testing.T) {
	m := newFullTestApp(t)
	for _, nerd := range []bool{false, true} {
		m.Theme.Tree.Config.UseNerdFont = new(nerd)
		for _, n := range []int{5, 1, 0} {
			snap := gitrepo.Snapshot{Branch: "main", Ahead: 2, Behind: 1}
			for i := range n {
				snap.Changes = append(snap.Changes, gitrepo.Change{Path: fmt.Sprintf("file-%d", i)})
			}
			if n == 0 {
				snap.Ahead, snap.Behind = 0, 0
			}
			m.git.panel.SetSnapshot(snap)
			var found bool
			for _, seg := range m.footerStatusSegments() {
				if seg.Action != "git" {
					continue
				}
				found = true
				if n == 0 {
					if seg.Extra != "" || seg.Detail != "Git" {
						t.Fatal(seg)
					}
					continue
				}
				head := segmentWithAction(m.statusHeaderLeftSegments(), "git-changes")
				if head == nil || seg.Extra != head.Text+" ↑2 ↓1" || seg.Detail != "Git, "+gitCountNoun(n, "changed file")+", 2 commits to push, 1 commit to pull" {
					t.Fatalf("nerd=%t, header=%+v footer=%+v", nerd, head, seg)
				}
			}
			if !found {
				t.Fatal("Git missing")
			}
		}
	}
}

// The narrow screens show the same counts as the header: all in the drawer,
// and the changed files on the tab.
func TestCompactGitCountsFollowTheOpenRepository(t *testing.T) {
	for _, touch := range []bool{false, true} {
		for _, icons := range []bool{false, true} {
			t.Run(fmt.Sprintf("touch=%v/icons=%v", touch, icons), func(t *testing.T) {
				app := newFullTestApp(t)
				app.registerOverlayHandlers()
				if touch {
					hostOnBrowser(t, app)
				}
				app.Update(tea.WindowSizeMsg{Width: 46, Height: 32})
				if touch {
					useFinger(t, app, true)
				}
				app.Theme.Tree.Config.UseNerdFont = new(icons)
				snapshot := gitrepo.Snapshot{Branch: "main", Ahead: 2, Behind: 3, Changes: []gitrepo.Change{{Path: "a.go"}}}
				app.presentGitSnapshot(snapshot)
				app.openNavigationDrawer()
				settleDrawer(t, app)
				check := func(want string) {
					t.Helper()
					app.View()
					text := paintedDialog(t, app, navDrawerOverlay)
					if !strings.Contains(text, want) || strings.Contains(text, "↑0") || strings.Contains(text, "↓0") {
						t.Fatalf("missing %q in the drawer:\n%s", want, text)
					}
				}
				check(ui.IconText(ui.EditIcon.ForFont(icons), "1") + " ↑2 ↓3")
				if touch {
					if !slices.ContainsFunc(app.footerScreen.Children(), func(child ui.Component) bool {
						return child.Semantics().Label == "Git, 1 changed file, 2 commits to push, 3 commits to pull"
					}) || app.phoneTabs()[2].Indicator != "1" {
						t.Fatal("the Git tab lost its count or tracking detail")
					}
				}
				snapshot.Ahead, snapshot.Behind, snapshot.Changes = 0, 4, nil
				snapshot.Branch = strings.Repeat("long-branch-", 5)
				app.presentGitSnapshot(snapshot)
				check("↓4")
				if strings.Contains(paintedDialog(t, app, navDrawerOverlay), "↑2") {
					t.Fatal("the drawer kept an old count")
				}
				snapshot.Behind = 0
				app.presentGitSnapshot(snapshot)
				app.View()
				if strings.Contains(paintedDialog(t, app, navDrawerOverlay), "↓4") {
					t.Fatal("the drawer kept an old pull count")
				}
			})
		}
	}
}

// A phone shows a core on Windows and has slash paths itself.
func TestWorkspaceNameOfAnotherSystem(t *testing.T) {
	app := newFullTestApp(t)
	for root, want := range map[string]string{`C:\Users\Ann\notes`: "notes", `C:\work\`: "work", "/home/ann/notes/": "notes", "/": "/"} {
		wsOf(app).RootPath = root
		if got := app.workspaceName(); got != want {
			t.Errorf("%s: %q", root, got)
		}
	}
}
