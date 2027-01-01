package viewmodel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/gitpanel"
	"crude/tui/ui"
	"crude/types/setting"
	"crude/workspace"
)

func TestConnectedGitFormatSelection(t *testing.T) {
	root := newGitRepoFixture(t)
	for _, file := range []string{"one.go", "other.go"} {
		if err := os.WriteFile(filepath.Join(root, file), []byte("package sample\nfunc  Run( ) {}\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	runGitFixture(t, root, "add", "one.go")
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, "", func(w *workspace.Workspace) {
		grantSemanticFixture(t, w)
		cfg := w.AppDefaults()
		cfg.Git.FormatBeforeCommit = new(true)
		cfg.LocalHistory = setting.LocalHistory{Enabled: "on"}
		w.SetAppDefaults(cfg)
	}), root)
	j := &gitJourney{t: t, root: root, shell: shell, app: shell.app}
	j.app.Update(tea.WindowSizeMsg{Width: 160, Height: 41})
	j.target()
	j.app.git.panel.SetMessage("Format one file")
	result := j.app.git.panel.HandleAction(ui.EventContext{}, ui.Action{ID: gitpanel.ActionCommit})
	if result.Action == nil {
		t.Fatal("commit button is unavailable")
	}
	j.run(j.app.handleHostAction(result.Action))
	if j.git("log", "-1", "--format=%s") != "initial" {
		t.Fatal("committed before review")
	}
	if _, ok := j.app.git.panel.CommitRequest(); !ok {
		t.Fatal("commit button still busy after formatting")
	}
	if got := j.git("show", ":one.go"); !strings.Contains(got, "func  Run") {
		t.Fatal("index changed: " + got)
	}
	for _, file := range []string{"one.go", "other.go"} {
		data, err := os.ReadFile(filepath.Join(root, file))
		if err != nil || strings.Contains(string(data), "func Run()") != (file == "one.go") {
			t.Fatalf("%s: %q, %v", file, data, err)
		}
	}
}

func TestConnectedWorktreeSetup(t *testing.T) {
	t.Setenv("CRUDE_SYNC_ROOT", t.TempDir())
	root := newGitRepoFixture(t)
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, "", func(w *workspace.Workspace) { grantSemanticFixture(t, w) }), root)
	j := &gitJourney{t: t, root: root, shell: shell, app: shell.app}
	j.app.Update(tea.WindowSizeMsg{Width: 160, Height: 41})
	target := j.target()
	j.app.newGitWorktree(target)
	submitGitForm(t, j.app, map[string]string{"branch": "check", "folder": "../check", "setup": "git tag setup-ran"})
	j.shows("Run in the new worktree: git tag setup-ran")
	j.answer("Create the branch check in ../check?", "Create worktree")
	j.until("setup finished", func() bool {
		return j.app.git.panel.RemoteBusy() == "" && strings.Contains(j.git("branch", "--list", "check"), "check")
	})
	if got := visualGitRead(t, filepath.Join(filepath.Dir(root), "check"), "tag", "--list", "setup-ran"); got != "setup-ran" {
		t.Fatal(got)
	}
}

func TestConnectedWorktreeSetupFailureKeepsCheckout(t *testing.T) {
	t.Setenv("CRUDE_SYNC_ROOT", t.TempDir())
	root := newGitRepoFixture(t)
	one := newRemoteJourneyShell(t, remoteJourneyRuntime(t, "", func(w *workspace.Workspace) { grantSemanticFixture(t, w) }), root)
	j := &gitJourney{t: t, root: root, app: one.app, shell: one}
	j.app.Update(tea.WindowSizeMsg{Width: 152, Height: 38})
	target := j.target()
	j.app.newGitWorktree(target)
	submitGitForm(t, j.app, map[string]string{"branch": "check", "folder": "../check", "setup": "git rev-parse --verify missing-ref"})
	j.answer("Create the branch check in ../check?", "Create worktree")
	j.until("setup failure", func() bool {
		for _, n := range j.app.ws.Status().Notifications(true) {
			if strings.Contains(n.Summary, "worktree was created, but setup failed") {
				if n.Summary != "The worktree was created, but setup failed. Open its terminal to check it." {
					t.Fatalf("diagnostic leaked into notification: %q", n.Summary)
				}
				if !strings.Contains(n.Detail, "exit status") {
					t.Fatalf("missing setup diagnostic: %q", n.Detail)
				}
				return true
			}
		}
		return false
	})
	if got := visualGitRead(t, filepath.Join(filepath.Dir(root), "check"), "branch", "--show-current"); got != "check" {
		t.Fatal(got)
	}
}

func TestFormatCompletionCannotReleaseAnotherJob(t *testing.T) {
	m := &App{}
	old := &formatJob{git: true}
	newer := &formatJob{}
	m.editor.projectFormatting = newer
	m.applyGitFormat(gitFormatResult{job: old})
	m.handleProjectFormatResult(projectFormatResultMsg{job: old})
	if !m.finishFormat(newer) || m.finishFormat(newer) {
		t.Fatal("old completion retired a different job or a result was consumed twice")
	}
}

func TestConnectedGitFormatGroupStopsBeforeFirstCommit(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var rows []gitGroupRow
	for _, name := range []string{"alpha", "beta"} {
		repo := gitGroupFixtureRepo(t, base, name)
		if err := os.WriteFile(filepath.Join(repo, "file.go"), []byte("package sample\nfunc  Run( ) {}\n"), 0600); err != nil {
			t.Fatal(err)
		}
		syncGit(t, repo, "add", "--", "file.go")
		rows = append(rows, gitGroupRow{root: repo, commitPaths: []string{"file.go"}})
	}
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, "", func(w *workspace.Workspace) {
		grantSemanticFixture(t, w)
		cfg := w.AppDefaults()
		cfg.Git.FormatBeforeCommit = new(true)
		cfg.LocalHistory = setting.LocalHistory{Enabled: "on"}
		w.SetAppDefaults(cfg)
	}), base)
	app := shell.app
	app.Update(tea.WindowSizeMsg{Width: 142, Height: 38})
	runAppCommand(t, app, app.refreshSourceControl())
	app.git.panel.SetMessage("Group draft")
	app.confirmGitGroup(gitGroupTarget{owner: app.workspaces.switchGen.Load(), generation: app.git.groupGen, repositoryGen: app.git.repositoryGen, kind: gitGroupCommit, message: "Group draft"}, rows)
	rowJourneyKey(t, app, tea.KeyLeft)
	rowJourneyKey(t, app, tea.KeyEnter)
	for _, row := range rows {
		data, err := os.ReadFile(filepath.Join(row.root, "file.go"))
		if err != nil || !strings.Contains(string(data), "func Run()") {
			t.Fatalf("%s: %q, %v", row.root, data, err)
		}
		if got := visualGitRead(t, row.root, "show", ":file.go"); !strings.Contains(got, "func  Run") {
			t.Fatal("changed index: " + got)
		}
		if got := visualGitRead(t, row.root, "log", "-1", "--format=%s"); got != "initial" {
			t.Fatal("committed before review")
		}
	}
	if app.git.panel.Message() != "Group draft" || app.git.panel.Writing() {
		t.Fatal("lost draft or did not finish formatting")
	}
}

func TestConnectedGitFormatStopsOnDraftChange(t *testing.T) {
	root := newGitRepoFixture(t)
	runGitFixture(t, root, "add", "tracked.txt")
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, "", func(w *workspace.Workspace) { grantSemanticFixture(t, w) }), root)
	app := shell.app
	j := &gitJourney{t: t, root: root, shell: shell, app: app}
	app.Update(tea.WindowSizeMsg{Width: 142, Height: 38})
	target := j.target()
	app.git.panel.SetMessage("First draft")
	req, ok := app.git.panel.CommitRequest()
	if !ok {
		t.Fatal("no staged file to commit")
	}
	cmd := app.formatGitFiles(target, req, func() tea.Cmd { t.Fatal("old draft reached commit"); return nil })
	if _, ready := app.git.panel.CommitRequest(); cmd == nil || app.editor.projectFormatting == nil || ready {
		t.Fatal("formatting must prevent another commit")
	}
	app.git.panel.SetMessage("Keep this edit")
	j.run(cmd)
	if _, ready := app.git.panel.CommitRequest(); !ready || app.editor.projectFormatting != nil || app.git.panel.Message() != "Keep this edit" || j.git("log", "-1", "--format=%s") != "initial" {
		t.Fatal("stale format result changed a draft or committed")
	}
}
