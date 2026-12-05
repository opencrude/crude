package viewmodel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/tui/screens/gitpanel"
	"crude/tui/screens/termdock"
	"crude/tui/ui"
)

func TestConnectedGitAllChangesRoutesExactWorktree(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := gitGroupFixtureRepo(t, base, "parent")
	source := gitGroupFixtureRepo(t, base, "source")
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"first", "second"} {
		syncGit(t, root, "-c", "protocol.file.allow=always", "submodule", "add", source, "modules/"+name)
		write(filepath.Join(root, "modules", name, "same.txt"), name+"\n")
	}
	syncGit(t, root, "commit", "-qm", "Register modules")
	write(filepath.Join(root, "same.txt"), "parent\n")
	child := filepath.Join(root, "modules", "second")
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, ""), root)
	app := shell.app
	app.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	app.toggleWorkspacePanel(termdock.PanelGit)
	app.setTermDockHeight(12)
	runAppCommand(t, app, app.refreshSourceControl())
	runAppCommand(t, app, app.tickGitRepositoryCatalog(time.Now()))
	app.paintShellFrame()
	if app.git.panel.Snapshot().RepositoryRoot != root || len(app.git.panel.Snapshot().Changes) != 1 {
		t.Fatalf("single scope must show only parent work: %+v", app.git.panel.Snapshot())
	}

	activate := func(focus ui.ComponentID, key tea.KeyPressMsg) {
		t.Helper()
		result := app.rootHandleFocus(focus, key)
		if result.Action == nil {
			t.Fatalf("key did not activate %s: %+v", focus, result)
		}
		cmd, handled := app.handleGitPanelAction(*result.Action)
		if !handled {
			t.Fatalf("Git did not handle %+v", result.Action)
		}
		runAppCommand(t, app, cmd)
		app.paintShellFrame()
	}
	enter := tea.KeyPressMsg{Code: tea.KeyEnter}
	activate(gitpanel.ChangesScopeID, enter)
	list, ok := app.rootHost.Component(gitpanel.AllChangesID).(*ui.List)
	if !ok || !app.git.panel.AllRepositoryChanges() {
		t.Fatal("All repositories did not mount the grouped Changes list")
	}
	for _, grid := range [][2]int{{80, 24}, {160, 40}} {
		app.Update(tea.WindowSizeMsg{Width: grid[0], Height: grid[1]})
		app.paintShellFrame()
		paint := bufferPlain(app.mainSurf.Buffer())
		if strings.Contains(paint, "Changes 1") {
			t.Fatalf("%dx%d grouped tab showed a count from the parent only", grid[0], grid[1])
		}
		for _, want := range []string{"All changes", "Current repository", "parent", "modules/first", "modules/second"} {
			if !strings.Contains(paint, want) {
				t.Fatalf("%dx%d missing %q:\n%s", grid[0], grid[1], want, paint)
			}
		}
	}
	if app.git.panel.Snapshot().RepositoryRoot != root || app.ws.RootPath() != root || app.rootHost.Component(gitpanel.CommitID) != nil {
		t.Fatal("All repositories changed ownership or exposed an unqualified Commit")
	}

	// Absorbed submodule index events occur under the *parent* .git folder.
	// The scheduler must re-read only the owning worktree, not its sibling.
	syncGit(t, child, "add", "--", "same.txt")
	app.applyCoreFileChanges([]coreprotocol.FileChange{{Path: filepath.Join(root, ".git", "modules", "modules", "second", "index"), Git: true}})
	checked := make(map[string]bool)
	runAppCommand(t, app, app.tickGitRepositoryStates(time.Now()), func(msg tea.Msg) {
		if batch, ok := msg.(gitRepositoryStatesMsg); ok {
			for root := range batch.states {
				checked[root] = true
			}
		}
	})
	if len(checked) != 1 || !checked[child] {
		t.Fatalf("the child index invalidated these worktrees: %v", checked)
	}
	found := false
	for i, item := range list.Items() {
		target, ok := item.Payload.(gitpanel.RepositoryChange)
		if ok && target.Root == child && strings.HasPrefix(item.Detail, "Staged") {
			found = list.SelectIndex(i)
			break
		}
	}
	if !found {
		t.Fatal("the child change did not move to Staged")
	}
	activate(gitpanel.AllChangesID, enter)
	change, ok := app.git.panel.SelectedChange()
	if !ok || change.AbsolutePath != filepath.Join(child, "same.txt") || change.Area != gitrepo.AreaStaged || app.git.panel.AllRepositoryChanges() || app.ws.RootPath() != root {
		t.Fatalf("review selected the wrong same-name file: %+v", change)
	}
	runAppCommand(t, app, app.unstageGitChanges([]gitrepo.Change{change}))
	if snapshot := gitGroupFixtureSnapshot(t, child); len(snapshot.StagedPaths()) != 0 {
		t.Fatalf("Unstage did not apply to the selected worktree: %+v", snapshot.Changes)
	}
	if snapshot := gitGroupFixtureSnapshot(t, root); len(snapshot.Changes) != 1 || snapshot.Changes[0].Path != "same.txt" {
		t.Fatalf("Unstage affected the parent: %+v", snapshot.Changes)
	}
}

func TestConnectedGitFetchFullHistoryPreservesCheckout(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	source := gitGroupFixtureRepo(t, base, "upstream")
	syncGit(t, source, "commit", "--allow-empty", "-qm", "second")
	syncGit(t, source, "commit", "--allow-empty", "-qm", "third")
	root := filepath.Join(base, "shallow")
	syncGit(t, base, "clone", "--no-local", "--depth=1", source, root)
	dirty := filepath.Join(root, "keep.txt")
	if err := os.WriteFile(dirty, []byte("keep this text\n"), 0600); err != nil {
		t.Fatal(err)
	}
	app := newRemoteJourneyShell(t, remoteJourneyRuntime(t, ""), root).app
	app.toggleWorkspacePanel(termdock.PanelGit)
	runAppCommand(t, app, app.refreshSourceControl())
	before := app.git.panel.Snapshot()
	if !before.Shallow || len(before.RecentCommits) != 1 {
		t.Fatalf("expected a shallow checkout: %+v", before)
	}
	results := make(chan tea.Msg, 8)
	t.Cleanup(installDetachedMessageSinkForTest(app, func(msg tea.Msg) { results <- msg }))
	app.openGitRepositories()
	item := findGitRefMenuItem(t, app, "Fetch Full History")
	app.closeContextMenu()
	item.Action()
	select {
	case msg := <-results:
		_, cmd := app.Update(msg)
		runAppCommand(t, app, cmd)
	case <-time.After(8 * time.Second):
		t.Fatal("Fetch Full History did not finish")
	}
	after := app.git.panel.Snapshot()
	if after.Shallow || after.Head != before.Head || len(after.RecentCommits) != 3 || len(after.Changes) != 1 {
		t.Fatalf("Fetch Full History did not keep the checkout and load the ancestors: %+v", after)
	}
	if content, err := os.ReadFile(dirty); err != nil || string(content) != "keep this text\n" {
		t.Fatalf("Fetch Full History changed working data: %q, %v", content, err)
	}
}
