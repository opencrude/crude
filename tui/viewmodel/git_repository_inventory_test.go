package viewmodel

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
)

func TestGitRepositoryInventoryRefreshKeepsMountedSelection(t *testing.T) {
	root := t.TempDir()
	initRepo := func(name string) string {
		t.Helper()
		path := filepath.Join(root, name)
		if err := os.Mkdir(path, 0o755); err != nil {
			t.Fatal(err)
		}
		syncGit(t, path, "init")
		return path
	}
	initRepo("middle")
	last := initRepo("z-last")
	app := gitSyncApp(t, root)
	app.Update(app.openGitRepositories()())
	menu := app.LastContextMenu
	fw := app.overlayHost.Window(ui.OverlayContextMenu)
	if menu == nil || fw == nil {
		t.Fatal("Repository menu did not open")
	}
	app.handleContextMenuKey(tea.KeyPressMsg{Code: tea.KeyDown})
	assertGitRepositorySelection(t, app, "z-last")
	owner, selection := app.workspaceSwitchGen.Load(), app.gitRepositoryGen
	initialRoot := app.gitPanel.Snapshot().RepositoryRoot

	initRepo("a-new")
	now := time.Now()
	app.requestGitRepositoryRefresh(now)
	app.requestGitRepositoryRefresh(now.Add(100 * time.Millisecond))
	if cmd := app.tickGitRepositoryRefresh(now.Add(gitRepositoryRefreshIdle)); cmd != nil {
		t.Fatal("Inventory scan did not coalesce the burst")
	}
	cmd := app.tickGitRepositoryRefresh(now.Add(100*time.Millisecond + gitRepositoryRefreshIdle))
	if cmd == nil {
		t.Fatal("Topology change did not schedule an inventory scan")
	}
	app.requestGitRepositoryRefresh(now.Add(time.Second))
	if cmd := app.tickGitRepositoryRefresh(now.Add(2 * time.Second)); cmd != nil {
		t.Fatal("Inventory scan was queued behind itself")
	}
	app.Update(cmd())
	findGitRefMenuItem(t, app, "a-new")
	assertGitRepositorySelection(t, app, "z-last")
	if app.LastContextMenu != menu || app.overlayHost.Window(ui.OverlayContextMenu) != fw || app.windowManager.Focused() != fw {
		t.Fatal("Inventory refresh replaced the menu or its focus scope")
	}
	if app.workspaceSwitchGen.Load() != owner || app.gitRepositoryGen != selection || app.gitPanel.Snapshot().RepositoryRoot != initialRoot {
		t.Fatal("Refreshing inventory changed operation ownership or selected repository")
	}

	if err := os.Rename(last, filepath.Join(root, "moved")); err != nil {
		t.Fatal(err)
	}
	cmd = app.tickGitRepositoryRefresh(now.Add(2 * time.Second))
	if cmd == nil {
		t.Fatal("Invalidation during an in-flight read was lost")
	}
	app.Update(cmd())
	findGitRefMenuItem(t, app, "moved")
	assertGitRepositorySelection(t, app, "Cancel")
	for _, section := range app.LastContextMenu.Sections {
		for _, item := range section.Items {
			if item.Label == "z-last" {
				t.Fatal("Menu retained a worktree at the previous path")
			}
		}
	}
}

func TestGitRepositoryInventoryRefreshFencesOldMenuAndWorkspace(t *testing.T) {
	root := t.TempDir()
	syncGit(t, root, "init")
	app := gitSyncApp(t, root)
	app.Update(app.openGitRepositories()())
	now := time.Now().Add(gitRepositoryRefreshFallback + time.Second)
	cmd := app.tickGitRepositoryRefresh(now)
	if cmd == nil {
		t.Fatal("Visible menu did not schedule fallback reconciliation")
	}
	old := cmd().(gitRepositoryRefreshMsg)
	app.closeContextMenu()
	if cmd := app.tickGitRepositoryRefresh(now); cmd != nil {
		t.Fatal("Closed menu started an inventory scan")
	}
	app.Update(app.openGitRepositories()())
	menu := app.LastContextMenu
	old.result.roots = []string{filepath.Join(root, "stale")}
	app.Update(old)
	if app.LastContextMenu != menu {
		t.Fatal("Old scan replaced the reopened menu")
	}
	assertGitRepositorySelection(t, app, ".")
	cmd = app.tickGitRepositoryRefresh(now)
	if cmd == nil {
		t.Fatal("Reopened menu did not schedule fallback reconciliation")
	}
	result := cmd().(gitRepositoryRefreshMsg)
	result.result.err = errors.New("inventory read failed")
	app.Update(result)
	assertGitRepositorySelection(t, app, ".")
	cmd = app.tickGitRepositoryRefresh(now)
	if cmd == nil {
		t.Fatal("Failed inventory read did not release its slot")
	}
	result = cmd().(gitRepositoryRefreshMsg)
	result.result.roots = []string{filepath.Join(root, "stale")}
	app.workspaceSwitchGen.Add(1)
	app.Update(result)
	assertGitRepositorySelection(t, app, ".")
}

func assertGitRepositorySelection(t *testing.T, app *App, label string) {
	t.Helper()
	fw := app.overlayHost.Window(ui.OverlayContextMenu)
	if fw == nil {
		t.Fatal("Repository menu is not mounted")
	}
	item, ok := ui.ContextMenuList(fw.Content.(*ui.ComponentWidget)).Selected()
	if !ok || item.Label != label {
		t.Fatalf("Repository selection = %q, want %q", item.Label, label)
	}
}
