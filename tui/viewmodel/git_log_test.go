package viewmodel

import (
	"context"
	"strings"
	"testing"
	"time"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/screens/gitpanel"
	"crude/tui/screens/termdock"
	"crude/tui/ui"
)

func TestGitHistoryTracksFetchWithoutMovingHead(t *testing.T) {
	root := divergedClone(t, true)
	app := gitSyncApp(t, root)
	page := openTestGitLog(t, app)().(gitLogResultMsg)
	if page.err != nil {
		t.Fatal(page.err)
	}
	app.applyGitLogResult(page)
	app.paintShellFrame()
	paint := bufferPlain(app.mainSurf.Buffer())
	for _, label := range []string{"↑1", "↓1", "Local", "Incoming", "ours", "theirs"} {
		if !strings.Contains(paint, label) {
			t.Fatalf("missing %q:\n%s", label, paint)
		}
	}
	old := app.refreshGitLog()().(gitLogResultMsg)
	s := app.git.panel.Snapshot()
	s.Branches = append([]gitrepo.BranchSummary(nil), s.Branches...)
	for i := range s.Branches {
		if s.Branches[i].Name == s.Upstream {
			s.Branches[i].Tip = s.Head
		}
	}
	s.Ahead, s.Behind = 0, 0
	app.git.panel.SetSnapshot(s)
	next := app.syncGitLog()
	if next == nil {
		t.Fatal("tracking ref moved but History did not refresh")
	}
	app.applyGitLogResult(old)
	if len(app.git.log.entries) != 0 {
		t.Fatal("old comparison was accepted after a fetch")
	}
	app.applyGitLogResult(next().(gitLogResultMsg))
	app.paintShellFrame()
	if text := bufferPlain(app.mainSurf.Buffer()); !strings.Contains(text, "Synced") || strings.Contains(text, "theirs") {
		t.Fatalf("stale comparison after fetch:\n%s", text)
	}
}

func openTestGitLog(t *testing.T, app *App) tea.Cmd {
	t.Helper()
	app.toggleWorkspacePanel(termdock.PanelGit)
	app.git.panel.SetMode(gitpanel.ModeHistory)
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
	if _, handled := app.handleGitLogAction(ui.Action{ID: gitpanel.ActionLogFilters}); !handled || !app.overlayHost.IsOpen(gitLogFiltersOverlay) {
		t.Fatal("History filters did not open")
	}
	app.overlayHost.Close(gitLogFiltersOverlay)
	app.applyGitLogResult(read().(gitLogResultMsg))
	if commit, ok := app.git.panel.SelectedCommit(); !ok || commit.Subject != "later commit" {
		t.Fatalf("default History must start at the current tip: %+v", commit)
	}
	app.git.log.query.Message = "INITIAL"
	app.git.log.query.Path = "tracked.txt"
	filtered := app.refreshGitLog()().(gitLogResultMsg)
	if filtered.err != nil || len(filtered.page.Entries) != 1 {
		t.Fatalf("expected one case-insensitive, path-scoped match: %+v", filtered)
	}
	preview := app.applyGitLogResult(filtered)
	commit, ok := app.git.panel.SelectedCommit()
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
	log func(gitrepo.LogQuery) (gitrepo.LogPage, error)
}

func (s scriptedGitLog) Log(_ context.Context, query gitrepo.LogQuery) (gitrepo.LogPage, error) {
	return s.log(query)
}

func (s scriptedGitLog) CompareBranches(context.Context, gitrepo.BranchCompareQuery) (gitrepo.BranchComparison, error) {
	return gitrepo.BranchComparison{}, nil
}

func TestGitLogPagesRejectOldResults(t *testing.T) {
	root := newGitRepoFixture(t)
	app := gitSyncApp(t, root)
	snapshot := app.git.panel.Snapshot()
	entry := gitrepo.LogEntry{CommitSummary: snapshot.RecentCommits[0]}
	synthetic := gitrepo.LogEntry{Hash: "page-two", Subject: "More history"}
	app.git.repositoryService = scriptedGitLog{GitService: app.ws.Git(), log: func(query gitrepo.LogQuery) (gitrepo.LogPage, error) {
		if query.Ref != snapshot.Head || query.Limit != gitLogPageSize {
			t.Fatalf("pagination did not bind the observed HEAD and page size: %+v", query)
		}
		page := gitrepo.LogPage{RepositoryRoot: snapshot.RepositoryRoot}
		switch query.Offset {
		case 0:
			page.Entries, page.HasMore = []gitrepo.LogEntry{entry}, true
			page.NextOffset = 1
		case 1:
			page.Entries = []gitrepo.LogEntry{entry, synthetic}
			page.NextOffset = 3
		default:
			t.Fatalf("unexpected page offset: %+v", query)
		}
		return page, nil
	}}
	read := openTestGitLog(t, app)
	first := read().(gitLogResultMsg)
	app.applyGitLogResult(first)
	app.paintShellFrame()
	rows, _ := app.screenRectOf(gitpanel.HistoryID)
	_, more := app.Update(tea.MouseWheelMsg{X: rows.X + 2, Y: rows.Y, Button: tea.MouseWheelDown})
	if more == nil || app.git.log.cancel == nil {
		t.Fatal("scrolling at the end did not request another page")
	}
	app.applyGitLogResult(first)
	if app.git.log.offset != 1 || app.git.log.cancel == nil {
		t.Fatal("an old page replaced the active request")
	}
	runAppCommand(t, app, more)
	if app.git.log.offset != 3 || len(app.git.log.entries) != 2 || app.git.log.hasMore {
		t.Fatalf("append did not keep stable rows and advance by returned count: %+v", app.git.log)
	}
	if commit, ok := app.git.panel.SelectedCommit(); !ok || commit.Hash != entry.Hash {
		t.Fatalf("append moved selection away from the original commit: %+v", commit)
	}
	refresh := app.refreshGitLog()().(gitLogResultMsg)
	app.workspaces.switchGen.Add(1)
	app.applyGitLogResult(refresh)
	if len(app.git.log.entries) != 0 {
		t.Fatal("an old workspace refreshed the displayed history")
	}
	app.git.cancelLog()
}

func TestGitLogFilterValidatesPathAndDates(t *testing.T) {
	var query gitrepo.LogQuery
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
		commit, ok := app.git.panel.SelectedCommit()
		if !ok || app.git.panel.Mode() != gitpanel.ModeHistory || len(app.git.log.entries) != 1 || commit.Subject != choice.want {
			t.Fatalf("%s showed %+v, want only %s", choice.label, app.git.log.entries, choice.want)
		}
	}
}

func TestConnectedTrackingHistoryFollowsFetchedTip(t *testing.T) {
	root := divergedClone(t, false)
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, ""), root)
	app := shell.app
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return app.git.panel.Snapshot().TrackingTip() != "" })
	runAppCommand(t, app, app.openGitPanel(gitpanel.ModeHistory))
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return len(app.git.log.entries) == 2 })
	head := app.git.panel.Snapshot().Head
	syncGit(t, root, "fetch")
	runAppCommand(t, app, app.refreshSourceControl())
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return len(app.git.log.entries) == 3 })
	if app.git.panel.Snapshot().Head != head {
		t.Fatal("fetch moved the local branch")
	}
	for _, entry := range app.git.log.entries {
		if side := map[string]string{"ours": "local", "theirs": "incoming", "base": "shared"}[entry.Subject]; entry.Tracking != side || side == "" {
			t.Fatalf("wrong connected tracking label: %+v", entry)
		}
	}
}
