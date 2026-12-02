package viewmodel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/tui/screens/gitpanel"
	"crude/tui/screens/termdock"
	"crude/tui/ui"
)

func TestGitRepositorySidebarShowsAndSelectsNestedWorktrees(t *testing.T) {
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
	scan := app.tickGitRepositorySidebar(time.Now())
	if scan == nil {
		t.Fatal("visible Git panel did not request its catalog")
	}
	app.Update(scan())
	paint := ansi.Strip(app.View().RenderContent())
	for _, want := range []string{"Repositories", "services/api", "apps/api", "web-topic", "Select a repository"} {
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

	scan = app.tickGitRepositorySidebar(time.Now().Add(2 * gitRepositoryRefreshFallback))
	if scan == nil {
		t.Fatal("visible catalog did not schedule reconciliation")
	}
	late := scan()
	app.toggleGitPanel()
	app.resetGitRepositorySidebar()
	app.Update(late)
	if len(app.gitRepositorySidebar.rows) != 0 || app.tickGitRepositorySidebar(time.Now()) != nil {
		t.Fatal("a hidden panel accepted or started a catalog read")
	}
}

func TestConnectedGitRepositorySidebarReadsCoreCatalog(t *testing.T) {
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
	runAppCommand(t, app, app.tickGitRepositorySidebar(time.Now()))
	rows := app.gitRepositorySidebar.rows
	if len(rows) != 1 || rows[0].Root != child || rows[0].Branch != "web-topic" || rows[0].Path != "packages/web" {
		t.Fatalf("connected repository catalog = %+v", rows)
	}
	runAppCommand(t, app, app.selectGitRepositoryRow(child))
	if got := app.gitPanel.Snapshot().RepositoryRoot; got != child {
		t.Fatalf("selected %q; want %q", got, child)
	}
}
