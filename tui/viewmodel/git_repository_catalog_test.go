package viewmodel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/gitpanel"
	"crude/tui/screens/termdock"
	"crude/tui/ui"
)

func TestChangesAfterDiscoveryOnRepositoriesTab(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := gitGroupFixtureRepo(t, base, "parent")
	if err := os.WriteFile(filepath.Join(root, "parent.txt"), []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	app := gitSyncApp(t, root)
	app.toggleWorkspacePanel(termdock.PanelGit)
	tab := func(mode gitpanel.Mode) {
		t.Helper()
		result := app.git.panel.HandleAction(ui.EventContext{}, ui.Action{ID: "tabs.activate", Payload: string(mode)})
		if result.Action == nil {
			t.Fatalf("no action for %s", mode)
		}
		cmd, handled := app.handleGitPanelAction(*result.Action)
		if !handled {
			t.Fatalf("could not open %s", mode)
		}
		runAppCommand(t, app, cmd)
		app.paintShellFrame()
	}
	tab(gitpanel.ModeRepositories)
	child := gitGroupFixtureRepo(t, root, "child")
	if err := os.WriteFile(filepath.Join(child, "child.txt"), []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	runAppCommand(t, app, app.tickGitRepositoryCatalog(time.Now()))
	app.paintShellFrame()
	runAppCommand(t, app, app.tickGitRepositoryStates(time.Now()))
	tab(gitpanel.ModeChanges)
	paint := bufferPlain(app.mainSurf.Buffer())
	if !app.git.panel.AllRepositoryChanges() || !strings.Contains(paint, "parent.txt") || !strings.Contains(paint, "child.txt") || strings.Contains(paint, "Every repository is clean") {
		t.Fatalf("Changes did not show both worktrees after discovery:\n%s", paint)
	}
}

func TestGitRepositoryCatalogShowsAndSelectsNestedWorktrees(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	api := filepath.Join(root, "services", "api")
	web := filepath.Join(root, "apps", "api")
	for _, repo := range []string{api, web} {
		if err := os.MkdirAll(repo, 0o755); err != nil {
			t.Fatal(err)
		}
		syncGit(t, repo, "init", "-b", "main")
	}
	syncGit(t, web, "symbolic-ref", "HEAD", "refs/heads/web-topic")
	app := gitSyncApp(t, root)
	app.width, app.height = 160, 44
	app.toggleWorkspacePanel(termdock.PanelGit)
	app.git.panel.SetSnapshot(gitrepo.Snapshot{}) // the folder itself is not a repository
	scan := app.tickGitRepositoryCatalog(time.Now())
	if scan == nil {
		t.Fatal("visible Git panel did not request its catalog")
	}
	app.Update(scan())
	// A folder of repositories opens Changes for all of them, so nobody has
	// to pick a repository first. The Repositories tab lists each one.
	if app.git.panel.Mode() != gitpanel.ModeChanges || !app.git.panel.AllRepositoryChanges() {
		t.Fatalf("a folder of repositories opened on %s (all=%v), want Changes of every repository", app.git.panel.Mode(), app.git.panel.AllRepositoryChanges())
	}
	app.git.panel.SetMode(gitpanel.ModeRepositories)
	app.paintShellFrame()
	paint := bufferPlain(app.mainSurf.Buffer())
	for _, want := range []string{"Repositories 2", "services/api", "apps/api", "web-topic", "2 repositories"} {
		if !strings.Contains(paint, want) {
			t.Fatalf("panel does not show %q:\n%s", want, paint)
		}
	}
	if app.LastContextMenu != nil || app.git.panel.Snapshot().RepositoryRoot != "" {
		t.Fatal("catalog opened a menu or chose a repository without input")
	}
	cmd, handled := app.handleGitPanelAction(ui.Action{ID: gitpanel.ActionSelectRepository, Payload: web})
	if !handled || cmd == nil {
		t.Fatal("row activation did not dispatch a repository selection")
	}
	pumpGit(t, app, app.applyGitRepositorySelection(cmd().(gitRepositorySelectedMsg)))
	if got := app.git.panel.Snapshot().RepositoryRoot; got != web {
		t.Fatalf("same-name row selected %q, want %q", got, web)
	}
	if app.git.panel.Mode() != gitpanel.ModeChanges || app.git.panel.AllRepositoryChanges() {
		t.Fatalf("opening a repository shows %s (all=%v), want its own changes", app.git.panel.Mode(), app.git.panel.AllRepositoryChanges())
	}
	// Only the Git panel follows the choice: the workspace keeps its root.
	if app.ws.RootPath() != root {
		t.Fatalf("workspace root moved to %q", app.ws.RootPath())
	}
	app.git.panel.SetMode(gitpanel.ModeRepositories)

	scan = app.tickGitRepositoryCatalog(time.Now().Add(2 * gitRepositoryRefreshFallback))
	if scan == nil {
		t.Fatal("visible catalog did not schedule reconciliation")
	}
	late := scan()
	app.toggleGitPanel()
	app.git.resetRepositoryCatalog()
	app.Update(late)
	if len(app.git.repositoryCatalog.rows) != 0 || app.tickGitRepositoryCatalog(time.Now()) != nil {
		t.Fatal("a hidden panel accepted or started a catalog read")
	}
}

func TestConnectedGitRepositoryCatalogReadsCoreCatalog(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(root, "packages", "web")
	if err := os.MkdirAll(child, 0o755); err != nil {
		t.Fatal(err)
	}
	syncGit(t, child, "init", "-b", "web-topic")
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, ""), root)
	app := shell.app
	app.Update(tea.WindowSizeMsg{Width: 80, Height: 26})
	app.toggleWorkspacePanel(termdock.PanelGit)
	runAppCommand(t, app, app.tickGitRepositoryCatalog(time.Now()))
	rows := app.git.repositoryCatalog.rows
	if len(rows) != 1 || rows[0].Root != child || rows[0].Branch != "web-topic" || rows[0].Path != "packages/web" {
		t.Fatalf("connected repository catalog = %+v", rows)
	}
	runAppCommand(t, app, app.selectGitRepositoryRow(child, gitpanel.ModeChanges))
	if got := app.git.panel.Snapshot().RepositoryRoot; got != child {
		t.Fatalf("selected %q; want %q", got, child)
	}
}

func TestGitRepositoryCatalogLeavesRoomForPhoneActions(t *testing.T) {
	app := gitSyncApp(t, t.TempDir())
	app.Update(tea.WindowSizeMsg{Width: 50, Height: 22})
	app.Tree.Visible = true
	width := app.Tree.Width
	app.toggleWorkspacePanel(termdock.PanelGit)
	app.paintShellFrame()
	if app.git.panel.Bounds().W < 30 || app.Tree.Width != width {
		t.Fatalf("phone Git width=%d tree width=%d, want at least 30 and saved width %d", app.git.panel.Bounds().W, app.Tree.Width, width)
	}
}

func TestGitRepositoryForFileIsTheDeepestWorktree(t *testing.T) {
	root := filepath.Join(t.TempDir(), "sites")
	shop := filepath.Join(root, "shop")
	nested := filepath.Join(shop, "vendor", "kit")
	rows := []gitrepo.RepositorySummary{{Root: shop}, {Root: nested}, {Root: filepath.Join(root, "shop-admin")}}
	for path, want := range map[string]string{
		filepath.Join(shop, "index.html"):               shop,
		filepath.Join(nested, "kit.js"):                 nested,
		filepath.Join(root, "shop-admin", "a.html"):     filepath.Join(root, "shop-admin"),
		filepath.Join(root, "shop-admin-old", "a.html"): "",
		filepath.Join(root, "notes.txt"):                "",
	} {
		if got := gitRepositoryForFile(rows, path); got != want {
			t.Fatalf("repository for %s = %q, want %q", path, got, want)
		}
	}
}

// A folder that holds one repository opens it on Changes; a folder with
// several shows grouped Changes without selecting one.
func TestGitPanelOpensTheOnlyRepositoryOfAFolder(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	site := filepath.Join(root, "site")
	if err := os.MkdirAll(site, 0o755); err != nil {
		t.Fatal(err)
	}
	syncGit(t, site, "init", "-b", "main")
	app := gitSyncApp(t, root)
	app.toggleWorkspacePanel(termdock.PanelGit)
	app.git.panel.SetSnapshot(gitrepo.Snapshot{})
	app.Update(app.tickGitRepositoryCatalog(time.Now())())
	if app.git.panel.Mode() != gitpanel.ModeChanges {
		t.Fatalf("a folder with one repository opened on %s", app.git.panel.Mode())
	}
	open := app.tickGitRepositoryCatalog(time.Now())
	if open == nil {
		t.Fatal("the only repository was not opened")
	}
	pumpGit(t, app, app.applyGitRepositorySelection(open().(gitRepositorySelectedMsg)))
	if got := app.git.panel.Snapshot().RepositoryRoot; got != site || app.git.panel.Mode() != gitpanel.ModeChanges {
		t.Fatalf("opened %q on %s, want %q on Changes", got, app.git.panel.Mode(), site)
	}
	if app.tickGitRepositoryCatalog(time.Now()) != nil && app.git.panel.Snapshot().RepositoryRoot != site {
		t.Fatal("a later tick replaced the opened repository")
	}
}
