package viewmodel

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/gitpanel"
	"crude/tui/screens/termdock"
	"crude/tui/ui"
)

func openRepoActionsForTest(t *testing.T, app *App) {
	t.Helper()
	if !app.gitPanelOpen() {
		app.toggleWorkspacePanel(termdock.PanelGit)
	}
	app.git.panel.SetMode(gitpanel.ModeRepositories)
	if cmd := app.tickGitRepositoryCatalog(time.Now()); cmd != nil {
		app.Update(cmd())
	}
	app.openGitRepositories()
}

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
	app.toggleWorkspacePanel(termdock.PanelGit)
	app.git.panel.SetMode(gitpanel.ModeRepositories)
	app.paintShellFrame()
	app.Update(app.tickGitRepositoryCatalog(time.Now())())
	app.paintShellFrame()
	list := repositoryList(t, app)
	app.rootHandleFocus(gitpanel.RepositoryListID, tea.KeyPressMsg{Code: tea.KeyDown})
	assertGitRepositorySelection(t, app, "z-last")
	owner, selection := app.workspaces.switchGen.Load(), app.git.repositoryGen
	initialRoot := app.git.panel.Snapshot().RepositoryRoot

	initRepo("a-new")
	now := time.Now()
	app.requestGitRepositoryRefresh(now)
	app.requestGitRepositoryRefresh(now.Add(100 * time.Millisecond))
	if cmd := app.tickGitRepositoryCatalog(now.Add(gitRepositoryRefreshIdle)); cmd != nil {
		t.Fatal("Inventory scan did not coalesce the burst")
	}
	cmd := app.tickGitRepositoryCatalog(now.Add(100*time.Millisecond + gitRepositoryRefreshIdle))
	if cmd == nil {
		t.Fatal("Topology change did not schedule an inventory scan")
	}
	app.requestGitRepositoryRefresh(now.Add(time.Second))
	if cmd := app.tickGitRepositoryCatalog(now.Add(2 * time.Second)); cmd != nil {
		t.Fatal("Inventory scan was queued behind itself")
	}
	app.Update(cmd())
	if len(list.Items()) != 3 {
		t.Fatal("Added repository missing")
	}
	assertGitRepositorySelection(t, app, "z-last")
	if list != repositoryList(t, app) || app.rootHost.Focused() != gitpanel.RepositoryListID {
		t.Fatal("Inventory refresh replaced the menu or its focus scope")
	}
	if app.workspaces.switchGen.Load() != owner || app.git.repositoryGen != selection || app.git.panel.Snapshot().RepositoryRoot != initialRoot {
		t.Fatal("Refreshing inventory changed operation ownership or selected repository")
	}

	if err := os.Rename(last, filepath.Join(root, "moved")); err != nil {
		t.Fatal(err)
	}
	cmd = app.tickGitRepositoryCatalog(now.Add(2 * time.Second))
	if cmd == nil {
		t.Fatal("Invalidation during an in-flight read was lost")
	}
	app.Update(cmd())
	if _, ok := list.Selected(); ok {
		t.Fatal("Removed worktree selection was redirected")
	}
	for _, item := range list.Items() {
		if item.ID == last {
			t.Fatal("Removed worktree still visible")
		}
	}
}

func TestGitRepositoryInventoryRefreshFencesOldMenuAndWorkspace(t *testing.T) {
	root := t.TempDir()
	syncGit(t, root, "init")
	app := gitSyncApp(t, root)
	app.toggleWorkspacePanel(termdock.PanelGit)
	app.git.panel.SetMode(gitpanel.ModeRepositories)
	app.paintShellFrame()
	app.Update(app.tickGitRepositoryCatalog(time.Now())())
	now := time.Now().Add(gitRepositoryRefreshFallback + time.Second)
	cmd := app.tickGitRepositoryCatalog(now)
	if cmd == nil {
		t.Fatal("Visible menu did not schedule fallback reconciliation")
	}
	old := cmd().(gitRepositoryCatalogMsg)
	app.toggleWorkspacePanel(termdock.PanelGit)
	if cmd := app.tickGitRepositoryCatalog(now); cmd != nil {
		t.Fatal("Closed menu started an inventory scan")
	}
	app.toggleWorkspacePanel(termdock.PanelGit)
	app.Update(app.tickGitRepositoryCatalog(time.Now())())
	list := repositoryList(t, app)
	old.rows = []gitrepo.RepositorySummary{{Root: filepath.Join(root, "stale")}}
	app.Update(old)
	if repositoryList(t, app) != list {
		t.Fatal("Old scan replaced the reopened menu")
	}
	assertGitRepositorySelection(t, app, filepath.Base(root))
	cmd = app.tickGitRepositoryCatalog(now)
	if cmd == nil {
		t.Fatal("Reopened menu did not schedule fallback reconciliation")
	}
	result := cmd().(gitRepositoryCatalogMsg)
	result.err = errors.New("inventory read failed")
	app.Update(result)
	assertGitRepositorySelection(t, app, filepath.Base(root))
	cmd = app.tickGitRepositoryCatalog(now)
	if cmd == nil {
		t.Fatal("Failed inventory read did not release its slot")
	}
	result = cmd().(gitRepositoryCatalogMsg)
	result.rows = []gitrepo.RepositorySummary{{Root: filepath.Join(root, "stale")}}
	app.workspaces.switchGen.Add(1)
	app.Update(result)
	assertGitRepositorySelection(t, app, filepath.Base(root))
}

func repositoryList(t *testing.T, app *App) *ui.List {
	t.Helper()
	app.paintShellFrame()
	list, ok := app.rootHost.Component(gitpanel.RepositoryListID).(*ui.List)
	if !ok {
		t.Fatal("Repository panel not mounted")
	}
	return list
}
func assertGitRepositorySelection(t *testing.T, app *App, label string) {
	t.Helper()
	item, ok := repositoryList(t, app).Selected()
	if !ok || item.Label != label {
		t.Fatalf("selected %q, want %q", item.Label, label)
	}
}

// Only the selected row needs a checkout. All other rows are inventory data,
// as they are when the core returns thousands of submodule paths over RPC.
func TestFindAndSwitchRepositoryAmongTwoThousand(t *testing.T) {
	root := gitGroupFixtureRepo(t, t.TempDir(), "super")
	source := gitGroupFixtureRepo(t, t.TempDir(), "source")
	syncGit(t, root, "-c", "protocol.file.allow=always", "submodule", "add", source, "group-1999/library")
	syncGit(t, root, "commit", "-am", "Add module")
	module := filepath.Join(root, "group-1999", "library")
	syncGit(t, module, "branch", "feature")
	app := gitSyncApp(t, root)
	app.toggleWorkspacePanel(termdock.PanelGit)
	app.git.panel.SetMode(gitpanel.ModeRepositories)
	app.paintShellFrame()
	msg := app.tickGitRepositoryCatalog(time.Now())().(gitRepositoryCatalogMsg)
	if msg.err != nil || len(msg.rows) != 2 || msg.rows[1].Root != module {
		t.Fatalf("submodule discovery: %+v", msg)
	}
	msg.rows = msg.rows[:1]
	for i := range 2000 {
		path := fmt.Sprintf("group-%04d/library", i)
		msg.rows = append(msg.rows, gitrepo.RepositorySummary{Root: filepath.Join(root, filepath.FromSlash(path)), Name: "library", Path: path})
	}
	replies := make(chan tea.Msg, 8)
	t.Cleanup(installDetachedMessageSinkForTest(app, func(msg tea.Msg) { replies <- msg }))
	receive := func() {
		t.Helper()
		select {
		case msg := <-replies:
			app.Update(msg)
		case <-time.After(8 * time.Second):
			t.Fatal("Git action did not finish")
		}
	}
	app.Update(msg)
	app.paintShellFrame()
	app.rootHandleFocus(gitpanel.RepositoryFilterID, tea.PasteMsg{Content: "1999"})
	assertGitRepositorySelection(t, app, "library")
	result := app.rootHandleFocus(gitpanel.RepositoryFilterID, tea.KeyPressMsg{Code: tea.KeyEnter})
	if result.Action == nil {
		t.Fatal("Filter Enter has no target")
	}
	cmd, _ := app.handleGitPanelAction(*result.Action)
	pumpGit(t, app, cmd)
	if got := app.git.panel.Snapshot().RepositoryRoot; got != module {
		t.Fatalf("selected %q, want %q", got, module)
	}
	if app.git.panel.Mode() != gitpanel.ModeChanges || app.rootHost.Focused() != gitpanel.ListID {
		t.Fatalf("opening the submodule shows %s with focus on %s, want its changes", app.git.panel.Mode(), app.rootHost.Focused())
	}

	choose := func(label string) {
		t.Helper()
		item := findGitRefMenuItem(t, app, label)
		app.closeContextMenu()
		item.Action()
	}
	app.openGitRepositories()
	choose("Manage branches…")
	app.Update(tea.PasteMsg{Content: "feature"})
	app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	choose("Switch to this branch…")
	choose("Switch branch")
	receive()
	if branch := gitGroupFixtureSnapshot(t, module).Branch; branch != "feature" {
		t.Fatalf("module branch = %q", branch)
	}
	if branch := gitGroupFixtureSnapshot(t, root).Branch; branch != "main" {
		t.Fatalf("superproject branch = %q", branch)
	}
}
