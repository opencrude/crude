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
	app.sourceControlTimeout = time.Second
	service := &heldGitComparison{GitService: app.ws.Git(), started: make(chan struct{}), joined: make(chan struct{})}
	app.ws = &preparationPort{Workspace: app.ws, service: service}
	snapshot, err := service.Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	app.git.panel.SetSnapshot(snapshot)
	app.toggleWorkspacePanel(termdock.PanelGit)
	read := app.prepareGitChanges()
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
	if next := app.prepareGitChangesIfVisible(); next != nil {
		t.Fatal("passive status delivery queued a comparison ahead of Stage all")
	}
	message := action().(sourceControlResultMsg)
	old := (<-result).(gitChangesPreparedMsg)
	app.applyGitChangesPrepared(old)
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
	app := gitSyncApp(t, newGitRepoFixture(t))
	app.width, app.height = 160, 44
	change := app.git.panel.Snapshot().Changes[0]
	pumpGit(t, app, app.openGitPanel(gitpanel.ModeChanges))
	pumpGit(t, app, app.openGitFileReview(change))
	var attempts atomic.Int32
	app.ws = &preparationPort{Workspace: app.ws, service: &preparationService{GitService: app.ws.Git(), compare: func(ctx context.Context, changes []gitrepo.Change) ([]gitrepo.ChangeComparison, error) {
		if attempts.Add(1) == 1 {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return []gitrepo.ChangeComparison{{Change: changes[0], Comparison: gitrepo.Comparison{Path: change.Path, Before: []byte("old\n"), After: []byte("fresh marker\n"), BeforePresent: true, AfterPresent: true, Fingerprint: "fresh"}}}, nil
	}}}
	app.sourceControlTimeout = 20 * time.Millisecond
	msg := app.prepareGitChanges()()
	app.applyGitChangesPrepared(msg.(gitChangesPreparedMsg))
	app.paintShellFrame()
	if text := bufferPlain(app.mainSurf.Buffer()); !strings.Contains(text, "timed out") ||
		strings.Contains(text, "deadline exceeded") || strings.Contains(text, "Preparing diff") {
		t.Fatalf("timeout not settled:\n%s", text)
	}
	app.applyGitChangesPrepared(app.prepareGitChanges()().(gitChangesPreparedMsg))
	app.paintShellFrame()
	if text := bufferPlain(app.mainSurf.Buffer()); !strings.Contains(text, "fresh marker") || strings.Contains(text, "timed out") {
		t.Fatalf("retry not installed:\n%s", text)
	}
	app.git.panel.SetSnapshot(gitDockSnapshot(app.ws.RootPath()))
	if cmd := app.prepareGitChanges(); cmd != nil {
		t.Fatal("clean state scheduled unnecessary comparison")
	}
	app.paintShellFrame()
	if text := bufferPlain(app.mainSurf.Buffer()); strings.Contains(text, "fresh marker") || strings.Contains(text, "Preparing diff") || !strings.Contains(text, "No changes under "+change.Path) {
		t.Fatalf("clean transition stale:\n%s", text)
	}
}

func TestGitPreparationSupersedesWithoutPublishingOldEvidence(t *testing.T) {
	app := newFullTestApp(t)
	change := gitrepo.Change{Path: "a.txt", Area: gitrepo.AreaWorking}
	app.git.panel.SetSnapshot(gitDockSnapshot(app.ws.RootPath(), change))
	app.git.prepareInFlight = true
	app.git.prepareGen = 1
	app.git.prepareCancel = func() {}
	app.prepareGitChanges()
	files := gitdiff.PrepareChanges([]gitrepo.ChangeComparison{{Change: change, Comparison: gitrepo.Comparison{Before: []byte("old"), After: []byte("stale")}}})
	app.applyGitChangesPrepared(gitChangesPreparedMsg{workspace: app.workspaces.switchGen.Load(), generation: 1, files: files})
	if len(app.git.panel.PreparedList()) != 0 {
		t.Fatal("superseded evidence became visible")
	}
}

func TestComparisonShutdownJoinsQueuedAndRunningWork(t *testing.T) {
	app := newFullTestApp(t)
	ctx, cancel := context.WithCancel(context.Background())
	var runs atomic.Int32
	command := app.comparisonCommand(cancel, func() tea.Msg { runs.Add(1); <-ctx.Done(); return nil })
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
	app.openGitFileReview(change)
	view := app.activeGitReview()
	view.screen.ShowChanges(gitdiff.PrepareChanges([]gitrepo.ChangeComparison{{Change: change, Comparison: gitrepo.Comparison{After: []byte("needle\n")}}}), "main")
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
	app.git.prepareGen = 5
	app.git.prepareInFlight = true
	cancelled := false
	app.git.prepareCancel = func() { cancelled = true }
	old := gitChangesPreparedMsg{workspace: app.workspaces.switchGen.Load(), generation: 5, files: gitdiff.PrepareChanges([]gitrepo.ChangeComparison{{Change: change, Comparison: gitrepo.Comparison{After: []byte("old workspace")}}})}
	app.beginWorkspaceSwitch()
	app.applyGitChangesPrepared(old)
	if !cancelled || app.git.prepareInFlight || len(app.git.panel.PreparedList()) != 0 {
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
