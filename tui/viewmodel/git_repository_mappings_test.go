package viewmodel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/gitpanel"
	"crude/workspace"
)

func TestGitRepositoryMappingExcludesAndRestoresExactWorktree(t *testing.T) {
	root := t.TempDir()
	a := gitGroupFixtureRepo(t, root, "alpha")
	for _, name := range []string{"beta", "gamma"} {
		gitGroupFixtureRepo(t, root, name)
	}
	if err := os.WriteFile(filepath.Join(a, "mine"), []byte("leave me alone"), 0600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	open := func() (*App, func(string), func()) {
		t.Helper()
		app := gitSyncApp(t, root)
		db, err := workspace.OpenWorkspaceDB(dir)
		if err != nil {
			t.Fatal(err)
		}
		wsOf(app).WorkspaceDB = db
		wsOf(app).Logger = noopLogger{}
		results := make(chan tea.Msg, 16)
		stop := installDetachedMessageSinkForTest(app, func(msg tea.Msg) { results <- msg })
		t.Cleanup(func() { stop(); _ = db.Close() })
		openRepoActionsForTest(t, app)
		choose := func(label string) {
			t.Helper()
			item := findGitRefMenuItem(t, app, label)
			if item.Disabled || item.Action == nil {
				t.Fatalf("%s unavailable", label)
			}
			app.closeContextMenu()
			item.Action()
		}
		settle := func() {
			t.Helper()
			select {
			case msg := <-results:
				result, ok := msg.(settingsShortcutResultMsg)
				if !ok || result.result.Err != nil {
					t.Fatalf("mapping save: %T, %v", msg, result.result.Err)
				}
				app.Update(msg)
			case <-time.After(5 * time.Second):
				t.Fatal("mapping was not saved")
			}
		}
		return app, choose, settle
	}
	app, choose, settle := open()
	app.closeContextMenu()
	app.openGitRepositoryActions(a)
	choose("Exclude repository")
	settle()
	if len(app.git.repositoryCatalog.rows) != 2 {
		t.Fatalf("excluded root still listed: %+v", app.git.repositoryCatalog.rows)
	}
	app.git.panel.SetMode(gitpanel.ModeChanges)
	runAppCommand(t, app, app.toggleGitChangesScope())
	app.paintShellFrame()
	if strings.Contains(bufferPlain(app.mainSurf.Buffer()), "mine") {
		t.Fatal("excluded edits still appear in All repositories")
	}
	app.git.panel.SetMode(gitpanel.ModeRepositories)
	app.openGitRepositories()
	choose("Check out branches…")
	for _, section := range app.LastContextMenu.Sections {
		for _, item := range section.Items {
			if item.ID == a {
				t.Fatal("excluded repository is a group checkout target")
			}
		}
	}
	again, choose, settle := open()
	if len(again.git.repositoryCatalog.rows) != 2 {
		t.Fatal("exclusion did not survive a fresh shell and database connection")
	}
	choose("Include excluded repository…")
	choose("alpha")
	settle()
	if len(again.git.repositoryCatalog.rows) != 3 || len(again.ws.LoadWorkspaceOverrides().GitMappings().Excluded) != 0 {
		t.Fatal("Include did not restore discovery and clear the override")
	}
	if data, err := os.ReadFile(filepath.Join(a, "mine")); err != nil || string(data) != "leave me alone" {
		t.Fatalf("mapping changed worktree contents: %q, %v", data, err)
	}
}
