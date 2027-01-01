package viewmodel

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/screens/gitdiff"
	"crude/tui/screens/gitpanel"
	"crude/tui/screens/termdock"
	"crude/tui/ui"
	"crude/tui/window"
	"crude/tui/wm"
	"crude/types/insight"
	"crude/types/statuscenter"
	"crude/types/usertext"
)

type gitDiscardPreviewMsg struct {
	generation uint64
	sequence   uint64
	change     gitrepo.Change
	preview    gitrepo.DiscardPreview
	err        error
}

const defaultSourceControlTimeout = 30 * time.Second

type sourceControlResultMsg struct {
	tagChange *gitTagChange
	gen       uint64
	snapshot  gitrepo.Snapshot
	err       error
	notice    string
	// commit is the request a successful commit completes, so the panel
	// clears only the draft that was actually committed.
	commit          *gitpanel.CommitRequest
	pushAfterCommit bool
	// Mutation outcome is independent of its following status read. A newer
	// refresh may supersede evidence, never whether an accepted action worked.
	mutation  bool
	completed bool
	// repositories are other worktrees that the mutation changed. Their rows
	// in every repository's Changes are read again when it settles.
	repositories []string
	// ask opens the question that a refused action needs, in place of an
	// error.
	ask func()
	// silent marks a watcher-driven reconciliation. Nobody asked for it, so it
	// never sets the panel's loading state, records a status operation, notifies
	// a failure, or touches the commit field.
	silent bool
	// pull is what a pull brought.
	pull gitrepo.Pull
	// remoteSeq identifies a fetch, pull, push or merge (runGitRemote); its
	// completion is matched by sequence and workspace, not by read generation.
	remoteSeq    uint64
	workspaceGen uint64
	remoteLabel  string
	conflicts    []string
}

func (g *gitFeature) sourceControlContext() (context.Context, context.CancelFunc) {
	timeout := g.timeout
	if timeout <= 0 {
		timeout = defaultSourceControlTimeout
	}
	return context.WithTimeout(context.Background(), timeout)
}

// refreshGitComparisons is an explicit user retry. Passive status updates
// with unchanged revisions must still respect the failed-read backoff.
func (m *App) refreshGitComparisons() tea.Cmd {
	m.git.changes.retryAt = time.Time{}
	return m.refreshSourceControl()
}

func (m *App) refreshSourceControl() tea.Cmd {
	if m.git.panel == nil {
		return nil
	}
	m.runDetachedAsyncCmd(m.tickGitRepositoryCatalog(time.Now()))
	m.git.cancelChangesPreparation()
	m.ws.EnsureGit()
	m.git.panel.SetLoading(true)
	gen := m.git.refreshGen.Add(1)
	m.recordGitOperation(gen, "Refresh Git")
	service := m.gitPanelService()
	m.git.readsInFlight++
	return func() tea.Msg {
		ctx, cancel := m.git.sourceControlContext()
		defer cancel()
		snapshot, err := service.Snapshot(ctx)
		return sourceControlResultMsg{gen: gen, snapshot: snapshot, err: err}
	}
}

func (m *App) sourceControlMutation(
	notice string,
	commit *gitpanel.CommitRequest,
	mutate func(context.Context, shellport.GitService) error,
) tea.Cmd {
	m.git.cancelChangesPreparation()
	m.ws.EnsureGit()
	if m.git.panel != nil {
		m.git.panel.SetLoading(true)
	}
	gen := m.git.refreshGen.Add(1)
	m.recordGitOperation(gen, firstNonempty(notice, "Update Git"))
	service := m.gitPanelService()
	m.git.readsInFlight++
	return func() tea.Msg {
		ctx, cancel := m.git.sourceControlContext()
		defer cancel()
		result := sourceControlResultMsg{gen: gen, mutation: true}
		if err := mutate(ctx, service); err != nil {
			result.err = err
			return result
		}
		result.completed, result.notice, result.commit = true, notice, commit
		result.snapshot, result.err = service.Snapshot(ctx)
		return result
	}
}

// startSourceControlMutation is used by context-menu callbacks, whose action
// signature cannot return a tea.Cmd. Completion still re-enters the update
// goroutine through the workspace event bus.
func (m *App) startSourceControlMutation(cmd tea.Cmd) {
	m.runDetachedAsyncCmd(cmd)
}

func (m *App) applySourceControlResult(msg sourceControlResultMsg) tea.Cmd {
	// Every read settles exactly one in-flight slot, including a read a newer
	// one superseded: otherwise the slot leaked and silent reconciliation
	// never ran again. A read invalidated by a workspace boundary no longer
	// owns a slot: that boundary resets the count itself.
	if msg.gen != 0 && msg.gen > m.git.readsBoundary && m.git.readsInFlight > 0 {
		m.git.readsInFlight--
	}
	if msg.remoteSeq != 0 {
		return m.applyGitRemoteResult(msg)
	}
	if msg.gen == 0 || msg.gen <= m.git.readsBoundary || m.git.panel == nil {
		return nil
	}
	refresh := m.refreshGitRepositoryRows(msg.repositories)
	if !msg.mutation && msg.gen != m.git.refreshGen.Load() {
		return nil
	}
	m.git.snapshotAt = time.Now()
	if msg.err != nil {
		if msg.completed {
			m.finishGitWithStatusError(msg)
			return refresh
		}
		if msg.silent {
			// Unrequested reads never report: a workspace without a repository,
			// or a transient failure, must not raise an issue or toast. The last
			// known projection stays painted.
			if m.ws.Logger() != nil {
				m.ws.Logger().Debug("GIT", "snapshot_reconcile_failed", "error", msg.err.Error())
			}
			return nil
		}
		if msg.commit != nil {
			m.git.panel.SetBusy("")
		}
		if msg.ask != nil {
			m.finishGitOperation(msg.gen, statuscenter.OperationCancelled, "")
			m.git.panel.SetLoading(false)
			msg.ask()
			return refresh
		}
		m.finishGitOperation(msg.gen, statuscenter.OperationFailed, gitErrorText(msg.err))
		m.ws.Status().SetIssue(statuscenter.IssueSnapshot{ID: "git", Owner: statuscenter.ResourceRef{Kind: statuscenter.ResourceGit, ID: m.ws.RootPath()}, Severity: statuscenter.SeverityError, Summary: gitReason(msg.err), Detail: gitErrorText(msg.err)})
		m.git.panel.SetErrorText(gitReason(msg.err))
		m.git.setChangesError(msg.err)
		if m.Feedback != nil {
			m.Feedback.NotifyErrorDetail(gitReason(msg.err), gitErrorText(msg.err))
		}
		return refresh
	}
	if msg.silent {
		// Each change's Revision follows its bytes, so the changes loader
		// reloads exactly the files whose content changed.
		m.presentGitSnapshot(msg.snapshot)
		return nil
	}
	m.finishGitOperation(msg.gen, statuscenter.OperationSucceeded, "")
	m.ws.Status().ResolveIssue("git")
	m.presentGitSnapshot(msg.snapshot)
	if msg.commit != nil {
		m.git.panel.CompleteCommit(*msg.commit)
	}
	if msg.notice != "" && m.Feedback != nil {
		m.Feedback.NotifyInfo(msg.notice)
	}
	cmds := []tea.Cmd{refresh}
	if msg.pushAfterCommit && msg.gen == m.git.refreshGen.Load() && msg.snapshot.RepositoryRoot == m.git.panel.Snapshot().RepositoryRoot && msg.snapshot.Head == m.git.panel.Snapshot().Head {
		cmds = append(cmds, m.pushGitBranch())
	}
	if m.Tree != nil && m.Tree.Model != nil {
		cmds = append(cmds, m.Tree.Model.RefreshGitStatus())
	}
	return tea.Batch(cmds...)
}

// A status read is evidence about the repository, not the outcome of an effect
// that already completed. This rule is shared by local and remote Git actions.
func (m *App) finishGitWithStatusError(msg sourceControlResultMsg) {
	m.finishGitOperation(msg.gen, statuscenter.OperationSucceeded, "")
	if msg.commit != nil {
		m.git.panel.CompleteCommit(*msg.commit)
	}
	summary := usertext.Join(msg.notice, "Crude could not reload the Git status", "Press Ctrl+R to refresh")
	m.git.panel.SetErrorText(summary)
	m.git.setChangesError(msg.err)
	m.ws.Status().SetIssue(statuscenter.IssueSnapshot{ID: "git", Owner: statuscenter.ResourceRef{Kind: statuscenter.ResourceGit, ID: m.ws.RootPath()}, Severity: statuscenter.SeverityWarning, Summary: summary, Detail: usertext.Detail(msg.err)})
}

// presentGitSnapshot publishes one repository projection to every surface that
// derives from it: the Git panel, the header identity, the footer Git pill,
// and the editor's gutter/blame annotation (a moved HEAD invalidates it).
func (m *App) presentGitSnapshot(snapshot gitrepo.Snapshot) bool {
	if m == nil || m.git.panel == nil || gitrepo.OlderSnapshot(snapshot, m.git.panel.Snapshot()) {
		return false
	}
	previous := m.git.panel.Snapshot()
	changed := !sameGitSnapshot(previous, snapshot)
	wasStale := m.git.panel.StatusStale()
	m.git.panel.SetSnapshot(snapshot)
	if changed || wasStale {
		m.projectGitAllChanges(true)
	}
	m.runDetachedAsyncCmd(m.syncGitLog())
	if !changed {
		// Advance the read boundary without rebuilding any retained reader.
		return true
	}
	m.projectTreeGitSnapshot(snapshot)
	if !m.drawer.closing {
		m.refreshDrawer() // it shows the branch and the counts
	}
	if cmd := m.syncGitMergeDialog(snapshot); cmd != nil {
		m.startSourceControlMutation(cmd)
	}
	if m.EditorState != nil && m.EditorState.Editor != nil && m.EditorState.Editor.IsOpen() {
		m.editor.markGitStaleNow()
	}
	return true
}

func (m *App) recordGitOperation(generation uint64, label string) {
	if m.ws.Status() == nil {
		return
	}
	m.ws.Status().SetOperation(statuscenter.OperationSnapshot{
		ID: fmt.Sprintf("git:%d", generation), Owner: statuscenter.ResourceRef{Kind: statuscenter.ResourceGit, ID: m.ws.RootPath()},
		Kind: "git", Label: label, State: statuscenter.OperationRunning, StartedAt: time.Now(), Cancellable: true,
	})
}

func (m *App) finishGitOperation(generation uint64, state statuscenter.OperationState, errorText string) {
	if m.ws.Status() == nil {
		return
	}
	m.ws.Status().FinishOperation(fmt.Sprintf("git:%d", generation), state, errorText)
}

// discardGitChange discards in the repository that the user reviewed: the
// preview names it, and the core refuses a preview from another repository.
func (m *App) discardGitChange(preview gitrepo.DiscardPreview) tea.Cmd {
	owner := m.ws
	root, other := preview.Comparison.RepositoryRoot, ""
	if root == "" {
		root = m.git.repository
	} else if root != m.git.panel.Snapshot().RepositoryRoot {
		other = root
	}
	cmd := m.sourceControlMutation(
		"Discarded "+filepath.Base(preview.Comparison.Path)+" · recover through Local History", nil,
		func(ctx context.Context, _ shellport.GitService) error {
			if root != "" {
				_, err := owner.(shellport.GitRepositorySafety).DiscardGitReviewedAt(ctx, root, preview)
				return err
			}
			_, err := owner.DiscardGitReviewed(ctx, preview)
			return err
		},
	)
	if other == "" {
		return cmd
	}
	return withGitRepositories(cmd, other)
}

// withGitRepositories names the other worktrees that a mutation changes, so
// their rows are read again when it settles.
func withGitRepositories(cmd tea.Cmd, roots ...string) tea.Cmd {
	return func() tea.Msg {
		msg := cmd()
		if result, ok := msg.(sourceControlResultMsg); ok {
			result.repositories = roots
			return result
		}
		return msg
	}
}

// refreshGitRepositoryRows reads the rows of changed worktrees again.
func (m *App) refreshGitRepositoryRows(roots []string) tea.Cmd {
	if len(roots) == 0 {
		return nil
	}
	for _, root := range roots {
		m.git.invalidateRepositoryState(root)
	}
	return m.tickGitRepositoryStates(time.Now())
}

func (m *App) startDiscardGitChange(change gitrepo.Change) {
	m.startDiscardGitChangeAt("", change)
}

// startDiscardGitChangeAt reviews a working change of root, or of the open
// repository when root is empty, before it can be discarded.
func (m *App) startDiscardGitChangeAt(root string, change gitrepo.Change) {
	if change.Area == gitrepo.AreaUntracked {
		m.Feedback.NotifyError("Discard never deletes untracked files")
		return
	}
	copy := change
	m.git.discardPending = &copy
	m.git.discardPreview = nil
	m.git.discardSequence++
	sequence, generation, owner := m.git.discardSequence, m.workspaces.switchGen.Load(), m.ws
	if root == "" {
		root = m.git.repository
	}
	m.startSourceControlMutation(func() tea.Msg {
		ctx, cancel := m.git.sourceControlContext()
		defer cancel()
		var preview gitrepo.DiscardPreview
		var err error
		if root != "" {
			preview, err = owner.(shellport.GitRepositorySafety).PreviewGitDiscardAt(ctx, root, change)
		} else {
			preview, err = owner.PreviewGitDiscard(ctx, change)
		}
		return gitDiscardPreviewMsg{generation: generation, sequence: sequence, change: change, preview: preview, err: err}
	})
	m.tree.deletePending = ""
	m.tree.deleteChoice = 1 // safe default: Cancel
	frame := m.buildGitDiscardFrame(copy)
	w, h := frame.Measure(80, 40)
	fw := wm.NewFloatingWindow(string(ui.OverlayTreeDelete), "", frame, w, h,
		wm.WithDecoration(false),
		wm.WithMovable(true), // drag by frame title row
		wm.WithResizable(false),
		wm.WithClosable(false),
		wm.WithModal(true),
		wm.WithFocusable(true),
		wm.WithClickOutside(wm.ClickOutsideIgnore),
	)
	m.placeWindow(fw)
	m.overlayHost.Open(ui.OverlayTreeDelete, fw, ui.ModalDialogPolicy(), func() {
		m.tree.deletePending = ""
		m.git.discardPending = nil
		m.git.discardPreview = nil
		m.git.discardSequence++
	})
}

func (m *App) buildGitDiscardFrame(change gitrepo.Change) *ui.ComponentWidget {
	detail := "Crude reads the file first."
	if m.git.discardPreview != nil {
		detail = "The file goes back to its last staged or committed version. Local History keeps a copy of your changes."
		if name := filepath.ToSlash(change.Path); name != filepath.Base(change.Path) {
			detail = name + "\n" + detail
		}
	}
	return ui.BuildConfirmFrame(m.Theme, ui.ConfirmFrameSpec{
		Title:          "Discard Changes",
		Question:       "Discard your changes in " + filepath.Base(change.Path) + "?",
		Detail:         detail,
		DetailMaxLines: 6,
		Severity:       ui.ConfirmPromptDanger,
		Buttons: []ui.ConfirmButtonSpec{
			{Label: "Discard", ActionID: ui.ConfirmActionDiscard},
			{Label: "Cancel", ActionID: ui.ConfirmActionCancel},
		},
		FocusedIndex: m.tree.deleteChoice,
		Width:        64,
	})
}

// gitEvidenceMsg carries one inspected commit for the panel preview or the
// main review.
type gitEvidenceMsg struct {
	widthGen  uint64
	workspace uint64
	sequence  uint64
	tab       window.TabID // review tab; zero targets the panel preview
	evidence  gitrepo.CommitEvidence
	files     []gitdiff.File
	err       error
}

const defaultGitPanelHeight = 18

// toggleGitPanel uses the same show/hide policy as every footer destination.
func (m *App) toggleGitPanel() tea.Cmd {
	if m.terminals.dock == nil || m.git.panel == nil {
		return nil
	}
	if m.revealPlacedPanel(termdock.PanelGit) {
		return m.refreshSourceControl()
	}
	m.toggleWorkspacePanel(termdock.PanelGit)
	if !m.gitPanelOpen() {
		m.git.cancelLog()
		m.git.hideRepositoryCatalog()
		return nil
	}
	return m.refreshSourceControl()
}

// openGitChangesWindow shows the Git panel's change review in its own movable
// window. The header's change count opens it; the branch segment keeps the
// branch picker.
func (m *App) openGitChangesWindow() tea.Cmd {
	if m.git.panel == nil {
		return nil
	}
	m.git.panel.SetMode(gitpanel.ModeChanges)
	if m.panes.placementOf(termdock.PanelGit) == placeTab && m.revealPlacedPanel(termdock.PanelGit) {
		return m.refreshSourceControl()
	}
	m.openPanelAsWindow(termdock.PanelGit)
	return nil
}

// openGitPanel shows the Git dock on mode without toggling it closed.
func (m *App) openGitPanel(mode gitpanel.Mode) tea.Cmd {
	if m.git.panel == nil {
		return nil
	}
	m.git.panel.SetMode(mode)
	if m.revealPlacedPanel(termdock.PanelGit) {
		return m.refreshSourceControl()
	}
	if m.gitPanelOpen() {
		m.setTermDockFocused(true)
		if m.rootHost != nil {
			m.rootHost.Focus(m.git.panel.PreferredFocus())
		}
		return m.refreshSourceControl()
	}
	return m.toggleGitPanel()
}

func (m *App) gitPanelOpen() bool {
	return m.terminals.dock != nil && m.git.panel != nil && m.panelShown(termdock.PanelGit)
}

func (g *gitFeature) setChangesError(err error) {
	g.panel.SetPreparationError(err)
	for _, view := range g.reviews {
		if g.reviewFollowsPanel(view) {
			view.screen.SetError(errors.New(g.panel.PreparationError()))
		}
	}
}

// gitDirtyEditor names the first change whose open editor holds unsaved bytes.
// Staging reads disk, so staging such a file would record something the user
// is not looking at.
func (m *App) gitDirtyEditor(changes []gitrepo.Change) string {
	if m.EditorState == nil {
		return ""
	}
	for _, change := range changes {
		if tab := m.EditorState.Tabs[change.AbsolutePath]; tab != nil && tab.Editor != nil && tab.Editor.Modified() {
			return change.Path
		}
	}
	return ""
}

func gitChangePaths(changes []gitrepo.Change) []string {
	paths := make([]string, 0, len(changes))
	for _, change := range changes {
		paths = append(paths, change.Path)
	}
	return paths
}

func gitCountNoun(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

func (m *App) stageGitChanges(changes []gitrepo.Change) tea.Cmd {
	if len(changes) == 0 {
		return nil
	}
	if !m.gitPanelOwnsChanges(changes) {
		return nil
	}
	if path := m.gitDirtyEditor(changes); path != "" {
		m.Feedback.NotifyError(path + " has unsaved edits · save it before staging")
		return nil
	}
	paths := gitChangePaths(changes)
	notice := "Staged " + gitCountNoun(len(paths), "file")
	if len(paths) == 1 {
		notice = "Staged " + filepath.Base(paths[0])
	}
	return m.sourceControlMutation(notice, nil, func(ctx context.Context, service shellport.GitService) error {
		return service.Stage(ctx, paths...)
	})
}

func (m *App) unstageGitChanges(changes []gitrepo.Change) tea.Cmd {
	if len(changes) == 0 {
		return nil
	}
	if !m.gitPanelOwnsChanges(changes) {
		return nil
	}
	paths := gitChangePaths(changes)
	notice := "Unstaged " + gitCountNoun(len(paths), "file")
	if len(paths) == 1 {
		notice = "Unstaged " + filepath.Base(paths[0])
	}
	return m.sourceControlMutation(notice, nil, func(ctx context.Context, service shellport.GitService) error {
		return service.Unstage(ctx, paths...)
	})
}

// commitGit commits exactly the set the panel showed and stages the files of it
// that are not staged yet. A staged set the user did not see fails closed.
func (m *App) commitGit(request gitpanel.CommitRequest) tea.Cmd {
	if len(request.Paths) > 0 && m.formatBeforeCommit() {
		m.git.panel.SetBusy("")
		if target, ok := m.gitCommitTarget(); ok {
			return m.formatGitFiles(target, request, func() tea.Cmd { return m.commitGitPrepared(request) })
		}
		m.gitRefused("Could not format files", gitrepo.ErrReviewStale)
		return nil
	}
	return m.commitGitPrepared(request)
}

func (m *App) commitGitPrepared(request gitpanel.CommitRequest) tea.Cmd {
	if len(request.Stage) != 0 {
		if path := m.gitDirtyEditor(request.Changes); path != "" {
			m.git.panel.SetErrorText(fmt.Sprintf("%s has unsaved edits · save it before you commit it", path))
			return nil
		}
	}
	if request.Amend {
		return m.amendGit(request)
	}
	m.git.panel.SetBusy("Committing")
	copy := request
	notice := "Committed " + gitCountNoun(len(request.Paths), "file")
	return m.sourceControlMutation(notice, &copy, func(ctx context.Context, service shellport.GitService) error {
		if len(request.Stage) != 0 {
			if err := service.Stage(ctx, request.Stage...); err != nil {
				return err
			}
		}
		return service.CommitStaged(ctx, request.Paths, request.Message)
	})
}

// handleGitFileIntent runs a per-file action from the panel preview or review.
// Stage/unstage of a painted comparison records exactly the painted bytes; a
// file that changed since it was painted fails closed and is re-read.
func (m *App) handleGitFileIntent(intent gitdiff.FileIntent) tea.Cmd {
	if intent.Op == gitdiff.OpExtract {
		return m.chooseGitChange(intent)
	}
	if intent.Op != gitdiff.OpOpen && !m.gitPanelOwnsChanges([]gitrepo.Change{intent.Change}) {
		return nil
	}
	switch intent.Op {
	case gitdiff.OpSelectionHint:
		m.Feedback.NotifyInfo("Select changed lines in one unified hunk.")
		return nil
	case gitdiff.OpOpen:
		path := intent.Comparison.AbsolutePath
		if path == "" {
			path = intent.Change.AbsolutePath
		}
		m.openFileAtLine(path, max(1, intent.Line))
		return nil
	case gitdiff.OpDiscard:
		if !intent.Historical {
			m.startDiscardGitChange(intent.Change)
		}
		return nil
	case gitdiff.OpStageHunk, gitdiff.OpUnstageHunk:
		if intent.Historical {
			return nil
		}
		stage := intent.Op == gitdiff.OpStageHunk
		if stage {
			if path := m.gitDirtyEditor([]gitrepo.Change{intent.Change}); path != "" {
				m.Feedback.NotifyError(path + " has unsaved edits · save it before staging")
				return nil
			}
		}
		comparison, hunk := intent.Comparison, intent.Hunk
		verb := "Unstaged a hunk of "
		if stage {
			verb = "Staged a hunk of "
		}
		if intent.SelectedLines {
			verb = "Unstaged selected lines in "
			if stage {
				verb = "Staged selected lines in "
			}
		}
		return m.sourceControlMutation(verb+filepath.Base(intent.Change.Path), nil, func(ctx context.Context, service shellport.GitService) error {
			if stage {
				return service.StageHunk(ctx, comparison, hunk)
			}
			return service.UnstageHunk(ctx, comparison, hunk)
		})
	case gitdiff.OpDiscardHunk:
		if !intent.Historical {
			m.confirmDiscardGitHunk(intent)
		}
		return nil
	case gitdiff.OpStage, gitdiff.OpUnstage:
		if intent.Historical {
			return nil
		}
		stage := intent.Op == gitdiff.OpStage
		if stage {
			if path := m.gitDirtyEditor([]gitrepo.Change{intent.Change}); path != "" {
				m.Feedback.NotifyError(path + " has unsaved edits · save it before staging")
				return nil
			}
		}
		comparison := intent.Comparison
		exact := comparison.Fingerprint != "" && comparison.OriginalPath == "" && intent.Change.Area != gitrepo.AreaConflict
		verb := "Unstaged "
		if stage {
			verb = "Staged "
		}
		return m.sourceControlMutation(verb+filepath.Base(intent.Change.Path), nil, func(ctx context.Context, service shellport.GitService) error {
			switch {
			case exact && stage:
				return service.StageReviewed(ctx, comparison)
			case exact:
				return service.UnstageReviewed(ctx, comparison)
			case stage:
				return service.Stage(ctx, intent.Change.Path)
			}
			return service.Unstage(ctx, intent.Change.Path)
		})
	}
	return nil
}

// openFileAtLine opens path with the cursor on a one-based line.
func (m *App) openFileAtLine(path string, line int) {
	if m.phoneChrome() {
		m.showPhoneMain() // the file takes the phone's screen
	}
	// Git/log/search locations are not diagnostic observations. They share the
	// asynchronous destination-open primitive, not diagnostic source authority.
	position := insight.LSPDiagnostic{Line: max(0, line-1), EndLine: max(0, line-1)}
	if m.queueLiveNavigation(path, position) {
		return
	}
	if _, err := m.openEditorTab(path); err != nil {
		m.Feedback.NotifyError("Cannot open " + path)
		return
	}
	if ed := m.EditorState.Editor; ed != nil {
		ed.SetCursorPosition(position.Line, 0)
		ed.ScrollToCursor()
	}
}

// inspectGitCommitInto loads a commit for one review tab.
func (m *App) inspectGitCommitInto(commit gitrepo.CommitSummary, view *gitReviewView) tea.Cmd {
	m.git.evidenceSequence++
	view.evidenceSequence = m.git.evidenceSequence
	return m.loadGitEvidence(commit.Hash, view.tab, view.evidenceSequence)
}

func (m *App) loadGitEvidence(hash string, tab window.TabID, sequence uint64) tea.Cmd {
	m.ws.EnsureGit()
	owner, service := m.workspaces.switchGen.Load(), m.gitPanelService()
	var revisions *gitrepo.RevisionFile
	var reading bool
	var root string
	if view := m.git.reviews[tab]; view != nil && view.service != nil {
		revisions, root, reading = view.revisions, view.root, view.reading
		service = view.service
	}
	widthGen := m.comparison.widthGen
	if m.git.evidenceCancel == nil {
		m.git.evidenceCancel = make(map[window.TabID]context.CancelFunc)
	}
	if cancel := m.git.evidenceCancel[tab]; cancel != nil {
		cancel()
	}
	ctx, cancel := m.git.sourceControlContext()
	m.git.evidenceCancel[tab] = cancel
	return m.comparison.command(cancel, func() tea.Msg {
		defer cancel()
		var evidence gitrepo.CommitEvidence
		var err error
		if revisions == nil {
			evidence, err = service.InspectCommit(ctx, hash)
		} else if reader, ok := service.(shellport.GitRevisionFiles); ok {
			var file gitrepo.Comparison
			file, err = reader.CompareRevisionFile(ctx, *revisions)
			if err == nil && file.RepositoryRoot != root {
				err = gitrepo.ErrReviewStale
			}
			evidence.Comparisons = []gitrepo.Comparison{file}
		} else {
			err = fmt.Errorf("this repository does not support branch file comparison")
		}
		if err != nil {
			return gitEvidenceMsg{workspace: owner, sequence: sequence, tab: tab, err: err}
		}
		files, err := gitdiff.PrepareComparisonsContext(ctx, evidence.Comparisons)
		if err == nil && reading {
			err = gitdiff.PrepareReading(ctx, files)
		}
		return gitEvidenceMsg{workspace: owner, sequence: sequence, widthGen: widthGen, tab: tab, evidence: evidence, files: files, err: err}
	})
}

func (m *App) applyGitEvidence(msg gitEvidenceMsg) {
	if msg.workspace != m.workspaces.switchGen.Load() {
		return
	}
	view := m.git.reviews[msg.tab]
	if view == nil || view.evidenceSequence != msg.sequence {
		return
	}
	delete(m.git.evidenceCancel, msg.tab)
	if msg.err != nil {
		view.screen.SetError(errors.New(gitReason(msg.err)))
		return
	}
	if view.commitFile.Hash != "" {
		if view.canExtract && len(msg.files) == 1 {
			msg.files[0].ExtractFrom = view.commitFile
		}
		view.screen.ShowCommitFile(view.commitFile, msg.files)
	} else if view.revisions != nil {
		view.screen.ShowRevisionFile(view.revisionLabel(), msg.files)
	} else {
		view.screen.ShowCommit(msg.evidence, msg.files)
		m.runDetachedAsyncCmd(m.readGitCommitRefs(view, msg.evidence.Commit.Hash))
	}
	if msg.widthGen != m.comparison.widthGen {
		m.comparison.reflow = true
	}
}

// gitCommitRefsMsg names the branches that have the commit of a review tab.
type gitCommitRefsMsg struct {
	workspace uint64
	tab       window.TabID
	commit    string
	refs      []string
}

// readGitCommitRefs runs after the files of the commit are on the screen: Git
// walks the history of every branch for it.
func (m *App) readGitCommitRefs(view *gitReviewView, commit string) tea.Cmd {
	service, ok := view.service.(shellport.GitCommitDetails)
	if !ok || commit == "" {
		return nil
	}
	msg := gitCommitRefsMsg{workspace: m.workspaces.switchGen.Load(), tab: view.tab, commit: commit}
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, defaultSourceControlTimeout)
		defer cancel()
		// Without an answer the review only does not name the branches.
		msg.refs, _ = service.CommitRefs(ctx, commit)
		return msg
	})
}

func (m *App) applyGitCommitRefs(msg gitCommitRefsMsg) {
	if view := m.git.reviews[msg.tab]; view != nil && msg.workspace == m.workspaces.switchGen.Load() {
		view.screen.SetCommitRefs(msg.commit, msg.refs)
	}
}

// handleGitPanelAction routes intents from the Git dock and the review.
func (m *App) handleGitPanelAction(action ui.Action) (tea.Cmd, bool) {
	if action.ID == gitpanel.ActionLogEnter && m.git.panel != nil {
		// A tab switch inside the panel focuses its control after layout.
		m.focusGitPanelControl(m.git.panel.TakePendingFocus())
		if m.git.panel.Mode() == gitpanel.ModeRepositories {
			m.git.repositoryCatalog.next = time.Time{} // showing the list reconciles it now
		} else if m.showingGitAllChanges() {
			// Discovery and status reads on other tabs update the catalog,
			// not the hidden list. Show those changes before the first paint.
			m.git.queueAllChanges(false)
			m.projectGitAllChanges(true)
		}
	}
	if cmd, handled := m.handleGitLogAction(action); handled {
		return cmd, true
	}
	switch action.ID {
	case gitpanel.ActionRepositoryActions:
		if row, ok := action.Payload.(ui.ListItem); ok {
			return m.openListRowMenu(m.git.panel.RepositoryRows(), row.ID, m.gitRepositoryRowMenu(row.ID)), true
		}
		root, _ := action.Payload.(string)
		return m.openGitRepositoryActions(root), true
	case gitpanel.ActionSelectRepository:
		root, _ := action.Payload.(string)
		return m.selectGitRepositoryRow(root, gitpanel.ModeChanges), true
	case gitpanel.ActionOpenRepositoryPath:
		if m.gitPanelOpen() {
			m.openGitRepositoryPath()
		}
		return nil, true
	case gitpanel.ActionToggleChangesScope:
		return m.toggleGitChangesScope(), true
	case gitpanel.ActionOpenRepositoryChange:
		target, _ := action.Payload.(gitpanel.RepositoryChange)
		return m.openGitRepositoryChange(target), true
	case gitpanel.ActionStageRepositories, gitpanel.ActionUnstageRepositories:
		sets, _ := action.Payload.([]gitpanel.RepositoryChangeSet)
		return m.stageGitRepositories(sets, action.ID == gitpanel.ActionStageRepositories), true
	case gitpanel.ActionDiscardRepositoryChange:
		if set, ok := action.Payload.(gitpanel.RepositoryChangeSet); ok && len(set.Changes) == 1 && m.gitRepositoryListed(set.Root) {
			m.startDiscardGitChangeAt(set.Root, set.Changes[0])
		}
		return nil, true
	case gitpanel.ActionCommitRepositories:
		message, _ := action.Payload.(string)
		m.commitGitRepositories(message)
		return nil, true
	case gitpanel.ActionRefresh:
		m.git.repositoryCatalog.next = time.Time{}
		if m.showingGitAllChanges() {
			m.git.queueAllChanges(true)
			m.projectGitAllChanges(false)
			return tea.Batch(m.refreshSourceControl(), m.refreshGitLog(), m.tickGitRepositoryCatalog(time.Now()), m.tickGitRepositoryStates(time.Now())), true
		}
		return tea.Batch(m.refreshGitComparisons(), m.refreshGitLog()), true
	case gitpanel.ActionStage:
		changes, _ := action.Payload.([]gitrepo.Change)
		return m.stageGitChanges(changes), true
	case gitpanel.ActionUnstage:
		changes, _ := action.Payload.([]gitrepo.Change)
		return m.unstageGitChanges(changes), true
	case gitpanel.ActionDiscard:
		if change, ok := action.Payload.(gitrepo.Change); ok {
			m.startDiscardGitChange(change)
		}
		return nil, true
	case gitpanel.ActionOpenFile:
		if change, ok := action.Payload.(gitrepo.Change); ok && change.AbsolutePath != "" {
			key := gitdiff.ChangeKey(change)
			line := 1
			if file, ok := m.git.panel.PreparedFile(key); ok {
				line = file.FirstChangedLine()
			}
			m.openFileAtLine(change.AbsolutePath, line)
		}
		return nil, true
	case gitpanel.ActionReview:
		key, _ := action.Payload.(string)
		for _, change := range m.git.panel.Snapshot().Changes {
			if key != "" && gitdiff.ChangeKey(change) == key {
				return m.openGitFileReview(change), true
			}
		}
		return m.openGitReview("", ""), true
	case gitpanel.ActionCommit:
		if request, ok := action.Payload.(gitpanel.CommitRequest); ok {
			return m.commitGit(request), true
		}
		return nil, true
	case gitpanel.ActionCommitPush, gitpanel.ActionCommitRecent:
		target, ok := m.gitCommitTarget()
		switch {
		case !ok:
			return nil, true
		case action.ID == gitpanel.ActionCommitPush:
			return m.reviewStagedCommit(target, true), true
		}
		return m.readGitCommitMessages(target, ""), true
	case gitpanel.ActionCommitOptions:
		return m.openGitCommitOptions(), true
	case gitpanel.ActionAmend:
		return m.beginGitAmend(), true
	case gitpanel.ActionGenerate:
		request, _ := action.Payload.(gitpanel.GenerateRequest)
		return m.startCommitMessageWriter(request), true
	case gitpanel.ActionStopGenerate:
		m.git.stopCommitMessageWriter()
		return nil, true
	case gitpanel.ActionCommitMenu:
		if row, ok := action.Payload.(ui.ListItem); ok {
			if commit, ok := row.Payload.(gitrepo.CommitSummary); ok {
				return m.openListRowMenu(m.git.panel.HistoryRows(), row.ID, m.gitCommitMenu(commit)), true
			}
		}
		return nil, true
	case gitpanel.ActionOpenCommit:
		if commit, ok := action.Payload.(gitrepo.CommitSummary); ok {
			return m.openGitCommitReview(commit), true
		}
		return nil, true
	case gitpanel.ActionCommitFile:
		if intent, ok := action.Payload.(gitpanel.CommitFileIntent); ok {
			return m.openGitCommitFile(intent, false), true
		}
		return nil, true
	case gitpanel.ActionCommitDetailsMenu:
		if commit, ok := action.Payload.(gitrepo.CommitSummary); ok && commit.Hash != "" {
			return m.openGitControlMenu(gitpanel.CommitMoreID, m.gitCommitMenu(commit)), true
		}
		return nil, true
	case gitpanel.ActionCommitFileMenu:
		if row, ok := action.Payload.(ui.ListItem); ok {
			return m.openListRowMenu(m.git.panel.CommitFileRows(), row.ID, m.gitCommitFileMenu(row)), true
		}
		return nil, true
	case gitpanel.ActionCheckout:
		if branch, ok := action.Payload.(gitrepo.BranchSummary); ok {
			m.startGitCheckout(branch)
		}
		return nil, true
	case gitdiff.ActionFile:
		if intent, ok := action.Payload.(gitdiff.FileIntent); ok {
			return m.handleGitFileIntent(intent), true
		}
		return nil, true
	case gitdiff.ActionMore:
		if more, ok := action.Payload.(gitdiff.More); ok {
			return m.openMenuFor(ui.Rect{}, m.gitMoreMenu(more, false)), true
		}
		return nil, true
	}
	if cmd, handled := m.handleGitSyncAction(action); handled {
		return cmd, true
	}
	return m.handleGitReviewScreenAction(action)
}

// confirmDiscardGitHunk asks before reverting one hunk on disk. The revert is
// recoverable through the mandatory Local History snapshot it captures.
func (m *App) confirmDiscardGitHunk(intent gitdiff.FileIntent) {
	if path := m.gitDirtyEditor([]gitrepo.Change{intent.Change}); path != "" {
		m.Feedback.NotifyError(path + " has unsaved edits · save it before discarding")
		return
	}
	owner, comparison, hunk := m.ws, intent.Comparison, intent.Hunk
	root := m.git.repository
	name := filepath.Base(intent.Change.Path)
	owned, gen := m.workspaces.switchGen.Load(), m.git.repositoryGen
	m.askGit(gitQuestion{
		title: "Discard changes", question: fmt.Sprintf("Discard lines %d–%d of %s?", hunk.NewStart+1, hunk.NewEnd, name),
		note: "The file on disk changes. Local History keeps a copy.", danger: true,
		current: func() bool { return owned == m.workspaces.switchGen.Load() && gen == m.git.repositoryGen },
		answers: []gitAnswer{{label: "Discard", danger: true, run: func() tea.Cmd {
			return m.sourceControlMutation("Discarded a change in "+name+" · recover it in Local History", nil, func(ctx context.Context, _ shellport.GitService) error {
				if root != "" {
					_, err := owner.(shellport.GitRepositorySafety).DiscardGitHunkAt(ctx, root, comparison, hunk)
					return err
				}
				_, err := owner.DiscardGitHunk(ctx, comparison, hunk)
				return err
			})
		}}},
	})
}
