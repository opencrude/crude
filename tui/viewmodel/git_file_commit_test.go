package viewmodel

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/gitpanel"
	"crude/tui/screens/gitreview"
	"crude/tui/ui"
)

func openFileActionEditor(t *testing.T, m *App, file string) {
	t.Helper()
	cmd, err := m.openEditorTab(file)
	if err != nil {
		t.Fatal(err)
	}
	runAppCommand(t, m, cmd)
	runAppCommand(t, m, m.drainLiveEditorCommands())
	m.setFocusEditor()
	_ = m.View()
	runAppCommand(t, m, m.refreshEditorGitCmd())
	runAppCommand(t, m, m.refreshSourceControl())
}

func TestConnectedEditorGitFileActions(t *testing.T) {
	root, branch := invoiceBranches(t)
	if err := os.WriteFile(filepath.Join(root, "guide.txt"), []byte("New guide\n"), 0600); err != nil {
		t.Fatal(err)
	}
	syncGit(t, root, "tag", "terms", branch.Tip)
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, ""), root)
	m := shell.app
	m.onboarding.trust.askedOwner = m.ws
	m.onboarding.trust.askedGen = m.workspaces.switchGen.Load()
	m.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
	openFileActionEditor(t, m, filepath.Join(root, "invoice.txt"))
	m.git.panel.SetMessage("Keep this draft")
	m.git.panel.CheckAllChanges()
	menu := func() *ui.ContextMenuState {
		return menuItem(t, m.buildEditorContextMenu(tea.Mouse{X: -1, Y: -1}), "Git").Submenu
	}
	items := menu().Sections[0].Items
	show := slices.IndexFunc(items, func(item ui.ContextMenuItem) bool { return item.Label == "Show changes" })
	if show < 1 || show+2 >= len(items) || items[0].Label != "Commit file…" || items[show+1].Label != "Compare with revision…" || items[show+2].Label != "Compare with branch or tag…" {
		t.Fatal("editor Git file actions out of order")
	}
	for _, label := range []string{"Commit file…", "Compare with revision…", "Compare with branch or tag…", "File history", "Roll back changes…"} {
		if item, ok := contextMenuItem(menu(), label); !ok || item.Disabled || item.Action == nil {
			t.Errorf("missing or disabled: %s", label)
		}
	}
	if t.Failed() {
		return
	}
	invoke := fileActionInvoker(t, m)
	invoke(menuItem(t, menu(), "Commit file…"))
	_ = m.View()
	if m.git.panel.Message() != "Keep this draft" || !m.gitPanelOpen() || m.git.panel.Mode() != gitpanel.ModeChanges || !slices.Equal(m.git.panel.CheckedPaths(root), []string{"invoice.txt"}) || !slices.Equal(m.git.panel.CommitPaths(), []string{"invoice.txt"}) {
		t.Fatalf("wrong commit scope %v", m.git.panel.CommitPaths())
	}
	if host := m.hostFor(gitpanel.MessageID); host == nil || host.Focused() != gitpanel.MessageID {
		t.Errorf("commit message did not get focus: focus=%q dock=%t dialog=%t", m.rootHost.Focused(), m.termDockOwnsKeys(), m.overlayHost.IsOpen(gitMessageEditorOverlay))
	}
	m.setFocusEditor()
	invoke(menuItem(t, menu(), "File history"))
	if m.git.log.query.Path != "invoice.txt" || len(m.git.log.entries) == 0 {
		t.Fatalf("wrong file history: path=%q, entries=%d, mode=%s", m.git.log.query.Path, len(m.git.log.entries), m.git.panel.Mode())
	}
	m.setFocusEditor()
	invoke(menuItem(t, menu(), "Compare with branch or tag…"))
	item := findGitRefMenuItem(t, m, "net-15")
	_ = findGitRefMenuItem(t, m, "terms")
	syncGit(t, root, "branch", "-f", "net-15", "main")
	invoke(item)
	v := m.activeGitReview()
	if v == nil || v.revisions == nil || m.git.reviewFollowsPanel(v) {
		t.Fatal("missing read-only tab")
	}
	files := v.screen.Document().Files()
	if len(files) != 1 || !strings.Contains(string(files[0].Comparison.Before), "15 days") || !strings.Contains(string(files[0].Comparison.After), "Private draft") {
		t.Fatal("wrong disk or pinned ref versions")
	}
}

func fileActionInvoker(t *testing.T, m *App) func(ui.ContextMenuItem) {
	t.Helper()
	results := make(chan tea.Msg, 16)
	t.Cleanup(installDetachedMessageSinkForTest(m, func(msg tea.Msg) { results <- msg }))
	return func(item ui.ContextMenuItem) {
		t.Helper()
		m.closeContextMenu()
		item.Action()
		deadline := time.NewTimer(10 * time.Second)
		defer deadline.Stop()
		for {
			select {
			case msg := <-results:
				// The dock may also refresh its repository catalog. Deliver those
				// results, but only the editor command completes this interaction.
				runAppCommand(t, m, func() tea.Msg { return msg })
				switch msg.(type) {
				case editorGitResolvedMsg, gitWorkingRevisionMsg, gitFileChoicesMsg:
					return
				}
			case <-deadline.C:
				t.Fatalf("no answer to %s", item.Label)
			}
		}
	}
}

func TestConnectedEditorCommitChoosesNestedRepository(t *testing.T) {
	workspace := projectDir(t)
	a := gitGroupFixtureRepo(t, workspace, "a")
	b := gitGroupFixtureRepo(t, workspace, "b")
	for _, root := range []string{a, b} {
		for _, name := range []string{"same.txt", "other.txt"} {
			if err := os.WriteFile(filepath.Join(root, name), []byte("new file\n"), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, ""), workspace)
	m := shell.app
	m.onboarding.trust.askedOwner = m.ws
	m.onboarding.trust.askedGen = m.workspaces.switchGen.Load()
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 36})
	runAppCommand(t, m, m.selectGitWorktree(a, false))
	openFileActionEditor(t, m, filepath.Join(b, "same.txt"))
	menu := menuItem(t, m.buildEditorContextMenu(tea.Mouse{X: -1, Y: -1}), "Git").Submenu
	invoke := fileActionInvoker(t, m)
	item := menuItem(t, menu, "Commit file…")
	if item.Disabled {
		t.Fatal("untracked file in nested repository has no action")
	}
	invoke(item)
	_ = m.View()
	if m.git.panel.Snapshot().RepositoryRoot != b || !slices.Equal(m.git.panel.CheckedPaths(b), []string{"same.txt"}) || m.git.panel.AllRepositoryChanges() {
		t.Fatalf("wrong worktree or file: %q, %v", m.git.panel.Snapshot().RepositoryRoot, m.git.panel.CheckedPaths(b))
	}
	for _, root := range []string{a, b} {
		if files := gitGroupFixtureSnapshot(t, root).StagedPaths(); len(files) != 0 {
			t.Fatalf("staged files on its own: %v", files)
		}
	}
}

func TestConnectedEditorGitMissingRevisionAndRename(t *testing.T) {
	root := newGitRepoFixture(t)
	runGitFixture(t, root, "branch", "before")
	runGitFixture(t, root, "commit", "-am", "Update terms")
	runGitFixture(t, root, "mv", "tracked.txt", "terms.txt")
	runGitFixture(t, root, "commit", "-m", "Rename terms")
	path := filepath.Join(root, "terms.txt")
	if err := os.WriteFile(path, []byte("new working version\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "late.txt"), []byte("not in history\n"), 0600); err != nil {
		t.Fatal(err)
	}
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, ""), root)
	m := shell.app
	m.onboarding.trust.askedOwner = m.ws
	m.onboarding.trust.askedGen = m.workspaces.switchGen.Load()
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 36})
	openFileActionEditor(t, m, filepath.Join(root, "late.txt"))
	menu := func() *ui.ContextMenuState {
		return menuItem(t, m.buildEditorContextMenu(tea.Mouse{X: -1, Y: -1}), "Git").Submenu
	}
	invoke := fileActionInvoker(t, m)
	invoke(menuItem(t, menu(), "Compare with branch or tag…"))
	invoke(findGitRefMenuItem(t, m, "before"))
	if len(m.git.reviews) != 0 || m.overlayHost.IsOpen(ui.OverlayOperationIssue) {
		t.Fatal("a missing file opened a tab or dialog")
	}
	found := false
	for _, n := range m.ws.Status().Notifications(true) {
		if n.Summary == "This file does not exist in that revision." {
			found = true
		}
	}
	if !found {
		t.Fatal("no one-sentence missing file notice")
	}
	openFileActionEditor(t, m, path)
	invoke(menuItem(t, menu(), "Compare with revision…"))
	var first ui.ContextMenuItem
	for _, section := range m.LastContextMenu.Sections {
		for _, item := range section.Items {
			if strings.HasSuffix(item.Label, " initial") {
				first = item
			}
		}
	}
	if first.Action == nil {
		t.Fatal("file history lost commits before the rename")
	}
	invoke(first)
	v := m.activeGitReview()
	if v == nil || v.revisions == nil || m.git.reviewFollowsPanel(v) {
		t.Fatal("missing historical review")
	}
	files := v.screen.Document().Files()
	if len(files) != 1 || files[0].Comparison.OriginalPath != "tracked.txt" || strings.TrimSpace(string(files[0].Comparison.Before)) != "one" || string(files[0].Comparison.After) != "new working version\n" {
		t.Fatal("wrong sides after rename")
	}
}

func TestConnectedEditorGitTagAndCleanFile(t *testing.T) {
	root := newGitRepoFixture(t)
	runGitFixture(t, root, "tag", "-a", "approved", "-m", "Original terms")
	runGitFixture(t, root, "commit", "-am", "Update terms")
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, ""), root)
	m := shell.app
	m.onboarding.trust.askedOwner = m.ws
	m.onboarding.trust.askedGen = m.workspaces.switchGen.Load()
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 36})
	path := filepath.Join(root, "tracked.txt")
	openFileActionEditor(t, m, path)
	menu := menuItem(t, m.buildEditorContextMenu(tea.Mouse{X: -1, Y: -1}), "Git").Submenu
	if !menuItem(t, menu, "Commit file…").Disabled {
		t.Fatal("a clean file can start a commit")
	}
	invoke := fileActionInvoker(t, m)
	invoke(menuItem(t, menu, "Compare with branch or tag…"))
	if findGitRefMenuItem(t, m, "work").Disabled {
		t.Fatal("cannot compare with current branch")
	}
	tag := findGitRefMenuItem(t, m, "approved")
	runGitFixture(t, root, "tag", "-f", "approved", "HEAD")
	invoke(tag)
	v := m.activeGitReview()
	if v == nil || v.revisions == nil || m.git.reviewFollowsPanel(v) {
		t.Fatal("no read-only tag comparison")
	}
	check := func(want string) {
		t.Helper()
		files := v.screen.Document().Files()
		if len(files) != 1 || !files[0].Historical || strings.TrimSpace(string(files[0].Comparison.Before)) != "one" || strings.TrimSpace(string(files[0].Comparison.After)) != want {
			t.Fatalf("wrong sides after tag moved: %v", len(files))
		}
	}
	check("two")
	if err := os.WriteFile(path, []byte("new disk revision\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cmd, _ := m.handleGitReviewScreenAction(ui.Action{ID: gitreview.ActionRefresh, Payload: v.screen})
	runAppCommand(t, m, cmd)
	check("new disk revision")
}

func TestConnectedEditorCommitInsideParentWorktree(t *testing.T) {
	root := newGitRepoFixture(t)
	child := gitGroupFixtureRepo(t, root, "module")
	path := filepath.Join(child, "tracked.txt")
	if err := os.WriteFile(path, []byte("new module file\n"), 0600); err != nil {
		t.Fatal(err)
	}
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, ""), root)
	m := shell.app
	m.onboarding.trust.askedOwner = m.ws
	m.onboarding.trust.askedGen = m.workspaces.switchGen.Load()
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 36})
	openFileActionEditor(t, m, path)
	menu := menuItem(t, m.buildEditorContextMenu(tea.Mouse{X: -1, Y: -1}), "Git").Submenu
	item := menuItem(t, menu, "Commit file…")
	if item.Disabled {
		t.Fatalf("parent status hid the nested file: %q, hunks=%d, catalog=%d", m.git.panel.Snapshot().RepositoryRoot, len(m.EditorState.Editor.GitHunks()), len(m.git.repositoryCatalog.rows))
	}
	fileActionInvoker(t, m)(item)
	_ = m.View()
	if m.git.panel.Snapshot().RepositoryRoot != child || !slices.Equal(m.git.panel.CheckedPaths(child), []string{"tracked.txt"}) {
		t.Fatal("wrong selection in nested worktree")
	}
}
