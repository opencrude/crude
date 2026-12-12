package viewmodel

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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
	gen      uint64
	snapshot gitrepo.Snapshot
	err      error
	notice   string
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
	// silent marks a watcher-driven reconciliation. Nobody asked for it, so it
	// never sets the panel's loading state, records a status operation, notifies
	// a failure, or touches the commit field.
	silent bool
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
		if m.git.readsInFlight == 0 && m.git.prepareDirty {
			return m.prepareGitChangesIfVisible()
		}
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
		m.finishGitOperation(msg.gen, statuscenter.OperationFailed, msg.err.Error())
		m.ws.Status().SetIssue(statuscenter.IssueSnapshot{ID: "git", Owner: statuscenter.ResourceRef{Kind: statuscenter.ResourceGit, ID: m.ws.RootPath()}, Severity: statuscenter.SeverityError, Summary: "Git could not finish the operation", Detail: msg.err.Error()})
		m.git.panel.SetError(msg.err)
		m.git.setChangesError(msg.err)
		if m.Feedback != nil {
			m.Feedback.NotifyErrorDetail(usertext.ReasonOr(msg.err, "Git could not finish the operation"), usertext.Detail(msg.err))
		}
		return refresh
	}
	if msg.silent {
		// File bytes can change while every status code stays the same, so a
		// visible diff re-reads even when the snapshot itself is unchanged.
		if !m.presentGitSnapshot(msg.snapshot) {
			return nil
		}
		return m.prepareGitChangesIfVisible()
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
	cmds := []tea.Cmd{m.prepareGitChangesIfVisible(), refresh}
	if msg.pushAfterCommit && msg.gen == m.git.refreshGen.Load() && msg.snapshot.RepositoryRoot == m.git.panel.Snapshot().RepositoryRoot && msg.snapshot.Head == m.git.panel.Snapshot().Head {
		cmds = append(cmds, m.openGitSyncRemotes("Push"))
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
	wm.CenterOnScreen(fw, m.width, m.height)
	m.overlayHost.Open(ui.OverlayTreeDelete, fw, ui.ModalDialogPolicy(), func() {
		m.tree.deletePending = ""
		m.git.discardPending = nil
		m.git.discardPreview = nil
		m.git.discardSequence++
	})
}

func (m *App) buildGitDiscardFrame(change gitrepo.Change) *ui.ComponentWidget {
	detail := "Preparing an exact disk/index preview. Discard stays disabled until reviewed."
	if m.git.discardPreview != nil {
		comparison := m.git.discardPreview.Comparison
		detail = fmt.Sprintf("%s\n%s → %s\nReviewed fingerprint: %s\nA mandatory Local History safety snapshot preserves the removed bytes.\nRecover through Local History. Changed file/index/HEAD aborts.", change.Path, comparison.TargetLabel, comparison.BaseLabel, comparison.Fingerprint)
		old, next, _, _, err := comparison.TextVersions()
		if err == nil && !comparison.Binary {
			before := strings.SplitN(next, "\n", 4)
			after := strings.SplitN(old, "\n", 4)
			detail += "\nDisk: " + strings.Join(before[:min(3, len(before))], " / ") + "\nIndex: " + strings.Join(after[:min(3, len(after))], " / ")
		}
	}
	return ui.BuildConfirmFrame(m.Theme, ui.ConfirmFrameSpec{
		Title:          "Discard Changes",
		Question:       fmt.Sprintf("Discard working-tree changes in %q?", filepath.Base(change.Path)),
		Detail:         detail,
		DetailMaxLines: 10,
		Severity:       ui.ConfirmPromptDanger,
		Buttons: []ui.ConfirmButtonSpec{
			{Label: "Discard", ActionID: ui.ConfirmActionDiscard},
			{Label: "Cancel", ActionID: ui.ConfirmActionCancel},
		},
		FocusedIndex: m.tree.deleteChoice,
		Width:        64,
	})
}

// gitChangesPreparedMsg carries one batched comparison of every listed change,
// prepared (diffed and lexed) off the update goroutine.
type gitChangesPreparedMsg struct {
	widthGen   uint64
	workspace  uint64
	generation uint64
	files      []gitdiff.File
	err        error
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

// prepareGitChangesIfVisible re-derives every listed diff while a surface
// shows them; hidden Git views cost nothing.
func (m *App) prepareGitChangesIfVisible() tea.Cmd {
	if (!m.gitPanelOpen() || m.showingGitAllChanges()) && !m.gitChangeReviewOpen() {
		return nil
	}
	return m.prepareGitChanges()
}

// prepareGitChanges compares and prepares the painted change list. One run is
// in flight at a time; a request during a run reruns once it settles, so the
// latest snapshot always wins without stacking reads.
func (m *App) prepareGitChanges() tea.Cmd {
	if m.git.panel == nil {
		return nil
	}
	if m.git.readsInFlight > 0 {
		// Topic delivery may update status while an explicit action owns the
		// lane. Coalesce derivation until that action's status read settles.
		m.git.prepareDirty = true
		return nil
	}
	if m.git.prepareInFlight {
		m.git.prepareDirty = true
		if m.git.prepareCancel != nil {
			m.git.prepareCancel()
		}
		return nil
	}
	m.git.prepareDirty = false
	m.ws.EnsureGit()
	changes := append([]gitrepo.Change(nil), m.git.panel.Snapshot().Changes...)
	if len(changes) == 0 {
		m.git.panel.SetPrepared(nil)
		m.showPreparedGitChanges(nil, m.git.panel.Snapshot().Branch)
		return nil
	}
	m.git.prepareInFlight = true
	m.git.panel.BeginPreparation()
	for _, view := range m.git.reviews {
		if m.git.reviewFollowsPanel(view) {
			view.screen.SetLoading(true)
		}
	}
	m.git.prepareGen++
	generation, owner, service := m.git.prepareGen, m.workspaces.switchGen.Load(), m.gitPanelService()
	widthGen := m.comparison.widthGen
	ctx, cancel := m.git.sourceControlContext()
	m.git.prepareCancel = cancel
	return m.comparison.command(cancel, func() tea.Msg {
		defer cancel()
		items, err := service.CompareChanges(ctx, changes)
		if err != nil {
			return gitChangesPreparedMsg{workspace: owner, generation: generation, err: err}
		}
		files, err := gitdiff.PrepareChangesContext(ctx, items)
		return gitChangesPreparedMsg{workspace: owner, generation: generation, widthGen: widthGen, files: files, err: err}
	})
}

func (m *App) applyGitChangesPrepared(msg gitChangesPreparedMsg) tea.Cmd {
	if msg.workspace != m.workspaces.switchGen.Load() || msg.generation != m.git.prepareGen || m.git.panel == nil {
		return nil
	}
	m.git.prepareInFlight = false
	m.git.prepareCancel = nil
	if m.git.prepareDirty {
		m.git.prepareDirty = false
		return m.prepareGitChangesIfVisible()
	}
	if msg.err != nil {
		m.git.setChangesError(msg.err)
		if m.ws.Logger() != nil {
			m.ws.Logger().Debug("GIT", "prepare_changes_failed", "error", msg.err.Error())
		}
	} else {
		m.git.panel.SetPrepared(msg.files)
		m.showPreparedGitChanges(msg.files, m.git.panel.Snapshot().Branch)
		if msg.widthGen != m.comparison.widthGen {
			m.comparison.reflow = true
		}
	}
	return nil
}

func (g *gitFeature) setChangesError(err error) {
	g.panel.SetPreparationError(err)
	for _, view := range g.reviews {
		if g.reviewFollowsPanel(view) {
			view.screen.SetError(errors.New(g.panel.PreparationError()))
		}
	}
}

// An explicit action cannot queue behind a derived diff of the state it is
// replacing. Cancel and fence only working comparisons, not immutable history.
func (g *gitFeature) cancelChangesPreparation() {
	if g.prepareCancel != nil {
		g.prepareCancel()
		g.prepareCancel = nil
	}
	g.prepareGen++
	g.prepareInFlight, g.prepareDirty = false, false
}

func (g *gitFeature) cancelPreparation() {
	g.cancelChangesPreparation()
	for _, cancel := range g.evidenceCancel {
		cancel()
	}
	clear(g.evidenceCancel)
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

// commitGit commits exactly the set the panel showed; "commit all" stages the
// listed paths first. Either way a staged set the user did not see fails closed.
func (m *App) commitGit(request gitpanel.CommitRequest) tea.Cmd {
	if request.StageAll {
		if path := m.gitDirtyEditor(request.Changes); path != "" {
			m.git.panel.SetErrorText(fmt.Sprintf("%s has unsaved edits · save it before committing everything", path))
			return nil
		}
	}
	m.git.panel.SetBusy("Committing")
	copy := request
	notice := "Committed " + gitCountNoun(len(request.Paths), "file")
	return m.sourceControlMutation(notice, &copy, func(ctx context.Context, service shellport.GitService) error {
		if request.StageAll {
			if err := service.Stage(ctx, request.Paths...); err != nil {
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
	if intent.Op != gitdiff.OpOpen && !m.gitPanelOwnsChanges([]gitrepo.Change{intent.Change}) {
		return nil
	}
	switch intent.Op {
	case gitdiff.OpOpen:
		path := intent.Comparison.AbsolutePath
		if path == "" {
			path = intent.Change.AbsolutePath
		}
		if intent.Historical {
			if _, err := os.Stat(path); err != nil {
				m.Feedback.NotifyError(intent.Comparison.Path + " no longer exists in the working tree")
				return nil
			}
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

// inspectGitCommit loads a commit for the panel's History preview.
func (m *App) inspectGitCommit(commit gitrepo.CommitSummary) tea.Cmd {
	m.git.evidenceSequence++
	m.git.previewSequence = m.git.evidenceSequence
	m.git.panel.RequestEvidence(commit.Hash)
	return m.loadGitEvidence(commit.Hash, 0, m.git.evidenceSequence)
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
	var root string
	if view := m.git.reviews[tab]; view != nil && view.service != nil {
		revisions, root = view.revisions, view.root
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
		return gitEvidenceMsg{workspace: owner, sequence: sequence, widthGen: widthGen, tab: tab, evidence: evidence, files: files, err: err}
	})
}

func (m *App) applyGitEvidence(msg gitEvidenceMsg) {
	if msg.workspace != m.workspaces.switchGen.Load() {
		return
	}
	if msg.tab != 0 {
		view := m.git.reviews[msg.tab]
		if view == nil || view.evidenceSequence != msg.sequence {
			return
		}
		delete(m.git.evidenceCancel, msg.tab)
		if msg.err != nil {
			view.screen.SetError(msg.err)
			return
		}
		if view.revisions != nil {
			view.screen.ShowRevisionFile(view.revisionLabel(), msg.files)
		} else {
			view.screen.ShowCommit(msg.evidence, msg.files)
		}
		if msg.widthGen != m.comparison.widthGen {
			m.comparison.reflow = true
		}
		return
	}
	if msg.sequence != m.git.previewSequence || m.git.panel == nil {
		return
	}
	delete(m.git.evidenceCancel, 0)
	if msg.err != nil {
		m.git.panel.SetEvidenceError()
		m.Feedback.NotifyFailure("Could not read the commit changes", msg.err)
		return
	}
	m.git.panel.SetCommitEvidence(msg.evidence, msg.files)
	if msg.widthGen != m.comparison.widthGen {
		m.comparison.reflow = true
	}
}

// handleGitPanelAction routes intents from the Git dock and the review.
func (m *App) handleGitPanelAction(action ui.Action) (tea.Cmd, bool) {
	if action.ID == gitpanel.ActionLogEnter && m.git.panel != nil {
		// A tab switch inside the panel focuses its control after layout.
		m.focusGitPanelControl(m.git.panel.TakePendingFocus())
		if m.git.panel.Mode() == gitpanel.ModeRepositories {
			m.git.repositoryCatalog.next = time.Time{} // showing the list reconciles it now
		}
	}
	if cmd, handled := m.handleGitLogAction(action); handled {
		return cmd, true
	}
	switch action.ID {
	case gitpanel.ActionRepositoryActions:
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
			return tea.Batch(m.refreshSourceControl(), m.tickGitRepositoryCatalog(time.Now()), m.tickGitRepositoryStates(time.Now())), true
		}
		return tea.Batch(m.refreshSourceControl(), m.refreshGitLog()), true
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
			if file, ok := m.git.panel.PreparedFiles()[key]; ok {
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
	case gitpanel.ActionGenerate:
		request, _ := action.Payload.(gitpanel.GenerateRequest)
		return m.startCommitMessageWriter(request), true
	case gitpanel.ActionStopGenerate:
		m.git.stopCommitMessageWriter()
		return nil, true
	case gitpanel.ActionInspect:
		if commit, ok := action.Payload.(gitrepo.CommitSummary); ok {
			return m.inspectGitCommit(commit), true
		}
		return nil, true
	case gitpanel.ActionOpenCommit:
		if commit, ok := action.Payload.(gitrepo.CommitSummary); ok {
			return m.openGitCommitReview(commit), true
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
	}
	if cmd, handled := m.handleGitSyncAction(action); handled {
		return cmd, true
	}
	return m.handleGitReviewScreenAction(action)
}

// startGitCheckout confirms a branch switch, re-checking that HEAD and the
// repository are still the ones the user saw.
func (m *App) startGitCheckout(branch gitrepo.BranchSummary) {
	snapshot := m.git.panel.Snapshot()
	state := &ui.ContextMenuState{Title: "Switch to " + branch.Name, Sections: []ui.ContextMenuSection{{Items: []ui.ContextMenuItem{
		{Label: "Switch branch", Action: func() {
			m.startSourceControlMutation(m.sourceControlMutation("Switched to "+branch.Name, nil, func(ctx context.Context, service shellport.GitService) error {
				current, err := service.Snapshot(ctx)
				if err != nil {
					return err
				}
				if current.Head != snapshot.Head || current.RepositoryRoot != snapshot.RepositoryRoot {
					return gitrepo.ErrReviewStale
				}
				return service.Checkout(ctx, branch.Name)
			}))
		}},
		{Label: "Cancel"},
	}}}}
	if port, ok := m.ws.(shellport.GitRepositories); ok && !branch.Remote && len(snapshot.Changes) != 0 {
		owner, seq := m.workspaces.switchGen.Load(), m.git.repositoryGen
		items := &state.Sections[0].Items
		*items = append(*items, ui.ContextMenuItem{Label: "Smart Checkout…", Detail: "Stash local edits, switch branches and restore the edits.", Action: func() {
			if owner != m.workspaces.switchGen.Load() || seq != m.git.repositoryGen || m.git.panel.Snapshot().RepositoryRoot != snapshot.RepositoryRoot {
				return
			}
			m.git.groupGen++
			target := gitGroupTarget{owner: owner, generation: m.git.groupGen, repositoryGen: seq, kind: gitGroupCheckout, port: port}
			m.loadGitGroup(target, []gitGroupRow{{root: snapshot.RepositoryRoot, label: m.gitGroupRootLabel(snapshot.RepositoryRoot), snapshot: snapshot, branch: branch.Name}}, false)
		}})
	}
	m.openContextMenuState(tea.Mouse{X: max(0, m.width/2-15), Y: max(m.shellTopRow(), m.height/2)}, state)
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
	state := &ui.ContextMenuState{Title: fmt.Sprintf("Discard hunk in %s (lines %d–%d)?", name, hunk.NewStart+1, hunk.NewEnd), Sections: []ui.ContextMenuSection{{Items: []ui.ContextMenuItem{
		{Label: "Cancel"},
		{Label: "Discard hunk", Action: func() {
			m.startSourceControlMutation(m.sourceControlMutation("Discarded a hunk of "+name+" · recover through Local History", nil, func(ctx context.Context, _ shellport.GitService) error {
				if root != "" {
					_, err := owner.(shellport.GitRepositorySafety).DiscardGitHunkAt(ctx, root, comparison, hunk)
					return err
				}
				_, err := owner.DiscardGitHunk(ctx, comparison, hunk)
				return err
			}))
		}},
	}}}}
	m.openContextMenuState(tea.Mouse{X: max(0, m.width/2-20), Y: max(m.shellTopRow(), m.height/2)}, state)
}
