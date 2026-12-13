package viewmodel

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/gitreview"
	"crude/tui/ui"
)

func TestExplorerReviewKeepsOwningRepository(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	write := func(root, path, text string) {
		t.Helper()
		path = filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Repeat the scoped path in both worktrees. Give the nested worktree its
	// own excluded-from-scope change, so All changes can prove its ownership.
	nested := filepath.Join(root, "libs", "nested")
	for _, repo := range []string{root, nested} {
		write(repo, "src/file.txt", "base")
		write(repo, "other.txt", "base")
		syncGit(t, repo, "init")
		syncGit(t, repo, "add", "src/file.txt", "other.txt")
		syncGit(t, repo, "commit", "-m", "base")
	}
	write(root, "src/file.txt", "parent")
	write(nested, "src/file.txt", "nested")
	write(nested, "other.txt", "nested other")
	app := gitSyncApp(t, root)
	results := make(chan tea.Msg, 8)
	t.Cleanup(installDetachedMessageSinkForTest(app, func(msg tea.Msg) { results <- msg }))
	receive := func() gitReviewLoadedMsg {
		t.Helper()
		select {
		case msg := <-results:
			result, ok := msg.(gitReviewLoadedMsg)
			if !ok || result.err != nil {
				t.Fatalf("Explorer resolution failed: %+v", msg)
			}
			return result
		case <-time.After(5 * time.Second):
			t.Fatal("No Explorer review result arrived")
			return gitReviewLoadedMsg{}
		}
	}
	var complete func(tea.Cmd) bool
	complete = func(cmd tea.Cmd) bool {
		t.Helper()
		if cmd == nil {
			return false
		}
		switch msg := cmd().(type) {
		case gitReviewLoadedMsg:
			if msg.err != nil {
				t.Fatalf("Review load failed: %v", msg.err)
			}
			app.Update(msg)
			return true
		case tea.BatchMsg:
			if slices.ContainsFunc(msg, complete) {
				return true
			}
		}
		return false
	}
	open := func(path string, isDir bool) *gitReviewView {
		t.Helper()
		section, ok := app.explorerGitSection(path, isDir)
		if !ok || len(section.Items) == 0 || section.Items[0].Label != "Show changes" || section.Items[0].Disabled {
			t.Fatalf("No Show changes control for %s: %+v", path, section.Items)
		}
		section.Items[0].Action()
		resolved := receive()
		_, cmd := app.Update(resolved)
		if resolved.root == app.git.panel.Snapshot().RepositoryRoot {
			// The panel's repository: the changes loader fills the review.
			pumpGit(t, app, cmd)
		} else if !complete(cmd) {
			t.Fatal("No review load was scheduled")
		}
		return app.activeGitReview()
	}
	check := func(view *gitReviewView, owner, scope, text string, count int) {
		t.Helper()
		if view == nil || view.root != owner || view.screen.Scope() != scope {
			t.Fatalf("Wrong view for %s:%s: %+v", owner, scope, view)
		}
		files := view.screen.Document().Files()
		if len(files) != count {
			t.Fatalf("Review shows %d files, want %d", len(files), count)
		}
		for _, file := range files {
			if file.Change.Path == "src/file.txt" && string(file.Comparison.After) == text+"\n" {
				return
			}
		}
		t.Fatalf("Review does not show %q for src/file.txt", text)
	}
	parent := open(filepath.Join(root, "src", "file.txt"), false)
	file := open(filepath.Join(nested, "src", "file.txt"), false)
	folder := open(filepath.Join(nested, "src"), true)
	check(parent, root, "src/file.txt", "parent", 1)
	check(file, nested, "src/file.txt", "nested", 1)
	check(folder, nested, "src", "nested", 1)
	if app.git.panel.Snapshot().RepositoryRoot != root || parent.tab == file.tab || app.git.reviewFollowsPanel(file) {
		t.Fatal("Explorer retargeted the panel or aliased the two repositories")
	}
	app.paintShellFrame()
	app.rootHost.Focus(folder.screen.DocumentID())
	if result := app.rootHost.Handle(tea.KeyPressMsg{Code: 's', Text: "s"}); result.Action != nil {
		t.Fatalf("Read-only working review emitted a write action: %+v", result.Action)
	}
	app.showPreparedGitChanges(nil, "main")
	check(file, nested, "src/file.txt", "nested", 1)
	write(nested, "src/file.txt", "nested newer")
	cmd, _ := app.handleGitReviewScreenAction(ui.Action{ID: gitreview.ActionRefresh, Payload: file.screen})
	if !complete(cmd) {
		t.Fatal("No refresh was scheduled")
	}
	check(file, nested, "src/file.txt", "nested newer", 1)
	cmd, _ = app.handleGitReviewScreenAction(ui.Action{ID: gitreview.ActionOpenAll, Payload: folder.screen})
	if !complete(cmd) {
		t.Fatal("No All changes load was scheduled")
	}
	check(app.activeGitReview(), nested, "", "nested newer", 2)
	if app.git.panel.Snapshot().RepositoryRoot != root {
		t.Fatal("Refreshing or opening All changes retargeted the panel")
	}

	// A nested file must not get a parent-LFS action, even after the read completes.
	path := filepath.Join(nested, "src", "file.txt")
	nestedMenu := &ui.ContextMenuState{Sections: []ui.ContextMenuSection{{SectionLabel: "Git", Items: []ui.ContextMenuItem{{Label: "Show changes"}}}}}
	app.openContextMenuState(tea.Mouse{}, nestedMenu)
	reply := app.readLFSMenu(nestedMenu, path)().(gitLFSMenuMsg)
	if reply.err != nil || reply.root != nested {
		t.Fatal(reply)
	}
	app.applyLFSMenu(reply)
	if len(nestedMenu.Sections[0].Items) != 1 {
		t.Fatal("offered LFS for a different worktree")
	}
	app.closeContextMenu()
	// Even an invoked stale staging action must not write in the parent.
	section, _ := app.explorerGitSection(filepath.Join(nested, "src", "file.txt"), false)
	checkedWrite := false
	for _, item := range section.Items {
		if item.Label != "Stage Changes" {
			continue
		}
		item.Action()
		msg := receive()
		if msg.root != nested || msg.expectedRoot != root || msg.write == nil {
			t.Fatalf("Staging did not preserve both the actual and expected repository: %+v", msg)
		}
		wrote := false
		msg.write = func() { wrote = true }
		app.Update(msg)
		if wrote {
			t.Fatal("Explorer admitted a write to the wrong repository")
		}
		checkedWrite = true
		break
	}
	if !checkedWrite {
		t.Fatal("Fixture did not exercise the nested row's stale panel action")
	}
	selection := app.selectGitRepository(nested)
	if selection == nil {
		t.Fatal("No repository selection was scheduled")
	}
	_, cmd = app.Update(selection())
	pumpGit(t, app, cmd)
	if app.git.panel.Snapshot().RepositoryRoot != nested || app.git.reviews[parent.tab] != parent || app.git.reviews[file.tab] != file {
		t.Fatal("Changing the panel repository closed or replaced a working review")
	}
	if app.git.reviewFollowsPanel(parent) || !app.git.reviewFollowsPanel(file) {
		t.Fatal("Working reviews did not follow only their own repository")
	}
}
