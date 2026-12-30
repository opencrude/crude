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
	"crude/tui/screens/gitdiff"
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
	// Three worktrees open on every repository's Changes without a click.
	if !app.git.panel.AllRepositoryChanges() || app.rootHost.Component(gitpanel.AllChangesID) == nil {
		t.Fatal("several repositories did not open the grouped Changes list")
	}
	runAppCommand(t, app, app.tickGitRepositoryStates(time.Now()))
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
	if app.git.panel.Snapshot().RepositoryRoot != root || app.ws.RootPath() != root {
		t.Fatal("All repositories changed ownership")
	}

	// Absorbed submodule index events occur under the *parent* .git folder.
	// The scheduler must re-read only the owning worktree, not its sibling.
	syncGit(t, child, "add", "--", "same.txt")
	// The core also asks for a look at every repository when the shell starts to
	// watch the folder. That can come before, during or after this event, so look
	// at what this event alone makes the scheduler read, then let a late request
	// arrive while that read is on its way.
	states := &app.git.repositoryCatalog
	clear(states.pending)
	app.applyCoreFileChanges([]coreprotocol.FileChange{{Path: filepath.Join(root, ".git", "modules", "modules", "second", "index"), Git: true}})
	read := app.tickGitRepositoryStates(time.Now())
	if _, ok := states.inFlight[child]; !ok || len(states.inFlight) != 1 {
		t.Fatalf("the child index invalidated these worktrees: %v", states.inFlight)
	}
	app.applyCoreFileChanges([]coreprotocol.FileChange{{Resync: true}})
	runAppCommand(t, app, read)
	for range 5 {
		runAppCommand(t, app, app.tickGitRepositoryStates(time.Now()))
	}
	if len(states.pending) != 0 {
		t.Fatalf("these worktrees were not read again: %v", states.pending)
	}
	found := false
	for _, group := range app.git.panel.RepositoryChangeGroups() {
		for _, change := range group.Changes {
			if group.Root == child && change.Area == gitrepo.AreaStaged {
				found = app.git.panel.SelectRepositoryChange(gitpanel.RepositoryChange{Root: child, Key: gitdiff.ChangeKey(change)})
			}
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

// A folder of repositories opens Changes for every repository. Checks in two
// worktrees are staged together, a working change is discarded after its
// review, and one message commits each staged index. No step opens a
// repository first, and an unchecked file stays as it was.
func TestConnectedGitAllChangesStageDiscardAndCommitAcrossRepositories(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(path string) string {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	alpha, beta := gitGroupFixtureRepo(t, base, "alpha"), gitGroupFixtureRepo(t, base, "beta")
	for _, repo := range []string{alpha, beta} {
		syncGit(t, repo, "config", "user.name", "Fixture")
		syncGit(t, repo, "config", "user.email", "fixture@example.test")
		write(filepath.Join(repo, "tracked.txt"), "one\n")
		syncGit(t, repo, "add", "--", "tracked.txt")
		syncGit(t, repo, "commit", "-qm", "tracked")
		write(filepath.Join(repo, "tracked.txt"), "two\n")
		write(filepath.Join(repo, "new.txt"), "new\n")
	}
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, ""), base)
	app := shell.app
	// Detached Git results reach Update through the shell's own queue, in
	// the order the core finishes them.
	t.Cleanup(installDetachedMessageSinkForTest(app, func(msg tea.Msg) { shell.fifo <- msg }))
	app.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
	app.toggleWorkspacePanel(termdock.PanelGit)
	app.setTermDockHeight(20)
	runAppCommand(t, app, app.refreshSourceControl())
	// settle runs the panel's own timers until the user can see done.
	settle := func(what string, done func() bool) {
		t.Helper()
		t.Log("waiting until " + what)
		remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
			runAppCommand(t, app, app.tickGitRepositoryCatalog(time.Now()))
			runAppCommand(t, app, app.tickGitRepositoryStates(time.Now()))
			app.paintShellFrame()
			return done()
		})
	}
	listed := func(root, path string, area gitrepo.ChangeArea) (gitpanel.RepositoryChange, bool) {
		for _, group := range app.git.panel.RepositoryChangeGroups() {
			for _, change := range group.Changes {
				if group.Root == root && change.Path == path && change.Area == area {
					return gitpanel.RepositoryChange{Root: root, Key: gitdiff.ChangeKey(change)}, true
				}
			}
		}
		return gitpanel.RepositoryChange{}, false
	}
	settle("both repositories list their changes", func() bool {
		_, a := listed(alpha, "new.txt", gitrepo.AreaUntracked)
		_, b := listed(beta, "tracked.txt", gitrepo.AreaWorking)
		return a && b
	})
	if !app.git.panel.AllRepositoryChanges() || app.git.panel.Mode() != gitpanel.ModeChanges {
		t.Fatal("a folder of repositories did not open every repository's Changes")
	}
	paint := bufferPlain(app.mainSurf.Buffer())
	for _, want := range []string{"alpha  2", "beta  2", "tracked.txt", "new.txt", "Changes 4", "Current repository"} {
		if !strings.Contains(paint, want) {
			t.Fatalf("missing %q:\n%s", want, paint)
		}
	}
	key := func(root, path string, area gitrepo.ChangeArea) gitpanel.RepositoryChange {
		t.Helper()
		target, ok := listed(root, path, area)
		if !ok {
			t.Fatalf("%s %s (%v) is not listed", root, path, area)
		}
		return target
	}
	press := func(focus ui.ComponentID, msg tea.KeyPressMsg) {
		t.Helper()
		result := app.rootHandleFocus(focus, msg)
		if result.Action != nil {
			cmd, _ := app.handleGitPanelAction(*result.Action)
			runAppCommand(t, app, cmd)
		}
		app.paintShellFrame()
	}
	space := tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
	// Space on alpha's group checks both of its files; beta keeps new.txt.
	press(gitpanel.AllChangesID, tea.KeyPressMsg{Code: tea.KeyHome})
	press(gitpanel.AllChangesID, space)
	app.git.panel.SelectRepositoryChange(key(beta, "tracked.txt", gitrepo.AreaWorking))
	press(gitpanel.AllChangesID, space)
	press(gitpanel.StageSelectedID, tea.KeyPressMsg{Code: tea.KeyEnter})
	settle("both repositories show what was staged", func() bool {
		_, a := listed(alpha, "tracked.txt", gitrepo.AreaStaged)
		_, b := listed(beta, "tracked.txt", gitrepo.AreaStaged)
		return a && b
	})
	if got := gitGroupFixtureSnapshot(t, alpha).StagedPaths(); strings.Join(got, ",") != "new.txt,tracked.txt" {
		t.Fatalf("alpha staged %v", got)
	}
	if snapshot := gitGroupFixtureSnapshot(t, beta); strings.Join(snapshot.StagedPaths(), ",") != "tracked.txt" {
		t.Fatalf("beta staged %v", snapshot.StagedPaths())
	}

	// Discard reviews the working bytes of alpha before it restores the index.
	write(filepath.Join(alpha, "tracked.txt"), "three\n")
	runAppCommand(t, app, app.refreshGitRepositoryRows([]string{alpha}))
	settle("alpha lists its new working change", func() bool {
		_, ok := listed(alpha, "tracked.txt", gitrepo.AreaWorking)
		return ok
	})
	app.git.panel.SelectRepositoryChange(key(alpha, "tracked.txt", gitrepo.AreaWorking))
	press(gitpanel.AllChangesID, tea.KeyPressMsg{Code: 'd', Text: "d"})
	settle("Discard shows its review", func() bool { return app.git.discardPreview != nil })
	if got := app.git.discardPreview.Comparison.RepositoryRoot; got != alpha {
		t.Fatalf("Discard reviewed %q, want alpha", got)
	}
	app.confirmTreeDelete()
	settle("alpha no longer lists the discarded change", func() bool {
		_, ok := listed(alpha, "tracked.txt", gitrepo.AreaWorking)
		return !ok
	})
	if got := read(filepath.Join(alpha, "tracked.txt")); got != "two\n" {
		t.Fatalf("Discard left %q", got)
	}

	// A grouped draft must not be seeded with one repository's template.
	edit := func() {
		t.Helper()
		result := app.git.panel.HandleAction(ui.EventContext{}, ui.Action{ID: gitpanel.ActionEditMessage})
		if result.Action == nil {
			t.Fatal("Edit did not open the shared draft")
		}
		cmd, handled := app.handleGitPanelAction(*result.Action)
		if !handled || cmd != nil || !app.overlayHost.IsOpen(gitMessageEditorOverlay) {
			t.Fatal("Edit should open now, without reading one repository")
		}
	}
	app.git.panel.SetMessage("")
	edit()
	runAppCommand(t, app, gitEditorDecision(t, app, gitpanel.ActionMessageCancel))
	app.git.panel.SetMessage("Stale message")
	edit()
	old := gitEditorDecision(t, app, gitpanel.ActionMessageCommit)
	runAppCommand(t, app, app.toggleGitChangesScope())
	runAppCommand(t, app, app.toggleGitChangesScope())
	app.git.panel.SetMessage("Do not replace")
	gen := app.git.groupGen
	runAppCommand(t, app, old)
	if app.git.groupGen != gen || app.git.panel.Message() != "Do not replace" {
		t.Fatal("a delayed decision changed the new scope")
	}

	// The stale action must explain itself. Dismiss its dialog before
	// opening the next editor, the same way a person would.
	if !app.overlayHost.IsOpen(ui.OverlayOperationIssue) || !strings.Contains(paintedDialog(t, app, ui.OverlayOperationIssue), "Could not apply the message") {
		t.Fatal("scope change failed silently")
	}
	_, dismiss := app.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	runAppCommand(t, app, dismiss)
	if app.overlayHost.IsOpen(ui.OverlayOperationIssue) {
		t.Fatal("the refusal still covers the draft")
	}

	// One message commits what each repository has staged.
	app.git.panel.SetMessage("Commit two repositories")
	app.paintShellFrame()
	if paint := bufferPlain(app.mainSurf.Buffer()); !strings.Contains(paint, "Commit 3 staged files in 2 repositories") {
		t.Fatalf("Commit does not name the staged files and repositories:\n%s", paint)
	}
	edit()
	runAppCommand(t, app, gitEditorDecision(t, app, gitpanel.ActionMessageCommit))
	settle("Commit lists the staged repositories", func() bool {
		if menu := app.LastContextMenu; menu != nil {
			for _, section := range menu.Sections {
				for _, item := range section.Items {
					if item.Label == "Commit selected repositories…" {
						return true
					}
				}
			}
		}
		return false
	})
	item := findGitRefMenuItem(t, app, "Commit selected repositories…")
	app.closeContextMenu()
	item.Action()
	app.Update(tea.KeyPressMsg{Code: tea.KeyLeft})
	_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if result := gitGroupFixtureResult(t, app, cmd); len(result.outcomes) != 2 || result.outcomes[0].state != "Committed" || result.outcomes[1].state != "Committed" {
		t.Fatalf("commits did not complete: %+v", result.outcomes)
	}
	for repo, left := range map[string]string{alpha: "", beta: "new.txt"} {
		snapshot := gitGroupFixtureSnapshot(t, repo)
		var paths []string
		for _, change := range snapshot.Changes {
			paths = append(paths, change.Path)
		}
		if snapshot.RecentCommits[0].Subject != "Commit two repositories" || strings.Join(paths, ",") != left {
			t.Fatalf("%s after commit: %+v", filepath.Base(repo), snapshot)
		}
	}
	if app.git.panel.Message() != "" {
		t.Fatalf("the committed message stayed: %q", app.git.panel.Message())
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
	item := findGitRefMenuItem(t, app, "Fetch full history")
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
