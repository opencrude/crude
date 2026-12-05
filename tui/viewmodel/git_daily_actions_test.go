package viewmodel

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/internal/clipboard"
	"crude/tui/screens/gitpanel"
	"crude/types/setting"
	"crude/workspace"
)

func TestConnectedGitClipboardPatchNeedsKeyboardConfirmation(t *testing.T) {
	root := gitGroupFixtureRepo(t, t.TempDir(), "billing")
	file := filepath.Join(root, "terms.txt")
	if err := os.WriteFile(file, []byte("30 days\n"), 0600); err != nil {
		t.Fatal(err)
	}
	syncGit(t, root, "add", "terms.txt")
	syncGit(t, root, "commit", "-m", "Set payment terms")
	rt := remoteJourneyRuntime(t, "", func(ws *workspace.Workspace) {
		ws.SetAppDefaults(setting.App{LocalHistory: setting.LocalHistory{Enabled: "on"}})
	})
	shell := newRemoteJourneyShell(t, rt, root)
	m := shell.app
	runAppCommand(t, m, m.openGitPanel(gitpanel.ModeChanges))
	t.Cleanup(installDetachedMessageSinkForTest(m, func(msg tea.Msg) { shell.fifo <- msg }))
	t.Cleanup(installAsyncClipboardBackendForTest(m, clipboardAsyncBackend{read: func(clipboard.Format) []byte {
		return []byte("--- a/terms.txt\n+++ b/terms.txt\n@@ -1 +1 @@\n-30 days\n+15 days\n")
	}}))
	open := func() {
		t.Helper()
		openRepoActionsForTest(t, m)
		item := findGitRefMenuItem(t, m, "Apply patch from clipboard…")
		m.closeContextMenu()
		item.Action()
		remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return m.overlayHost.IsOpen(gitPatchConfirmOverlay) })
	}
	open()
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter}) // Safe default.
	if b, err := os.ReadFile(file); err != nil || string(b) != "30 days\n" || m.overlayHost.IsOpen(gitPatchConfirmOverlay) {
		t.Fatal("Cancel did not close the prompt and leave the file unchanged")
	}
	open()
	m.Update(tea.KeyPressMsg{Code: tea.KeyLeft})
	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, m, cmd)
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		b, _ := os.ReadFile(file)
		return string(b) == "15 days\n"
	})
	syncGit(t, root, "diff", "--cached", "--quiet")
}

func TestGitIgnoreFromFilesRequiresConfirmation(t *testing.T) {
	root := gitGroupFixtureRepo(t, t.TempDir(), "project")
	name := "cache[1].log"
	file := filepath.Join(root, name)
	if err := os.WriteFile(file, []byte("do not remove"), 0600); err != nil {
		t.Fatal(err)
	}
	m := gitSyncApp(t, root)
	results := make(chan tea.Msg, 16)
	t.Cleanup(installDetachedMessageSinkForTest(m, func(msg tea.Msg) { results <- msg }))
	open := func() {
		t.Helper()
		section, ok := m.explorerGitSection(file, false)
		if !ok {
			t.Fatal("no Git actions")
		}
		for _, item := range section.Items {
			if item.Label != "Add to .gitignore…" {
				continue
			}
			item.Action()
			timer := time.NewTimer(5 * time.Second)
			defer timer.Stop()
			for !m.overlayHost.IsOpen(gitIgnoreOverlay) {
				select {
				case msg := <-results:
					_, cmd := m.Update(msg)
					runAppCommand(t, m, cmd)
				case <-timer.C:
					t.Fatal("ignore confirmation did not open")
				}
			}
			return
		}
		t.Fatal("untracked file has no Ignore action")
	}
	open()
	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	runAppCommand(t, m, cmd)
	if _, err := os.Stat(filepath.Join(root, ".gitignore")); !os.IsNotExist(err) {
		t.Fatal("Cancel wrote an ignore file")
	}
	open()
	m.Update(tea.KeyPressMsg{Code: tea.KeyLeft})
	_, cmd = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, m, cmd)
	if data, err := os.ReadFile(filepath.Join(root, ".gitignore")); err != nil || string(data) != "/cache\\[1\\].log\n" {
		t.Fatalf("ignore rule %q: %v", data, err)
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != "do not remove" {
		t.Fatal("lost file")
	}
}

func TestGitPushLeaseJourneyRequiresExactDestination(t *testing.T) {
	root := divergedClone(t, true)
	syncGit(t, root, "switch", "-c", "topic")
	syncGit(t, root, "push", "origin", "refs/remotes/origin/main:refs/heads/topic")
	syncGit(t, root, "fetch", "origin")
	app := gitSyncApp(t, root)
	results := make(chan tea.Msg, 16)
	t.Cleanup(installDetachedMessageSinkForTest(app, func(msg tea.Msg) { results <- msg }))
	receive := func() tea.Msg {
		t.Helper()
		select {
		case msg := <-results:
			return msg
		case <-time.After(8 * time.Second):
			t.Fatal("no push review result")
			return nil
		}
	}
	choose := func(label string) {
		t.Helper()
		item := findGitRefMenuItem(t, app, label)
		if item.Disabled || item.Action == nil {
			t.Fatalf("unavailable: %s", label)
		}
		app.closeContextMenu()
		item.Action()
	}
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", root}, args...)...).Output()
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	before := git("ls-remote", "origin", "refs/heads/topic")
	openRepoActionsForTest(t, app)
	choose("Review push…")
	app.Update(receive())
	choose("origin/topic")
	app.Update(receive())
	choose("Review force-with-lease…")
	app.Update(receive())
	choose("Confirm force-with-lease…")
	if app.TextPrompt == nil {
		t.Fatal("no typed push confirmation")
	}
	app.TextPrompt.Edit.SetValue("topic")
	app.handleTextPromptInput(tea.KeyPressMsg{Code: tea.KeyEnter})
	if app.TextPrompt == nil || app.TextPrompt.Error == "" || before != git("ls-remote", "origin", "refs/heads/topic") {
		t.Fatal("inexact confirmation admitted a push")
	}
	app.TextPrompt.Edit.SetValue("origin/topic")
	app.handleTextPromptInput(tea.KeyPressMsg{Code: tea.KeyEnter})
	result := receive().(sourceControlResultMsg)
	if !result.completed || result.err != nil {
		t.Fatalf("push: %v", result.err)
	}
	want := gitGroupFixtureSnapshot(t, root).Head + "\trefs/heads/topic\n"
	if got := git("ls-remote", "origin", "refs/heads/topic"); got != want {
		t.Fatalf("remote = %q, want %q", got, want)
	}
}

func TestGitUndoFromHistoryKeepsOriginalCommit(t *testing.T) {
	root := gitGroupFixtureRepo(t, t.TempDir(), "project")
	syncGit(t, root, "commit", "--allow-empty", "-m", "local change")
	m := gitSyncApp(t, root)
	head := m.git.panel.Snapshot().Head
	results := make(chan tea.Msg, 8)
	t.Cleanup(installDetachedMessageSinkForTest(m, func(msg tea.Msg) { results <- msg }))
	runAppCommand(t, m, openTestGitLog(t, m))
	m.paintShellFrame()
	m.rootHost.Focus(gitpanel.HistoryID)
	m.Update(tea.KeyPressMsg{Code: tea.KeyF10, Mod: tea.ModShift})
	item := findGitRefMenuItem(t, m, "Undo last commit…")
	m.closeContextMenu()
	item.Action()
	select {
	case msg := <-results:
		m.Update(msg)
	case <-time.After(5 * time.Second):
		t.Fatal("undo preview did not arrive")
	}
	if !m.overlayHost.IsOpen(gitCommitActionOverlay) {
		t.Fatal("missing confirmation")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyLeft})
	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, m, cmd)
	s := gitGroupFixtureSnapshot(t, root)
	if s.Head == head || gitGroupBranchTip(s, "recovery/undo-"+head[:12]) != head {
		t.Fatal("no recoverable undo")
	}
}

func TestGitGroupUpdateRestoresTrackedEditsOnlyWhenChosen(t *testing.T) {
	origin := gitGroupFixtureRepo(t, t.TempDir(), "origin")
	write := func(root, name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(origin, "notes", "original\n")
	syncGit(t, origin, "add", ".")
	syncGit(t, origin, "commit", "-m", "notes")
	root := t.TempDir()
	a := filepath.Join(root, "alpha")
	b := filepath.Join(root, "beta")
	for _, dest := range []string{a, b} {
		syncGit(t, root, "clone", origin, dest)
		syncGit(t, dest, "config", "user.name", "T")
		syncGit(t, dest, "config", "user.email", "t@example.invalid")
	}
	write(a, "notes", "private\n")
	write(origin, "release", "incoming")
	syncGit(t, origin, "add", "release")
	syncGit(t, origin, "commit", "-m", "incoming")
	app := gitSyncApp(t, root)
	choose, load, confirm := gitGroupJourney(t, app)
	openRepoActionsForTest(t, app)
	choose("Update repositories…")
	choose("[ ] alpha")
	choose("Continue with 1 repository…")
	if msg := load(); msg.rows[0].err == nil {
		t.Fatal("default update accepted dirty worktree")
	}
	choose("Update method…")
	choose("Rebase and restore local edits")
	if msg := load(); msg.rows[0].err != nil {
		t.Fatal(msg.rows[0].err)
	}
	choose("Update selected repositories…")
	if msg := confirm(); msg.outcomes[0].err != nil {
		t.Fatal(msg.outcomes[0].err)
	}
	if s := gitGroupFixtureSnapshot(t, a); s.Head != gitGroupFixtureSnapshot(t, origin).Head || s.Operation != "" {
		t.Fatal("selected worktree did not finish update")
	}
	if data, err := os.ReadFile(filepath.Join(a, "notes")); err != nil || string(data) != "private\n" {
		t.Fatal("tracked edits not restored")
	}
	if _, err := os.Stat(filepath.Join(b, "release")); !os.IsNotExist(err) {
		t.Fatal("unselected worktree changed")
	}
}
