package viewmodel

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreclient"
	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/tui/screens/gitmerge"
	"crude/tui/screens/gitpanel"
	"crude/tui/ui"
	"crude/types/statuscenter"
	"crude/workspace/localhistory"
)

func syncGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=T", "-c", "user.email=t@example.test", "-c", "init.defaultBranch=main"}, args...)...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %s", args, out)
	}
}

func TestGitGroupUpdateOnlyFastForwardsCleanWorktrees(t *testing.T) {
	remote := t.TempDir()
	syncGit(t, remote, "init")
	syncGit(t, remote, "commit", "--allow-empty", "-m", "initial")
	root := t.TempDir()
	syncGit(t, root, "clone", remote, ".")
	service := gitrepo.New(root)
	syncGit(t, remote, "commit", "--allow-empty", "-m", "next")
	if err := fastForwardGitRepository(t.Context(), service); err != nil {
		t.Fatal(err)
	}
	snapshot, err := service.Snapshot(t.Context())
	if err != nil || len(snapshot.RecentCommits) == 0 || snapshot.RecentCommits[0].Subject != "next" {
		t.Fatalf("worktree did not advance: %+v, %v", snapshot, err)
	}
	dirty := filepath.Join(root, "untracked.txt")
	if err := os.WriteFile(dirty, []byte("keep this"), 0600); err != nil {
		t.Fatal(err)
	}
	syncGit(t, remote, "commit", "--allow-empty", "-m", "later")
	if err := fastForwardGitRepository(t.Context(), service); err == nil {
		t.Fatal("updated a dirty worktree")
	}
	after, err := service.Snapshot(t.Context())
	if err != nil || after.Head != snapshot.Head {
		t.Fatalf("dirty worktree changed HEAD: %+v, %v", after, err)
	}
	if err := os.Remove(dirty); err != nil {
		t.Fatal(err)
	}
	syncGit(t, root, "commit", "--allow-empty", "-m", "local only")
	beforeDiverged, err := service.Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := fastForwardGitRepository(t.Context(), service); err == nil {
		t.Fatal("updated a divergent branch")
	}
	afterDiverged, err := service.Snapshot(t.Context())
	if err != nil || afterDiverged.Head != beforeDiverged.Head || afterDiverged.Operation != "" {
		t.Fatalf("divergent worktree changed: %+v, %v", afterDiverged, err)
	}
}

// conflictingClones returns a clone one commit ahead of and one behind its
// origin, with a conflicting edit to app.txt on each side.
func conflictingClones(t *testing.T) string {
	t.Helper()
	return divergedClone(t, true)
}

// divergedClone builds the conflicting clone. Without fetched, the clone has
// not seen the origin's new commit: the user forgot to pull.
func divergedClone(t *testing.T, fetched bool) string {
	t.Helper()
	base := t.TempDir()
	origin, theirs, ours := filepath.Join(base, "origin.git"), filepath.Join(base, "theirs"), filepath.Join(base, "ours")
	syncGit(t, base, "init", "--bare", "-b", "main", origin)
	syncGit(t, base, "clone", origin, theirs)
	write := func(dir, text string) {
		if err := os.WriteFile(filepath.Join(dir, "app.txt"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(theirs, "top\nvalue = 1\nbottom\n")
	syncGit(t, theirs, "add", ".")
	syncGit(t, theirs, "commit", "-m", "base")
	syncGit(t, theirs, "push", "-u", "origin", "main")
	syncGit(t, base, "clone", origin, ours)
	for _, dir := range []string{theirs, ours} {
		syncGit(t, dir, "config", "user.name", "T")
		syncGit(t, dir, "config", "user.email", "t@example.test")
	}
	write(theirs, "top\nvalue = 2\nbottom\n")
	syncGit(t, theirs, "commit", "-am", "theirs")
	syncGit(t, theirs, "push")
	write(ours, "top\nvalue = 3\nbottom\n")
	syncGit(t, ours, "commit", "-am", "ours")
	if fetched {
		syncGit(t, ours, "fetch")
	}
	return ours
}

// pumpGit runs cmd and feeds only Git results back into the app, following
// their commands. Frame ticks and other timers are abandoned, not awaited.
func pumpGit(t *testing.T, app *App, cmd tea.Cmd) {
	t.Helper()
	queue := []tea.Cmd{cmd}
	for steps := 0; len(queue) > 0 && steps < 64; steps++ {
		next := queue[0]
		queue = queue[1:]
		if next == nil {
			continue
		}
		done := make(chan tea.Msg, 1)
		go func() { done <- next() }()
		var msg tea.Msg
		select {
		case msg = <-done:
		case <-time.After(5 * time.Second):
			continue
		}
		switch msg := msg.(type) {
		case tea.BatchMsg:
			queue = append(queue, msg...)
		case gitRepositorySelectedMsg, sourceControlResultMsg, gitChangesLoadedMsg, gitSyntaxMsg, gitReviewLoadedMsg, gitEvidenceMsg, gitConflictLoadedMsg, gitConflictSavedMsg, gitMergeDecisionMsg, gitMessageEditorMsg:
			_, follow := app.Update(msg)
			queue = append(queue, follow)
		}
	}
}

func gitSyncApp(t *testing.T, root string) *App {
	t.Helper()
	app := newFullTestApp(t)
	app.width, app.height = 160, 48
	ws := wsOf(app)
	ws.RootPath = root
	ws.Git = gitrepo.New(root)
	store, err := localhistory.Open(filepath.Join(t.TempDir(), "history"), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ws.LocalHistory = store
	pumpGit(t, app, app.refreshSourceControl())
	return app
}

// The panel shows the sync state; Pull stops on the conflict and opens the
// resolver; the conflict is decided with the keyboard, saved through the
// guarded writer, the merge completed and the result pushed.
func TestGitPullResolveCompletePushJourney(t *testing.T) {
	root := conflictingClones(t)
	app := gitSyncApp(t, root)
	pumpGit(t, app, app.toggleGitPanel())
	app.paintShellFrame()
	plain := bufferPlain(app.mainSurf.Buffer())
	for _, want := range []string{"Pull ↓1", "Push ↑1", "Fetch"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("status row lacks %q:\n%s", want, plain)
		}
	}

	cmd, handled := app.handleGitPanelAction(ui.Action{ID: gitpanel.ActionPull})
	if !handled || app.git.panel.RemoteBusy() != "Pull" {
		t.Fatalf("pull not started: handled=%v busy=%q", handled, app.git.panel.RemoteBusy())
	}
	pumpGit(t, app, cmd)
	if app.git.panel.RemoteBusy() != "" {
		t.Fatal("the busy label outlived the pull")
	}
	if !app.overlayHost.IsOpen(gitMergeOverlay) || app.git.merge == nil {
		t.Fatal("a conflicted pull did not open the resolver")
	}
	resolver := app.git.merge.resolver
	file, loaded := resolver.File()
	if !loaded || file.Path != "app.txt" || len(file.Conflicts()) != 1 {
		t.Fatalf("resolver file = %+v loaded=%v", file, loaded)
	}

	// Keys reach the resolver through the shell's real overlay routing.
	app.paintShellFrame()
	_, follow := app.Update(tea.KeyPressMsg{Code: '2', Text: "2"})
	pumpGit(t, app, follow)
	if got := resolver.Choices(); len(got) != 1 || got[0] != gitrepo.ChooseIncoming {
		t.Fatalf("choices after key 2 = %v", got)
	}
	_, follow = app.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	pumpGit(t, app, follow)
	if data, _ := os.ReadFile(filepath.Join(root, "app.txt")); string(data) != "top\nvalue = 2\nbottom\n" {
		t.Fatalf("resolved file = %q", data)
	}
	if conflicts := resolver.Conflicts(); len(conflicts) != 0 {
		t.Fatalf("still conflicted: %v", conflicts)
	}

	cmd, _ = app.handleGitPanelAction(ui.Action{ID: gitpanel.ActionContinueOperation})
	pumpGit(t, app, cmd)
	if snapshot := app.git.panel.Snapshot(); snapshot.Operation != "" || snapshot.Ahead != 2 {
		t.Fatalf("after completing: operation=%q ahead=%d", snapshot.Operation, snapshot.Ahead)
	}
	if app.overlayHost.IsOpen(gitMergeOverlay) {
		t.Fatal("the resolver outlived the merge")
	}
	cmd, _ = app.handleGitPanelAction(ui.Action{ID: gitpanel.ActionPush})
	pumpGit(t, app, cmd)
	if snapshot := app.git.panel.Snapshot(); snapshot.Ahead != 0 || snapshot.Behind != 0 {
		t.Fatalf("after push: ahead=%d behind=%d", snapshot.Ahead, snapshot.Behind)
	}
}

// Stop cancels a running remote command and the panel returns to idle; a
// later refresh cannot strand the busy label of an earlier command.
func TestGitRemoteStopAndRefreshNeverStrandTheBusyLabel(t *testing.T) {
	root := conflictingClones(t)
	app := gitSyncApp(t, root)
	pumpGit(t, app, app.toggleGitPanel())
	cmd := app.runGitRemote("Fetch", "Fetched", func(ctx context.Context, _ shellport.GitService) (gitrepo.SyncResult, error) {
		<-ctx.Done()
		return gitrepo.SyncResult{}, ctx.Err()
	})
	refresh := app.refreshSourceControl() // supersedes the read generation
	pumpGit(t, app, refresh)
	app.handleGitPanelAction(ui.Action{ID: gitpanel.ActionStopRemote})
	pumpGit(t, app, cmd)
	if busy := app.git.panel.RemoteBusy(); busy != "" {
		t.Fatalf("busy label stranded: %q", busy)
	}
	if app.git.readsInFlight != 0 {
		t.Fatalf("read slots leaked: %d", app.git.readsInFlight)
	}
}

func gitEditorDecision(t *testing.T, app *App, action string) tea.Cmd {
	t.Helper()
	window := app.overlayHost.Window(gitMessageEditorOverlay)
	if window == nil {
		t.Fatal("the message editor is not open")
	}
	editor := window.Content.(*ui.WindowFrameWidget).Body().(*gitpanel.MessageEditor)
	cmd := editor.HandleAction(ui.EventContext{}, ui.Action{ID: action}).Cmd
	if cmd == nil {
		t.Fatalf("the editor did not accept %s", action)
	}
	return cmd
}

func TestGitMessageEditorRejectsStaleDecisions(t *testing.T) {
	app := gitSyncApp(t, conflictingClones(t))
	app.git.panel.SetMessage("Keep this draft")
	app.openGitMessageEditor("Old text")
	old := gitEditorDecision(t, app, gitpanel.ActionMessageSave)
	app.overlayHost.Close(gitMessageEditorOverlay)
	app.openGitMessageEditor("Replacement")
	pumpGit(t, app, old)
	if !app.overlayHost.IsOpen(gitMessageEditorOverlay) || app.git.panel.Message() != "Keep this draft" {
		t.Fatal("the old editor displaced the new one")
	}
	late := gitEditorDecision(t, app, gitpanel.ActionMessageSave)
	app.workspaces.switchGen.Add(1)
	pumpGit(t, app, late)
	if app.git.panel.Message() != "Keep this draft" {
		t.Fatal("the previous workspace changed this draft")
	}
}

// The full message editor edits a copy: Cancel keeps the panel draft, Save
// replaces it.
func TestGitMessageEditorSavesOrCancels(t *testing.T) {
	root := conflictingClones(t)
	app := gitSyncApp(t, root)
	app.git.panel.SetMessage("Draft subject")
	app.openGitMessageEditor(app.git.panel.Message())
	if !app.overlayHost.IsOpen(gitMessageEditorOverlay) {
		t.Fatal("editor did not open")
	}
	pumpGit(t, app, gitEditorDecision(t, app, gitpanel.ActionMessageCancel))
	if app.git.panel.Message() != "Draft subject" || app.overlayHost.IsOpen(gitMessageEditorOverlay) {
		t.Fatalf("cancel changed the draft to %q", app.git.panel.Message())
	}
	app.openGitMessageEditor("Refine sync\n\nExplain the change.")
	pumpGit(t, app, gitEditorDecision(t, app, gitpanel.ActionMessageSave))
	if app.git.panel.Message() != "Refine sync\n\nExplain the change." {
		t.Fatalf("save did not replace the draft: %q", app.git.panel.Message())
	}
	_ = gitmerge.DecideSave
}

// The user forgot to pull and pressed Push. The status row, the notification
// and the Pull button must explain the failure and the next step, and the
// status row must keep the reason after the refresh that follows the push.
func TestGitPushRejectedForMissingCommitsTellsTheUserToPull(t *testing.T) {
	root := divergedClone(t, false)
	app := gitSyncApp(t, root)
	pumpGit(t, app, app.toggleGitPanel())
	app.paintShellFrame()
	if plain := bufferPlain(app.mainSurf.Buffer()); !strings.Contains(plain, "Push ↑1") || strings.Contains(plain, "Pull ↓") {
		t.Fatalf("fixture: the panel must not know about the remote commit yet:\n%s", plain)
	}
	cmd, handled := app.handleGitPanelAction(ui.Action{ID: gitpanel.ActionPush})
	if !handled || cmd == nil {
		t.Fatal("Push did not start")
	}
	pumpGit(t, app, cmd)
	const want = "Push failed. The remote branch has commits that your branch does not have. Pull, then push again."
	if got := app.git.panel.RemoteError(); got != want {
		t.Fatalf("panel failure = %q, want %q", got, want)
	}
	app.paintShellFrame()
	plain := bufferPlain(app.mainSurf.Buffer())
	// The docked status row is narrow: it shows the whole first sentence, not
	// a cut one; the notification below carries the reason and next step.
	if !strings.Contains(plain, ui.ErrorIcon.ForFont(app.rootHost.Tokens().NerdFont())+" Push failed.") || strings.Contains(plain, "Push failed. Th…") {
		t.Fatalf("the status row does not show that Push failed:\n%s", plain)
	}
	if !strings.Contains(plain, "Pull ↓1") {
		t.Fatalf("Pull does not show the commit that the push needs first:\n%s", plain)
	}
	var notice *statuscenter.NotificationRecord
	for _, record := range app.ws.Status().Notifications(false) {
		if record.Severity == statuscenter.SeverityError && strings.HasPrefix(record.Summary, "Push failed.") {
			notice = &record
		}
	}
	if notice == nil || notice.Summary != want || !strings.Contains(notice.Detail, "[rejected]") || strings.Contains(notice.Summary, "\n") {
		t.Fatalf("notification = %+v", notice)
	}
	// Pull clears the failure as soon as it starts.
	cmd, _ = app.handleGitPanelAction(ui.Action{ID: gitpanel.ActionPull})
	if app.git.panel.RemoteError() != "" {
		t.Fatal("the old push failure outlived the next remote command")
	}
	pumpGit(t, app, cmd)
}

// A mutation superseded by a refresh still releases its read slot; a leaked
// slot stopped silent reconciliation for the rest of the session.
func TestSupersededGitMutationReleasesItsReadSlot(t *testing.T) {
	root := conflictingClones(t)
	app := gitSyncApp(t, root)
	mutation := app.sourceControlMutation("Staged", nil, func(context.Context, shellport.GitService) error { return nil })
	refresh := app.refreshSourceControl()
	pumpGit(t, app, refresh)
	pumpGit(t, app, mutation)
	if app.git.readsInFlight != 0 {
		t.Fatalf("read slots leaked: %d", app.git.readsInFlight)
	}
	if !app.gitSnapshotReady(time.Now().Add(time.Hour)) && app.gitSnapshotDue(time.Now().Add(time.Hour)) {
		t.Fatal("silent reconciliation stays blocked")
	}
}

type heldGitPush struct {
	shellport.GitService
	entered chan context.Context
}

func (s *heldGitPush) Push(ctx context.Context) error {
	s.entered <- ctx
	<-ctx.Done()
	return ctx.Err()
}

func TestGitUserPushHasNoDeadlineAndStopCancelsIt(t *testing.T) {
	app := gitSyncApp(t, newGitRepoFixture(t))
	service := &heldGitPush{GitService: app.ws.Git(), entered: make(chan context.Context, 1)}
	app.ws = &preparationPort{Workspace: app.ws, service: service}
	t.Cleanup(app.git.cancelRemote)
	pumpGit(t, app, app.openGitPanel(gitpanel.ModeChanges))
	cmd, handled := app.handleGitPanelAction(ui.Action{ID: gitpanel.ActionPush})
	if !handled || cmd == nil {
		t.Fatal("Push did not start")
	}
	result := make(chan tea.Msg, 1)
	go func() { result <- cmd() }()
	var ctx context.Context
	select {
	case ctx = <-service.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("Push did not reach the Git service")
	}
	if _, deadline := ctx.Deadline(); deadline {
		t.Fatal("a user-started push received a deadline before Stop")
	}
	app.paintShellFrame()
	if plain := bufferPlain(app.mainSurf.Buffer()); !strings.Contains(plain, "Stop") {
		t.Fatalf("a running push did not show Stop:\n%s", plain)
	}
	if _, handled := app.handleGitPanelAction(ui.Action{ID: gitpanel.ActionStopRemote}); !handled {
		t.Fatal("Stop was not handled")
	}
	select {
	case message := <-result:
		stopped, ok := message.(sourceControlResultMsg)
		if !ok || !errors.Is(stopped.err, context.Canceled) {
			t.Fatalf("Stop result = %+v", message)
		}
		_, command := app.Update(stopped)
		pumpGit(t, app, command)
	case <-time.After(3 * time.Second):
		t.Fatal("the Push command did not stop")
	}
	if app.git.panel.RemoteBusy() != "" || app.git.panel.RemoteError() != "" || app.issues.owner != nil {
		t.Fatal("a stopped push left the panel busy or was reported as a failure")
	}
}

type gitPushResultService struct {
	shellport.GitService
	result error
	calls  int
}

func (s *gitPushResultService) Push(context.Context) error {
	s.calls++
	return s.result
}

func TestGitPushKeepsOriginalOutcomeWhenReceiptCleanupFails(t *testing.T) {
	for _, tc := range []struct {
		name      string
		known     bool
		fault     *coreprotocol.Fault
		cause     error
		operation statuscenter.OperationState
		inline    string
	}{
		{"unknown", false, nil, context.Canceled, statuscenter.OperationFailed, "Push outcome unknown."},
		{"success", true, nil, &coreprotocol.Fault{Code: "cleanup_failed", Message: "the release failed"}, statuscenter.OperationSucceeded, ""},
		{"refusal", true, &coreprotocol.Fault{Code: "service_failed", Message: "Push failed. The hook refused the push."}, context.Canceled, statuscenter.OperationFailed, "The hook refused the push."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := gitSyncApp(t, newGitRepoFixture(t))
			status := wsOf(app).Status
			service := &gitPushResultService{GitService: app.ws.Git(), result: &coreclient.UncertainError{RequestID: "test-request", ResultKnown: tc.known, ResultFault: tc.fault, Cause: tc.cause}}
			app.ws = &preparationPort{Workspace: app.ws, service: service}
			cmd, handled := app.handleGitPanelAction(ui.Action{ID: gitpanel.ActionPush})
			if !handled || cmd == nil {
				t.Fatal("Push did not start")
			}
			pumpGit(t, app, cmd)
			if got := app.git.panel.RemoteError(); !strings.Contains(got, tc.inline) || (tc.inline == "" && got != "") || strings.Contains(got, "test-request") {
				t.Fatalf("Git panel outcome = %q, want %q without the request ID", got, tc.inline)
			}
			if service.calls != 1 || app.git.panel.RemoteBusy() != "" {
				t.Fatal("the push replayed or did not settle")
			}
			for _, operation := range status.Operations() {
				if operation.Label == "Push" {
					if operation.State != tc.operation {
						t.Fatalf("Push state = %q, want %q", operation.State, tc.operation)
					}
					return
				}
			}
			t.Fatal("Push did not record an outcome")
		})
	}
}

func TestGitMergeMenuUsesThePressedChange(t *testing.T) {
	root := conflictingClones(t)
	app := gitSyncApp(t, root)
	app.Update(tea.WindowSizeMsg{Width: 152, Height: 38})
	pumpGit(t, app, app.toggleGitPanel())
	cmd, handled := app.handleGitPanelAction(ui.Action{ID: gitpanel.ActionPull})
	if !handled {
		t.Fatal("pull unavailable")
	}
	pumpGit(t, app, cmd)
	x, y, ok := presentedTextAt(app, "Choose a side")
	if !ok {
		t.Fatal("missing result")
	}
	rowJourneyClick(t, app, x+2, y, tea.MouseRight)
	if app.LastContextMenu == nil {
		t.Fatal("no menu over the conflict")
	}
	resolver := app.git.merge.resolver
	if resolver.Choices()[0] != gitrepo.ChooseNone {
		t.Fatal("opening a menu changed the result")
	}
	pick := menuItem(t, app.LastContextMenu, "Keep incoming")
	app.closeContextMenu()
	pick.Action()
	if resolver.Choices()[0] != gitrepo.ChooseIncoming {
		t.Fatal("no choice")
	}
	if data, err := os.ReadFile(filepath.Join(root, "app.txt")); err != nil || !strings.Contains(string(data), "<<<<<<<") {
		t.Fatal("menu wrote the file before Resolve file")
	}
	x, y, ok = presentedTextAt(app, "value = 2")
	if !ok {
		t.Fatal("missing chosen text")
	}
	rowJourneyClick(t, app, x, y, tea.MouseRight)
	if app.LastContextMenu == nil {
		t.Fatal("cannot revise a choice")
	}
	clearChoice := menuItem(t, app.LastContextMenu, "Clear choice")
	app.closeContextMenu()
	app.closeGitMergeDialog()
	clearChoice.Action()
	if resolver.Choices()[0] != gitrepo.ChooseIncoming {
		t.Fatal("stale menu changed a closed review")
	}
}
