package viewmodel

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/shelltree"
	"crude/tui/ui"
	"crude/types/setting"
)

func treeActionsApp(t *testing.T) (*App, string) {
	t.Helper()
	app, _ := newRealShellApp(t)
	recordingClipboard(t, app) // This fixture never changes the developer’s desktop clipboard.
	root := app.ws.RootPath()
	for path, data := range map[string]string{
		"manual/guide.txt": "guide",
		"src/main.go":      "package main\n",
		"notes.txt":        "notes",
		"target/inner.txt": "inner",
	} {
		full := filepath.Join(root, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_, _ = app.Update(tea.WindowSizeMsg{Width: 120, Height: 34})
	app.setActivity(activityFiles, true)
	runAppCommand(t, app, app.Tree.Model.RefreshFromDisk())
	_ = app.View()
	return app, root
}

func treeDrag(t *testing.T, app *App, from string, toX, toY int) {
	t.Helper()
	x, y := editorTreePoint(t, app, from)
	_, _ = app.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	_, _ = app.Update(tea.MouseMotionMsg{X: x, Y: y + 1, Button: tea.MouseLeft})
	_, _ = app.Update(tea.MouseMotionMsg{X: toX, Y: toY, Button: tea.MouseLeft})
	_ = app.View()
}

func treeRelease(t *testing.T, app *App, x, y int) {
	t.Helper()
	_, cmd := app.Update(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
	runAppCommand(t, app, cmd)
	_ = app.View()
}

func treeKey(t *testing.T, app *App, key tea.KeyPressMsg) {
	t.Helper()
	app.setFocusTree()
	_, cmd := app.Update(key)
	runAppCommand(t, app, cmd)
	_ = app.View()
}

func treeSelect(t *testing.T, app *App, name string) {
	t.Helper()
	x, y := editorTreePoint(t, app, name)
	_, _ = app.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	treeRelease(t, app, x, y)
}

func requireFile(t *testing.T, path, want string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil || string(data) != want {
		t.Fatalf("%s: %q err=%v, want %q", path, data, err, want)
	}
}

func requireMissing(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("%s still exists", path)
	}
}

// Dragging a file onto a folder previews the destination, asks, moves only
// on Move, and Ctrl+Z in the tree moves it back.
func TestTreeDragMovesAfterConfirmAndUndoes(t *testing.T) {
	app, root := treeActionsApp(t)
	tx, ty := editorTreePoint(t, app, "target")
	treeDrag(t, app, "notes.txt", tx, ty)
	if !strings.Contains(frameText(app), "Move to target") {
		t.Fatal("drag did not name the receiving folder")
	}
	requireFile(t, filepath.Join(root, "notes.txt"), "notes")
	treeRelease(t, app, tx, ty)
	if !app.overlayHost.IsOpen(overlayTreeMove) || !strings.Contains(app.View().RenderContent(), "Move notes.txt to target?") {
		t.Fatal("drop did not ask before moving")
	}
	requireFile(t, filepath.Join(root, "notes.txt"), "notes")
	_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, app, cmd)
	_ = app.View()
	requireMissing(t, filepath.Join(root, "notes.txt"))
	requireFile(t, filepath.Join(root, "target", "notes.txt"), "notes")
	if app.Tree.Model.NodeByPath(filepath.Join(root, "target", "notes.txt")) == nil {
		t.Fatal("tree did not show the moved file")
	}

	treeKey(t, app, tea.KeyPressMsg{Code: 'z', Mod: tea.ModCtrl})
	requireFile(t, filepath.Join(root, "notes.txt"), "notes")
	requireMissing(t, filepath.Join(root, "target", "notes.txt"))
}

// Esc, Cancel and drops that change nothing leave every file in place.
func TestTreeDragCancelAndInvalidDropsChangeNothing(t *testing.T) {
	app, root := treeActionsApp(t)
	tx, ty := editorTreePoint(t, app, "target")
	treeDrag(t, app, "notes.txt", tx, ty)
	app.setFocusTree()
	_, _ = app.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	treeRelease(t, app, tx, ty)
	if app.overlayHost.Window(overlayTreeMove) != nil {
		t.Fatal("a cancelled drag still asked to move")
	}

	treeDrag(t, app, "notes.txt", tx, ty)
	treeRelease(t, app, tx, ty)
	_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyRight})
	runAppCommand(t, app, cmd)
	_, cmd = app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, app, cmd)
	requireFile(t, filepath.Join(root, "notes.txt"), "notes")

	// A folder dropped into itself is not offered.
	sx, sy := editorTreePoint(t, app, "src")
	treeDrag(t, app, "src", sx, sy)
	if ghost := app.dragGhost(); !ghost.Blocked || ghost.Intent != "" || strings.Contains(frameText(app), "Drop on another folder") {
		t.Fatal("dropping a folder into itself was offered")
	}
	treeRelease(t, app, sx, sy)
	if app.overlayHost.Window(overlayTreeMove) != nil {
		t.Fatal("a folder drop into itself asked to move")
	}
	requireFile(t, filepath.Join(root, "src", "main.go"), "package main\n")
}

func TestTreeSearchShallowFirstFromFilterToEditor(t *testing.T) {
	for _, width := range []int{80, 160} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			app, root := treeActionsApp(t)
			app.Update(tea.WindowSizeMsg{Width: width, Height: 24})
			app.setFocusTree()
			app.rootHost.Focus(shelltree.FilterID)
			for _, ch := range "txt" {
				_, cmd := app.Update(tea.KeyPressMsg{Code: ch, Text: string(ch)})
				runAppCommand(t, app, cmd)
				_ = app.View()
			}
			_, near := editorTreePoint(t, app, "notes.txt")
			_, parent := editorTreePoint(t, app, "manual")
			_, deep := editorTreePoint(t, app, "guide.txt")
			tree, _ := app.rootHost.ScreenRect(shelltree.TreeID)
			if near != tree.Y || parent <= near || deep != parent+1 {
				t.Fatalf("tree starts at %d, notes.txt at %d, manual at %d, guide.txt at %d", tree.Y, near, parent, deep)
			}
			_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
			runAppCommand(t, app, cmd)
			if app.EditorState.Tabs[filepath.Join(root, "notes.txt")] == nil {
				t.Fatal("Enter did not open the first painted match")
			}
		})
	}
}

func TestTreeSearchKeyboardRoundTrip(t *testing.T) {
	app, root := treeActionsApp(t)
	app.setFocusTree()
	key := func(k tea.KeyPressMsg) {
		t.Helper()
		_, cmd := app.Update(k)
		runAppCommand(t, app, cmd)
		_ = app.View()
	}
	key(tea.KeyPressMsg{Code: tea.KeyTab})
	if app.rootHost.Focused() != shelltree.FilterID {
		t.Fatal("Tab from the unfiltered tree did not reach search")
	}
	for _, ch := range "txt" {
		key(tea.KeyPressMsg{Code: ch, Text: string(ch)})
	}
	for _, step := range []struct {
		code rune
		want ui.ComponentID
	}{
		{tea.KeyDown, shelltree.TreeID},
		{tea.KeyDown, shelltree.TreeID},
		{tea.KeyTab, shelltree.FilterID},
		{tea.KeyTab, shelltree.TreeID},
		{tea.KeyUp, shelltree.FilterID},
	} {
		key(tea.KeyPressMsg{Code: step.code})
		if got := app.rootHost.Focused(); got != step.want {
			t.Fatalf("key %d: focus=%q, want %q", step.code, got, step.want)
		}
	}
	key(tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift})
	if app.rootHost.Focused() != shelltree.TreeID {
		t.Fatal("Shift+Tab did not return to results")
	}
	key(tea.KeyPressMsg{Code: tea.KeyEnter})
	if app.EditorState.Tabs[filepath.Join(root, "notes.txt")] == nil {
		t.Fatal("returning to results did not open the first match")
	}
}

// A short click still opens the file; only movement starts a drag.
func TestTreeClickStillOpensFile(t *testing.T) {
	app, root := treeActionsApp(t)
	treeSelect(t, app, "notes.txt")
	if app.EditorState.Tabs[filepath.Join(root, "notes.txt")] == nil {
		t.Fatal("clicking a file did not open it")
	}
}

// Copy/paste into a folder and Duplicate copy with a free name; cut/paste
// moves. The source of a copy is unchanged.
func TestTreeClipboardCopyCutPasteAndDuplicate(t *testing.T) {
	app, root := treeActionsApp(t)
	treeSelect(t, app, "notes.txt")
	treeKey(t, app, tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	treeSelect(t, app, "target")
	treeKey(t, app, tea.KeyPressMsg{Code: 'v', Mod: tea.ModCtrl})
	requireFile(t, filepath.Join(root, "target", "notes.txt"), "notes")
	requireFile(t, filepath.Join(root, "notes.txt"), "notes")

	// Paste again: the name is taken, so it gets a copy name.
	treeKey(t, app, tea.KeyPressMsg{Code: 'v', Mod: tea.ModCtrl})
	requireFile(t, filepath.Join(root, "target", "notes copy.txt"), "notes")

	treeSelect(t, app, "manual")
	treeKey(t, app, tea.KeyPressMsg{Code: 'd', Mod: tea.ModCtrl})
	requireFile(t, filepath.Join(root, "manual copy", "guide.txt"), "guide")

	treeSelect(t, app, "src")
	treeKey(t, app, tea.KeyPressMsg{Code: 'x', Mod: tea.ModCtrl})
	treeSelect(t, app, "target")
	treeKey(t, app, tea.KeyPressMsg{Code: 'v', Mod: tea.ModCtrl})
	requireMissing(t, filepath.Join(root, "src"))
	requireFile(t, filepath.Join(root, "target", "src", "main.go"), "package main\n")
}

// Two files with one name can come from different folders. Both arrive.
func TestTreePasteOfOneNameFromTwoFolders(t *testing.T) {
	app, root := treeActionsApp(t)
	other := filepath.Join(root, "manual", "notes.txt")
	if err := os.WriteFile(other, []byte("manual"), 0o644); err != nil {
		t.Fatal(err)
	}
	app.treeGroupAction(shelltree.ActionCopy, []string{filepath.Join(root, "notes.txt"), other})
	treeSelect(t, app, "target")
	treeKey(t, app, tea.KeyPressMsg{Code: 'v', Mod: tea.ModCtrl})
	requireFile(t, filepath.Join(root, "target", "notes.txt"), "notes")
	requireFile(t, filepath.Join(root, "target", "notes copy.txt"), "manual")

	// Into the folder that they come from, they get new names too.
	app.treeGroupAction(shelltree.ActionCopy, []string{filepath.Join(root, "notes.txt"), filepath.Join(root, "manual")})
	runAppCommand(t, app, app.pasteTreeEntry(root))
	requireFile(t, filepath.Join(root, "notes copy.txt"), "notes")
	requireFile(t, filepath.Join(root, "manual copy", "guide.txt"), "guide")
	if app.pasteTreeEntry(filepath.Join(root, "manual")) != nil {
		t.Error("a folder was copied into itself")
	}
}

// Every file action is in the tree context menu with its key.
func TestTreeContextMenuOffersFileActions(t *testing.T) {
	app, _ := treeActionsApp(t)
	x, y := editorTreePoint(t, app, "notes.txt")
	app.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseRight})
	if app.LastContextMenu == nil {
		t.Fatal("tree right-click did not open its menu")
	}
	for label, detail := range map[string]string{"Cut": "Ctrl+X", "Copy": "Ctrl+C", "Duplicate": "Ctrl+D", "Rename": "F2", "Delete": "Delete"} {
		item := menuItem(t, app.LastContextMenu, label)
		if item.Disabled || item.Action == nil || item.Submenu != nil || item.Detail != detail {
			t.Fatalf("%s: disabled=%v detail=%q", label, item.Disabled, item.Detail)
		}
	}
	if item := menuItem(t, app.LastContextMenu, "Paste"); !item.Disabled {
		t.Fatal("Paste is offered with nothing cut or copied")
	}
	for _, label := range []string{"Open", "Copy path", "Copy relative path", desktopRevealLabel()} {
		if item := menuItem(t, app.LastContextMenu, label); item.Disabled || item.Action == nil || item.Submenu != nil {
			t.Errorf("%s is not a direct action", label)
		}
	}
	for _, label := range []string{"Open in", "Language", "New beside this file"} {
		if item := menuItem(t, app.LastContextMenu, label); item.Submenu == nil || item.Action != nil {
			t.Errorf("%s is not a submenu", label)
		}
	}
	for _, label := range []string{"Open to the side", "Open in window", "Expand folder", "Focus search", "Refresh", "Collapse folders"} {
		if _, ok := contextMenuItem(app.LastContextMenu, label); ok {
			t.Errorf("file menu should not show %s at the top level", label)
		}
	}
}

func TestTreeContextActionsFollowTheClickedFile(t *testing.T) {
	for _, size := range [][2]int{{160, 40}, {80, 24}} {
		t.Run(fmt.Sprint(size[0]), func(t *testing.T) {
			app, root := treeActionsApp(t)
			_, _ = app.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			openEditorTabs(t, app, "main.go")
			active := app.Win.ActiveTab().ID
			name, relative := "notes.txt", "notes.txt"
			pointer := size[0] == 80
			if pointer {
				// Search can show a descendant whose folder has never been opened.
				name, relative = "guide.txt", "manual/guide.txt"
				if app.Tree.Model.NodeByPath(filepath.Join(root, filepath.FromSlash(relative))) != nil {
					t.Fatal("search fixture already has the file in the main tree")
				}
				cmd := app.beginTreePathSearch("txt")
				if cmd == nil {
					t.Fatal("path search did not start")
				}
				runAppCommand(t, app, cmd)
			}
			path := filepath.Join(root, filepath.FromSlash(relative))
			rightClick := func(name string) {
				x, y := editorTreePoint(t, app, name)
				_, cmd := app.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseRight})
				runAppCommand(t, app, cmd)
				_ = app.View()
			}
			messages := make(chan tea.Msg, 8)
			defer installDetachedMessageSinkForTest(app, func(msg tea.Msg) { messages <- msg })()
			await := func(match func(tea.Msg) bool) {
				t.Helper()
				deadline := time.NewTimer(5 * time.Second)
				defer deadline.Stop()
				for {
					select {
					case msg := <-messages:
						_, cmd := app.Update(msg)
						runAppCommand(t, app, cmd)
						if match(msg) {
							return
						}
					case <-deadline.C:
						t.Fatal("the requested file action did not finish")
					}
				}
			}
			saved := func(msg tea.Msg) bool { _, ok := msg.(fileLanguageSavedMsg); return ok }
			if pointer {
				rightClick("manual")
				menuItem(t, app.LastContextMenu, "New file")
				paneChooseMenu(t, app, "Collapse folder", true)
				rightClick("manual")
				paneChooseMenu(t, app, "Expand folder", true)
			}
			rightClick(name)
			paneRequireMenuBounds(t, app)
			paneChooseMenu(t, app, "Language", pointer)
			if child, _, _ := app.contextMenuLevel(1); paneMenuLabel(child) != "Automatic" {
				t.Fatal("unopened file does not start on Automatic")
			}
			for _, r := range ".py" {
				paneJourneyKey(app, r, 0)
			}
			paneJourneyKey(app, tea.KeyEnter, 0)
			await(saved)
			if app.Win.ActiveTab().ID != active || app.EditorState.Tabs[path] != nil || app.EditorState.Editor.LanguageName() != "Go" {
				t.Fatal("the language action opened the clicked file or changed the active editor")
			}
			if got := app.ws.LoadAppSettings().Editor.FileLanguages[setting.FileLanguageKey(path)]; got != "python" {
				t.Fatalf("saved language for clicked file = %q", got)
			}
			rightClick(name)
			if got := menuItem(t, app.LastContextMenu, "Language").Detail; got != "Python" {
				t.Fatalf("remembered language shown as %q", got)
			}
			paneChooseMenu(t, app, "Language", pointer)
			child, _, _ := app.contextMenuLevel(1)
			if paneMenuLabel(child) != "Python" || !menuItem(t, child, "Python").Checked {
				t.Fatal("remembered choice is not checked and selected")
			}
			paneJourneyKey(app, tea.KeyEscape, 0)
			if !levelWindowOpen(app, 0) || levelWindowOpen(app, 1) {
				t.Fatal("Escape should return to the file menu")
			}
			nextWrite := recordingClipboard(t, app)
			for label, want := range map[string]string{"Copy path": path, "Copy relative path": relative} {
				paneChooseMenu(t, app, label, pointer)
				if got := nextWrite(); got != want {
					t.Fatalf("%s copied %q, want %q", label, got, want)
				}
				rightClick(name)
			}
			paneChooseMenu(t, app, "Open in", pointer)
			originalGroup := app.Win.ActiveGroup()
			paneChooseMenuLevel(t, app, 1, "Open to the side", pointer)
			await(func(msg tea.Msg) bool { _, ok := msg.(paneFilesOpenedMsg); return ok })
			ed := app.EditorState.Editor
			if ed == nil || !ed.IsOpen() {
				t.Fatal("the side pane did not mount an editor")
			}
			if app.Win.ActiveGroup() == originalGroup || ed.FilePath() != path || ed.LanguageName() != "Python" {
				t.Fatalf("side pane: original=%v path=%q language=%q", app.Win.ActiveGroup() == originalGroup, ed.FilePath(), ed.LanguageName())
			}
			rightClick(name)
			paneChooseMenu(t, app, "Language", pointer)
			paneChooseMenuLevel(t, app, 1, "Automatic", pointer)
			await(saved)
			if _, ok := app.ws.LoadAppSettings().Editor.FileLanguages[setting.FileLanguageKey(path)]; ok || app.EditorState.Editor.LanguageName() != "Plain text" {
				t.Fatal("Automatic did not clear the choice in the open editor")
			}
		})
	}
}

func TestTreeContextMenuDistinguishesFolderImageAndPanel(t *testing.T) {
	app, root := treeActionsApp(t)
	if err := os.WriteFile(filepath.Join(root, "image.png"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	runAppCommand(t, app, app.Tree.Model.RefreshFromDisk())
	open := func(x, y int) {
		_, cmd := app.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseRight})
		runAppCommand(t, app, cmd)
		_ = app.View()
		if app.LastContextMenu == nil {
			t.Fatal("missing Files context menu")
		}
	}
	absent := func(labels ...string) {
		t.Helper()
		for _, label := range labels {
			if _, ok := contextMenuItem(app.LastContextMenu, label); ok {
				t.Errorf("%q should not be in the %s menu", label, app.LastContextMenu.Title)
			}
		}
	}
	open(editorTreePoint(t, app, "target"))
	absent("Open", "Open in", "Language", "Refresh")
	menuItem(t, app.LastContextMenu, "New file")
	paneChooseMenu(t, app, "Expand folder", false)
	editorTreePoint(t, app, "inner.txt")
	open(editorTreePoint(t, app, "target"))
	paneChooseMenu(t, app, "Collapse folder", false)

	open(editorTreePoint(t, app, "image.png"))
	menuItem(t, app.LastContextMenu, "Open in")
	absent("Language", "Expand folder", "Refresh")
	app.closeContextMenu()

	r, ok := app.rootHost.ScreenRect(shelltree.ScreenID)
	if !ok {
		t.Fatal("Files panel is not mounted")
	}
	open(r.X+1, r.Y)
	absent("Open", "Open in", "Language", "Copy path", "Rename", "Delete")
	for _, label := range []string{"New file", "New folder", "Refresh", "Collapse folders"} {
		menuItem(t, app.LastContextMenu, label)
	}
	paneChooseMenu(t, app, "Hide hidden files", false)
	if app.Tree.Model.ShowHidden() {
		t.Fatal("the panel action did not hide hidden files")
	}
	open(r.X+1, r.Y)
	menuItem(t, app.LastContextMenu, "Show hidden files")
}

func TestValidMoveTargetKeepsFoldersOutOfThemselves(t *testing.T) {
	root := string(filepath.Separator) + "w"
	cases := []struct {
		source, dir string
		want        bool
	}{
		{filepath.Join(root, "a.txt"), filepath.Join(root, "b"), true},
		{filepath.Join(root, "a.txt"), root, false},
		{filepath.Join(root, "src"), filepath.Join(root, "src"), false},
		{filepath.Join(root, "src"), filepath.Join(root, "src", "nested"), false},
		{filepath.Join(root, "src"), filepath.Join(root, "srcx"), true},
	}
	for _, c := range cases {
		if got := shelltree.ValidMoveTarget(c.source, c.dir); got != c.want {
			t.Fatalf("ValidMoveTarget(%s, %s) = %v", c.source, c.dir, got)
		}
	}
}

func TestTreeFileClipboardUsesDesktopAndKeepsDestination(t *testing.T) {
	app, root := treeActionsApp(t)
	var paths []string
	var seq uint32
	t.Cleanup(installAsyncClipboardBackendForTest(app, clipboardAsyncBackend{
		writeFiles: func(names []string) (uint32, error) { paths = slices.Clone(names); seq++; return seq, nil },
		readFiles:  func() ([]string, uint32, error) { return slices.Clone(paths), seq, nil },
	}))
	treeSelect(t, app, "notes.txt")
	treeKey(t, app, tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	if !slices.Equal(paths, []string{filepath.Join(root, "notes.txt")}) {
		t.Fatalf("desktop got %v", paths)
	}
	treeSelect(t, app, "target")
	treeKey(t, app, tea.KeyPressMsg{Code: 'v', Mod: tea.ModCtrl})
	requireFile(t, filepath.Join(root, "target", "notes.txt"), "notes")
}

func TestConnectedFileClipboardPasteIntoTree(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "target"), 0700); err != nil {
		t.Fatal(err)
	}
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, "http://127.0.0.1:9"), root)
	app := shell.app
	app.Update(tea.WindowSizeMsg{Width: 120, Height: 34})
	runAppCommand(t, app, app.beginClientFileTreeLoad())
	app.setActivity(activityFiles, true)
	_ = frameText(app)
	external := filepath.Join(t.TempDir(), "Résumé 1.txt")
	if err := os.WriteFile(external, []byte("external"), 0600); err != nil {
		t.Fatal(err)
	}
	paths := []string{external}
	t.Cleanup(installAsyncClipboardBackendForTest(app, clipboardAsyncBackend{
		writeFiles: func([]string) (uint32, error) { t.Error("unexpected write"); return 0, nil },
		readFiles:  func() ([]string, uint32, error) { return slices.Clone(paths), 18, nil },
	}))
	treeSelect(t, app, "target")
	app.setFocusTree()
	_, cmd := app.Update(tea.PasteMsg{})
	runAppCommand(t, app, cmd)
	d := app.viewer.drop
	if d == nil || d.directory != filepath.Join(root, "target") || !slices.Equal(d.paths, paths) {
		t.Fatalf("missing desktop review: %v, focus=%v, target=%s: %s", d, app.rootHost.Focused(), root, frameText(app))
	}
	dest := filepath.Join(d.directory, filepath.Base(external))
	requireMissing(t, dest)
	action := dropCopy
	if d.remote {
		action = dropUpload
	}
	chooseDropAction(t, app, action)
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return app.viewer.drop == nil })
	requireFile(t, dest, "external")
	requireFile(t, external, "external")
	requireMissing(t, filepath.Join(root, "target", "notes copy.txt"))
}

func TestTreeFileClipboardRejectsLateAndSSHReads(t *testing.T) {
	app, root := treeActionsApp(t)
	reads := 0
	t.Cleanup(installAsyncClipboardBackendForTest(app, clipboardAsyncBackend{
		writeFiles: func([]string) (uint32, error) { t.Error("unexpected write"); return 0, nil },
		readFiles:  func() ([]string, uint32, error) { reads++; return []string{filepath.Join(root, "notes.txt")}, 1, nil },
	}))
	app.viewer.ssh = true
	if app.pasteTreeEntry(root) != nil {
		t.Fatal("SSH accessed the server clipboard")
	}
	app.viewer.ssh = false
	cmd := app.pasteTreeEntry(root)
	if cmd == nil {
		t.Fatal("desktop paste disabled")
	}
	app.workspaces.switchGen.Add(1)
	runAppCommand(t, app, cmd)
	if reads != 1 || app.viewer.drop != nil {
		t.Fatal("stale clipboard result reached another workspace")
	}
}

func TestDesktopCopyOfSameFileCannotReuseCut(t *testing.T) {
	app, root := treeActionsApp(t)
	source := filepath.Join(root, "notes.txt")
	app.tree.clip = &treeClipboard{owner: app.ws, path: source, cut: true, sequence: 7}
	t.Cleanup(installAsyncClipboardBackendForTest(app, clipboardAsyncBackend{
		writeFiles: func([]string) (uint32, error) { t.Error("unexpected write"); return 0, nil },
		readFiles:  func() ([]string, uint32, error) { return []string{source}, 8, nil },
	}))
	runAppCommand(t, app, app.pasteTreeEntry(filepath.Join(root, "target")))
	requireFile(t, source, "notes")
	requireMissing(t, filepath.Join(root, "target", "notes.txt"))
	if app.tree.clip != nil {
		t.Fatal("a new desktop selection kept the old cut")
	}
}
