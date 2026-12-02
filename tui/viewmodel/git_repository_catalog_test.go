package viewmodel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/gitpanel"
	"crude/tui/screens/termdock"
	"crude/tui/ui"
	"crude/workspace"
)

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
	app.gitPanel.SetSnapshot(workspace.GitSnapshot{}) // the folder itself is not a repository
	scan := app.tickGitRepositoryCatalog(time.Now())
	if scan == nil {
		t.Fatal("visible Git panel did not request its catalog")
	}
	app.Update(scan())
	app.paintShellFrame()
	paint := bufferPlain(app.mainSurf.Buffer())
	if app.gitPanel.Mode() != gitpanel.ModeRepositories {
		t.Fatalf("a folder of repositories opened on %s, want Repositories", app.gitPanel.Mode())
	}
	for _, want := range []string{"Repositories 2", "services/api", "apps/api", "web-topic", "2 repositories"} {
		if !strings.Contains(paint, want) {
			t.Fatalf("panel does not show %q:\n%s", want, paint)
		}
	}
	if app.LastContextMenu != nil || app.gitPanel.Snapshot().RepositoryRoot != "" {
		t.Fatal("catalog opened a menu or chose a repository without input")
	}
	cmd, handled := app.handleGitPanelAction(ui.Action{ID: gitpanel.ActionSelectRepository, Payload: web})
	if !handled || cmd == nil {
		t.Fatal("row activation did not dispatch a repository selection")
	}
	pumpGit(t, app, app.applyGitRepositorySelection(cmd().(gitRepositorySelectedMsg)))
	if got := app.gitPanel.Snapshot().RepositoryRoot; got != web {
		t.Fatalf("same-name row selected %q, want %q", got, web)
	}
	if app.gitPanel.Mode() != gitpanel.ModeChanges {
		t.Fatalf("opening a repository shows %s, want its changes", app.gitPanel.Mode())
	}
	// Only the Git panel follows the choice: the workspace keeps its root.
	if app.ws.RootPath() != root {
		t.Fatalf("workspace root moved to %q", app.ws.RootPath())
	}
	app.gitPanel.SetMode(gitpanel.ModeRepositories)

	scan = app.tickGitRepositoryCatalog(time.Now().Add(2 * gitRepositoryRefreshFallback))
	if scan == nil {
		t.Fatal("visible catalog did not schedule reconciliation")
	}
	late := scan()
	app.toggleGitPanel()
	app.resetGitRepositoryCatalog()
	app.Update(late)
	if len(app.gitRepositoryCatalog.rows) != 0 || app.tickGitRepositoryCatalog(time.Now()) != nil {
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
	rows := app.gitRepositoryCatalog.rows
	if len(rows) != 1 || rows[0].Root != child || rows[0].Branch != "web-topic" || rows[0].Path != "packages/web" {
		t.Fatalf("connected repository catalog = %+v", rows)
	}
	runAppCommand(t, app, app.selectGitRepositoryRow(child, gitpanel.ModeChanges))
	if got := app.gitPanel.Snapshot().RepositoryRoot; got != child {
		t.Fatalf("selected %q; want %q", got, child)
	}
}

func TestGitRepositoryForFileIsTheDeepestWorktree(t *testing.T) {
	root := filepath.Join(t.TempDir(), "sites")
	shop := filepath.Join(root, "shop")
	nested := filepath.Join(shop, "vendor", "kit")
	rows := []workspace.GitRepositorySummary{{Root: shop}, {Root: nested}, {Root: filepath.Join(root, "shop-admin")}}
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
// several waits on Repositories for the user's choice.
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
	app.gitPanel.SetSnapshot(workspace.GitSnapshot{})
	app.Update(app.tickGitRepositoryCatalog(time.Now())())
	if app.gitPanel.Mode() != gitpanel.ModeChanges {
		t.Fatalf("a folder with one repository opened on %s", app.gitPanel.Mode())
	}
	open := app.tickGitRepositoryCatalog(time.Now())
	if open == nil {
		t.Fatal("the only repository was not opened")
	}
	pumpGit(t, app, app.applyGitRepositorySelection(open().(gitRepositorySelectedMsg)))
	if got := app.gitPanel.Snapshot().RepositoryRoot; got != site || app.gitPanel.Mode() != gitpanel.ModeChanges {
		t.Fatalf("opened %q on %s, want %q on Changes", got, app.gitPanel.Mode(), site)
	}
	if app.tickGitRepositoryCatalog(time.Now()) != nil && app.gitPanel.Snapshot().RepositoryRoot != site {
		t.Fatal("a later tick replaced the opened repository")
	}
}
