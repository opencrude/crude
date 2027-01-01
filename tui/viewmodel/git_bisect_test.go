package viewmodel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/workspace"
)

func TestConnectedRegressionSearch(t *testing.T) {
	root := newGitRepoFixture(t)
	for i := 1; i <= 5; i++ {
		if i == 3 {
			gitJourneyCommit(t, root, "Broke the build", "broken.txt=bad")
		} else {
			gitJourneyCommit(t, root, "More work", "a.txt="+strings.Repeat("a", i))
		}
	}
	before := visualGitRead(t, root, "rev-parse", "HEAD")
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, "", func(w *workspace.Workspace) { grantSemanticFixture(t, w) }), root)
	j := &gitJourney{t: t, root: root, shell: shell, app: shell.app}
	j.app.Update(tea.WindowSizeMsg{Width: 160, Height: 41})
	j.until("repository", func() bool { return j.app.git.panel.Snapshot().Head == before })
	c := j.history("initial")
	menuItem(t, j.app.gitCommitMenu(c), "Find the first broken commit…").Action()
	submitGitForm(t, j.app, map[string]string{})
	j.until("first test", func() bool {
		return j.app.LastContextMenu != nil && strings.HasPrefix(j.app.LastContextMenu.Title, "Test ")
	})
	j.pick(j.app.LastContextMenu.Title, "Run a test…")
	if j.app.TextPrompt == nil {
		t.Fatal("no test prompt")
	}
	// A successful test means good. Here the absence of the marker is success.
	j.app.TextPrompt.Edit.SetValue("git diff --exit-code " + c.Hash + " -- broken.txt")
	j.app.handleTextPromptInput(tea.KeyPressMsg{Code: tea.KeyEnter})
	j.answer("Run this program on the selected revisions?", "Test until found")
	j.until("first broken revision", func() bool {
		return j.app.LastContextMenu != nil && j.app.LastContextMenu.Title == "First broken commit"
	})
	j.shows("Broke the build")
	j.app.closeContextMenu()
	target, _ := j.app.gitRefTargetNow()
	j.run(j.app.resumeGitSearch(target))
	j.pick("First broken commit", "End search…")
	j.answer("Remove the test worktree?", "End search")
	j.until("end search", func() bool { return j.app.git.panel.RemoteBusy() == "" })
	if j.git("rev-parse", "HEAD") != before || strings.Count(j.git("worktree", "list", "--porcelain"), "worktree ") != 1 {
		t.Fatal("source checkout changed or a test folder remains")
	}
	if _, err := os.Stat(filepath.Join(root, "broken.txt")); err != nil {
		t.Fatal(err)
	}
}
