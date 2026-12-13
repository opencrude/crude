package viewmodel

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"crude/workspace/gitrepo"

	"crude/core/shellport"
	"crude/tui/screens/diffview"
	"crude/tui/screens/gitdiff"
	"crude/tui/screens/gitpanel"
	"crude/tui/screens/termdock"
	"crude/tui/ui"

	tea "charm.land/bubbletea/v2"
)

func TestGitPreparationFailureSettlesEveryWorkingView(t *testing.T) {
	app := gitSyncApp(t, newGitRepoFixture(t))
	app.width, app.height = 160, 44
	change := app.git.panel.Snapshot().Changes[0]
	app.ws = &preparationPort{Workspace: app.ws, service: &preparationService{GitService: app.ws.Git(),
		compare: func(context.Context, []gitrepo.Change) ([]gitrepo.ChangeComparison, error) {
			return nil, errors.New("repository read failed")
		}}}
	pumpGit(t, app, app.openGitPanel(gitpanel.ModeChanges))
	pumpGit(t, app, app.openGitFileReview(change))
	app.paintShellFrame()
	text := bufferPlain(app.mainSurf.Buffer())
	if strings.Contains(text, "Preparing diff") || strings.Contains(text, "Reading changes") ||
		strings.Contains(text, "repository read failed") || strings.Contains(text, "No changes under") ||
		!strings.Contains(text, "Could not read the file changes.") {
		t.Fatalf("failed preparation did not settle visibly:\n%s", text)
	}
}

type preparationPort struct {
	shellport.Workspace
	service shellport.GitService
}

func (p *preparationPort) EnsureGit() shellport.GitService { return p.service }
func (p *preparationPort) Git() shellport.GitService       { return p.service }

type preparationService struct {
	shellport.GitService
	compare func(context.Context, []gitrepo.Change) ([]gitrepo.ChangeComparison, error)
}

type heldGitComparison struct {
	shellport.GitService
	started chan struct{}
	joined  chan struct{}
	reads   atomic.Int32
}

func (s *heldGitComparison) CompareChanges(ctx context.Context, changes []gitrepo.Change) ([]gitrepo.ChangeComparison, error) {
	if s.reads.Add(1) == 1 {
		close(s.started)
		<-ctx.Done()
		close(s.joined)
		return nil, ctx.Err()
	}
	return s.GitService.CompareChanges(ctx, changes)
}

func (s *heldGitComparison) Stage(ctx context.Context, paths ...string) error {
	select {
	case <-s.joined:
		return s.GitService.Stage(ctx, paths...)
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestGitStageActionDoesNotWaitBehindObsoleteComparison(t *testing.T) {
	root := newGitRepoFixture(t)
	app := gitSyncApp(t, root)
	app.git.timeout = time.Second
	service := &heldGitComparison{GitService: app.ws.Git(), started: make(chan struct{}), joined: make(chan struct{})}
	app.ws = &preparationPort{Workspace: app.ws, service: service}
	snapshot, err := service.Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	app.git.panel.SetSnapshot(snapshot)
	app.toggleWorkspacePanel(termdock.PanelGit)
	app.git.changes.reset("")
	read := app.drainGitChanges()
	if read == nil {
		t.Fatal("the shown change list started no comparison")
	}
	result := make(chan tea.Msg, 1)
	go func() { result <- read() }()
	<-service.started
	action := app.stageGitChanges(snapshot.Changes)
	if action == nil {
		t.Fatal("Stage all did not start")
	}
	// A queued core status publication can arrive before the action completes.
	// It must not reinsert the same expensive comparison ahead of the action.
	app.presentGitSnapshot(snapshot)
	if next := app.drainGitChanges(); next != nil {
		t.Fatal("passive status delivery queued a comparison ahead of Stage all")
	}
	message := action().(sourceControlResultMsg)
	old := (<-result).(gitChangesLoadedMsg)
	app.applyGitChangesLoaded(old)
	if message.err != nil || len(message.snapshot.StagedPaths()) != 1 {
		t.Fatalf("obsolete comparison blocked the real index action: %+v", message)
	}
	app.applySourceControlResult(message)
	if app.git.panel.Snapshot().Changes[0].Area != gitrepo.AreaStaged {
		t.Fatal("real index update did not reach the panel")
	}
}

func (s *preparationService) CompareChanges(ctx context.Context, changes []gitrepo.Change) ([]gitrepo.ChangeComparison, error) {
	return s.compare(ctx, changes)
}

func TestGitPreparationTimeoutRetryAndCleanTransition(t *testing.T) {
	root := newGitRepoFixture(t)
	// A file written this instant gets a new revision on every read, which
	// retries a failed comparison at once. Settle it so the retry waits.
	settled := time.Now().Add(-time.Minute)
	if err := os.Chtimes(filepath.Join(root, "tracked.txt"), settled, settled); err != nil {
		t.Fatal(err)
	}
	app := gitSyncApp(t, root)
	app.width, app.height = 160, 44
	change := app.git.panel.Snapshot().Changes[0]
	var attempts atomic.Int32
	app.ws = &preparationPort{Workspace: app.ws, service: &preparationService{GitService: app.ws.Git(), compare: func(ctx context.Context, changes []gitrepo.Change) ([]gitrepo.ChangeComparison, error) {
		if attempts.Add(1) == 1 {
			return nil, context.DeadlineExceeded
		}
		return []gitrepo.ChangeComparison{{Change: changes[0], Comparison: gitrepo.Comparison{Path: change.Path, Before: []byte("old\n"), After: []byte("fresh marker\n"), BeforePresent: true, AfterPresent: true, Fingerprint: "fresh"}}}, nil
	}}}
	pumpGit(t, app, app.openGitPanel(gitpanel.ModeChanges))
	pumpGit(t, app, app.openGitFileReview(change))
	app.paintShellFrame()
	if text := bufferPlain(app.mainSurf.Buffer()); !strings.Contains(text, "timed out") ||
		strings.Contains(text, "deadline exceeded") || strings.Contains(text, "Preparing diff") {
		t.Fatalf("timeout not settled:\n%s", text)
	}
	// Passive status reads must not spin. An explicit refresh retries now,
	// even when all revisions are unchanged.
	if attempts.Load() != 1 || app.drainGitChanges() != nil {
		t.Fatalf("failed comparison retried at once: %d attempts", attempts.Load())
	}
	cmd, handled := app.handleGitPanelAction(ui.Action{ID: gitpanel.ActionRefresh})
	if !handled {
		t.Fatal("Refresh was not handled")
	}
	pumpGit(t, app, cmd)
	app.paintShellFrame()
	if text := bufferPlain(app.mainSurf.Buffer()); !strings.Contains(text, "fresh marker") || strings.Contains(text, "timed out") {
		t.Fatalf("retry not installed:\n%s", text)
	}
	app.git.panel.SetSnapshot(gitDockSnapshot(app.ws.RootPath()))
	if cmd := app.drainGitChanges(); cmd != nil {
		t.Fatal("clean state scheduled unnecessary comparison")
	}
	app.paintShellFrame()
	if text := bufferPlain(app.mainSurf.Buffer()); strings.Contains(text, "fresh marker") || strings.Contains(text, "Preparing diff") || !strings.Contains(text, "No changes under "+change.Path) {
		t.Fatalf("clean transition stale:\n%s", text)
	}
}

// A batch that finishes after its change moved on publishes nothing old: the
// file stays a placeholder until its current revision loads, and a batch with
// no listed revision left is cancelled.
func TestGitPreparationSupersedesWithoutPublishingOldEvidence(t *testing.T) {
	var l gitChangesLoader
	l.reset("/repo")
	first := gitrepo.Change{Path: "a.txt", AbsolutePath: "/repo/a.txt", Area: gitrepo.AreaWorking, Code: "M", Revision: "one"}
	l.sync(gitrepo.Snapshot{SourceID: "s", Sequence: 1, RepositoryRoot: "/repo", Changes: []gitrepo.Change{first}})
	picked, visible := l.pick([]string{gitdiff.ChangeKey(first)}, true)
	if len(picked) != 1 || !visible || picked[0] != first {
		t.Fatalf("picked %+v visible=%v", picked, visible)
	}
	cancelled := false
	batch := &gitChangesBatch{changes: picked, visible: true, cancel: func() { cancelled = true }}
	l.batch = batch
	second := first
	second.Revision = "two"
	l.sync(gitrepo.Snapshot{SourceID: "s", Sequence: 2, RepositoryRoot: "/repo", Changes: []gitrepo.Change{second}})
	if l.wanted(batch) {
		t.Fatal("a batch of an old revision is still wanted")
	}
	files := gitdiff.PrepareChanges([]gitrepo.ChangeComparison{{Change: first, Comparison: gitrepo.Comparison{Before: []byte("old"), After: []byte("stale")}}})
	l.apply(batch, files, time.Millisecond)
	if list := l.files; len(list) != 1 || !list[0].Pending() || list[0].Change != second {
		t.Fatalf("superseded evidence became visible: %+v", list)
	}
	l.cancelBatch()
	if !cancelled || l.batch != nil {
		t.Fatal("the obsolete batch kept running")
	}
}

func TestComparisonShutdownJoinsQueuedAndRunningWork(t *testing.T) {
	app := newFullTestApp(t)
	ctx, cancel := context.WithCancel(context.Background())
	var runs atomic.Int32
	command := app.comparison.command(cancel, func() tea.Msg { runs.Add(1); <-ctx.Done(); return nil })
	app.StopAsyncIO()
	command()
	if runs.Load() != 1 || len(app.comparison.work) != 0 {
		t.Fatal("queued work leaked or ran twice")
	}
}

func TestGitPreparationRealRepositoryReviewAndClean(t *testing.T) {
	root := newGitRepoFixture(t)
	app := gitSyncApp(t, root)
	app.width, app.height = 160, 44
	app.toggleWorkspacePanel(termdock.PanelGit)
	pumpGit(t, app, app.refreshSourceControl())
	if len(app.git.panel.PreparedList()) != 1 {
		t.Fatal("actual repository not prepared")
	}
	if err := os.WriteFile(filepath.Join(root, "tracked.txt"), []byte("one\n"), 0600); err != nil {
		t.Fatal(err)
	}
	pumpGit(t, app, app.refreshSourceControl())
	if len(app.git.panel.PreparedList()) != 0 {
		t.Fatal("clean repository retained previous diff")
	}
}

func TestComparisonSearchDeliveredThroughAppAfterFocusChangeAndClose(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 160, 44
	change := gitrepo.Change{Path: "a.txt", Area: gitrepo.AreaWorking, Code: "M"}
	app.git.panel.SetSnapshot(gitDockSnapshot(app.ws.RootPath(), change))
	app.openGitFileReview(change)
	view := app.activeGitReview()
	// The review follows the panel: its files come from the changes loader.
	listed := app.git.panel.Snapshot().Changes[0]
	publishPreparedGitChanges(t, app, gitdiff.PrepareChanges([]gitrepo.ChangeComparison{{Change: listed, Comparison: gitrepo.Comparison{After: []byte("needle\n")}}}))
	app.paintShellFrame()
	app.Update(tea.KeyPressMsg{Code: 'f', Mod: tea.ModCtrl})
	for _, r := range "needle" {
		app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	if command := view.screen.Document().SearchCommand(); command != nil {
		t.Fatal("App did not own search command delivery")
	}
	// The App owns the exact job's result even when its command was not executed
	// by this deterministic loop. Start a fresh query and feed its completion.
	view.screen.Document().SetQuery("needle")
	command := view.screen.Document().SearchCommand()
	result := command().(diffview.SearchReadyMsg)
	app.rootHost.Focus(ui.ComponentID("other"))
	app.Update(result)
	if view.screen.Document().SearchStatus() != "1 / 1 matches" {
		t.Fatal("focus change lost completion")
	}
	view.screen.Document().SetQuery("other")
	late := view.screen.Document().SearchCommand()()
	app.closeGitReview(view.tab)
	if late.(diffview.SearchReadyMsg).Apply() {
		t.Fatal("closed reader accepted search result")
	}
}

func TestGitPreparationWorkspaceBoundaryRejectsLateWork(t *testing.T) {
	app := newFullTestApp(t)
	change := gitrepo.Change{Path: "a.txt", Area: gitrepo.AreaWorking}
	app.git.panel.SetSnapshot(gitDockSnapshot(app.ws.RootPath(), change))
	listed := app.git.panel.Snapshot().Changes[0]
	l := &app.git.changes
	l.reset(app.ws.RootPath())
	l.sync(app.git.panel.Snapshot())
	cancelled := false
	l.generation = 5
	l.batch = &gitChangesBatch{generation: 5, changes: []gitrepo.Change{listed}, cancel: func() { cancelled = true }}
	old := gitChangesLoadedMsg{workspace: app.workspaces.switchGen.Load(), generation: 5, root: app.ws.RootPath(),
		files: gitdiff.PrepareChanges([]gitrepo.ChangeComparison{{Change: listed, Comparison: gitrepo.Comparison{After: []byte("old workspace")}}})}
	app.beginWorkspaceSwitch()
	app.applyGitChangesLoaded(old)
	if !cancelled || l.batch != nil || len(l.entries) != 0 || len(app.git.panel.PreparedList()) != 0 {
		t.Fatal("workspace boundary admitted old preparation or kept worker ownership")
	}
}

func TestGitHistoryPreviewDoesNotShareCommitTabSequence(t *testing.T) {
	app := newFullTestApp(t)
	commit := gitrepo.CommitSummary{Hash: strings.Repeat("a", 40), ShortHash: "aaaaaaa"}
	app.inspectGitCommit(commit)
	preview := app.git.previewSequence
	app.openGitCommitReview(gitrepo.CommitSummary{Hash: strings.Repeat("b", 40), ShortHash: "bbbbbbb"})
	app.applyGitEvidence(gitEvidenceMsg{workspace: app.workspaces.switchGen.Load(), sequence: preview, err: errors.New("preview failure marker")})
	if app.git.previewSequence == app.git.evidenceSequence {
		t.Fatal("commit tab reused preview sequence")
	}
	app.git.panel.SetMode(gitpanel.ModeHistory)
	app.toggleWorkspacePanel(termdock.PanelGit)
	// Completing the preview must settle its exact pending state even while a
	// different commit tab owns the newest request sequence.
	if app.git.evidenceCancel[0] != nil {
		t.Fatal("preview completion lost behind commit-tab request")
	}
}
