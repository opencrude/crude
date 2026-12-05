package viewmodel

import (
	"os"
	"testing"
	"time"

	"crude/tui/screens/gitpanel"
	"crude/tui/screens/termdock"
)

func TestGitDenseMappingInventory(t *testing.T) {
	root := os.Getenv("CRUDE_GIT_SCALE_ROOT")
	if root == "" {
		t.Skip("requires the 2,000-submodule fixture")
	}
	app := gitSyncApp(t, root)
	app.toggleWorkspacePanel(termdock.PanelGit)
	app.git.panel.SetMode(gitpanel.ModeRepositories)
	start := time.Now()
	cmd := app.tickGitRepositoryCatalog(start)
	if cmd == nil {
		t.Fatal("no inventory read")
	}
	app.Update(cmd())
	if len(app.git.repositoryCatalog.rows) != 2001 {
		t.Fatalf("found %d repositories", len(app.git.repositoryCatalog.rows))
	}
	t.Logf("discover and install 2,001 rows: %v", time.Since(start))
}
