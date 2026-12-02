package viewmodel

import (
	"context"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/screens/gitpanel"
	"crude/tui/screens/termdock"
	"crude/tui/ui"
	"crude/workspace"
)

func openTestGitLog(t *testing.T, app *App) tea.Cmd {
	t.Helper()
	app.toggleWorkspacePanel(termdock.PanelGit)
	app.gitPanel.SetMode(gitpanel.ModeHistory)
	cmd, handled := app.handleGitLogAction(ui.Action{ID: gitpanel.ActionLogEnter})
	if !handled || cmd == nil {
		t.Fatal("entering History did not start a log read")
	}
	return cmd
}

func TestGitLogFilterOpensCommitEvidence(t *testing.T) {
	root := newGitRepoFixture(t)
	runGitFixture(t, root, "commit", "-am", "later commit")
	app := gitSyncApp(t, root)
	read := openTestGitLog(t, app)
	if _, handled := app.handleGitLogAction(ui.Action{ID: gitpanel.ActionLogFilters}); !handled || app.LastContextMenu == nil {
		t.Fatal("History filters did not open")
	}
	var search func()
	for _, item := range app.LastContextMenu.Sections[0].Items {
		if item.Label == "Search commit messages" {
			search = item.Action
			break
		}
	}
	if search == nil {
		t.Fatal("History filters lack message search")
	}
	search()
	if app.TextPrompt == nil || app.TextPrompt.Title != "Search commit messages" {
		t.Fatal("message search did not open the shared text prompt")
	}
	app.closeTextPrompt()
	app.applyGitLogResult(read().(gitLogResultMsg))
	if commit, ok := app.gitPanel.SelectedCommit(); !ok || commit.Subject != "later commit" {
		t.Fatalf("default History must start at the current tip: %+v", commit)
	}
	app.gitLog.query.Message = "INITIAL"
	app.gitLog.query.Path = "tracked.txt"
	filtered := app.refreshGitLog()().(gitLogResultMsg)
	if filtered.err != nil || len(filtered.page.Entries) != 1 {
		t.Fatalf("expected one case-insensitive, path-scoped match: %+v", filtered)
	}
	preview := app.applyGitLogResult(filtered)
	commit, ok := app.gitPanel.SelectedCommit()
	if !ok || commit.Subject != "initial" || preview == nil {
		t.Fatalf("filtered row was not selected for preview: %+v", commit)
	}
	msg := preview().(gitEvidenceMsg)
	if msg.err != nil || msg.evidence.Commit.Hash != commit.Hash || len(msg.files) == 0 {
		t.Fatalf("History preview did not use commit evidence: %+v", msg)
	}
	app.applyGitEvidence(msg)
	cmd, handled := app.handleGitPanelAction(ui.Action{ID: gitpanel.ActionOpenCommit, Payload: commit})
	if !handled || cmd == nil {
		t.Fatal("filtered commit could not open in the review tab")
	}
	opened := cmd().(gitEvidenceMsg)
	if opened.err != nil || opened.tab == 0 || opened.evidence.Commit.Hash != commit.Hash {
		t.Fatalf("review tab did not load the exact filtered commit: %+v", opened)
	}
}

type scriptedGitLog struct {
	shellport.GitService
	log func(workspace.GitLogQuery) (workspace.GitLogPage, error)
}

func (s scriptedGitLog) Log(_ context.Context, query workspace.GitLogQuery) (workspace.GitLogPage, error) {
	return s.log(query)
}

func (s scriptedGitLog) CompareBranches(context.Context, workspace.GitBranchCompareQuery) (workspace.GitBranchComparison, error) {
	return workspace.GitBranchComparison{}, nil
}

func TestGitLogPagesRejectOldResults(t *testing.T) {
	root := newGitRepoFixture(t)
	app := gitSyncApp(t, root)
	snapshot := app.gitPanel.Snapshot()
	entry := workspace.GitLogEntry{GitCommitSummary: snapshot.RecentCommits[0]}
	synthetic := workspace.GitLogEntry{GitCommitSummary: workspace.GitCommitSummary{Hash: "page-two", Subject: "More history"}}
	app.gitRepositoryService = scriptedGitLog{GitService: app.ws.Git(), log: func(query workspace.GitLogQuery) (workspace.GitLogPage, error) {
		if query.Ref != snapshot.Head || query.Limit != gitLogPageSize {
			t.Fatalf("pagination did not bind the observed HEAD and page size: %+v", query)
		}
		page := workspace.GitLogPage{RepositoryRoot: snapshot.RepositoryRoot}
		switch query.Offset {
		case 0:
			page.Entries, page.HasMore = []workspace.GitLogEntry{entry}, true
		case 1:
			page.Entries = []workspace.GitLogEntry{entry, synthetic}
		default:
			t.Fatalf("unexpected page offset: %+v", query)
		}
		return page, nil
	}}
	read := openTestGitLog(t, app)
	first := read().(gitLogResultMsg)
	app.applyGitLogResult(first)
	more, handled := app.handleGitLogAction(ui.Action{ID: gitpanel.ActionLogMore})
	if !handled || more == nil {
		t.Fatal("the first page did not enable More")
	}
	second := more().(gitLogResultMsg)
	app.applyGitLogResult(first)
	if app.gitLog.offset != 1 || app.gitLog.cancel == nil {
		t.Fatal("an old page replaced the active request")
	}
	app.applyGitLogResult(second)
	if app.gitLog.offset != 3 || len(app.gitLog.entries) != 2 || app.gitLog.hasMore {
		t.Fatalf("append did not keep stable rows and advance by returned count: %+v", app.gitLog)
	}
	if commit, ok := app.gitPanel.SelectedCommit(); !ok || commit.Hash != entry.Hash {
		t.Fatalf("append moved selection away from the original commit: %+v", commit)
	}
	refresh := app.refreshGitLog()().(gitLogResultMsg)
	app.workspaceSwitchGen.Add(1)
	app.applyGitLogResult(refresh)
	if len(app.gitLog.entries) != 0 {
		t.Fatal("an old workspace refreshed the displayed history")
	}
	app.cancelGitLog()
}

func TestGitLogFilterValidatesPathAndDates(t *testing.T) {
	var query workspace.GitLogQuery
	for _, value := range []string{"../outside", "dir/../other", "dir/.git/name", "/absolute"} {
		if err := setGitLogPath(&query, value); err == nil {
			t.Errorf("accepted %q as a repository path", value)
		}
	}
	if err := setGitLogPath(&query, "a folder/file*"); err != nil || query.Path != "a folder/file*" {
		t.Fatalf("a literal path must retain spaces and special characters: %q, %v", query.Path, err)
	}
	if err := setGitLogDate(&query, "2026-03-01", false); err != nil {
		t.Fatal(err)
	}
	if err := setGitLogDate(&query, "2026-02-28", true); err == nil {
		t.Fatal("accepted an end date before the start date")
	}
	if err := setGitLogDate(&query, "2026-03-01", true); err != nil || query.Until.Sub(query.Since) != 24*time.Hour-time.Second {
		t.Fatalf("the end date must include the final UTC second: %v, %v", query.Until, err)
	}
}

func TestGitIncomingOutgoingReaderShowsOnlyUnsharedCommits(t *testing.T) {
	root := divergedClone(t, true)
	app := gitSyncApp(t, root)
	messages := make(chan tea.Msg, 8)
	t.Cleanup(installDetachedMessageSinkForTest(app, func(msg tea.Msg) { messages <- msg }))
	for _, choice := range []struct{ label, want string }{{"Incoming commits", "theirs"}, {"Outgoing commits", "ours"}} {
		openRepoActionsForTest(t, app)
		item := findGitRefMenuItem(t, app, choice.label)
		app.closeContextMenu()
		item.Action()
		select {
		case result := <-messages:
			page := result.(gitLogResultMsg)
			if page.err != nil {
				t.Fatal(page.err)
			}
			app.applyGitLogResult(page)
		case <-time.After(5 * time.Second):
			t.Fatal("range history did not load")
		}
		commit, ok := app.gitPanel.SelectedCommit()
		if !ok || app.gitPanel.Mode() != gitpanel.ModeHistory || len(app.gitLog.entries) != 1 || commit.Subject != choice.want {
			t.Fatalf("%s showed %+v, want only %s", choice.label, app.gitLog.entries, choice.want)
		}
	}
}
