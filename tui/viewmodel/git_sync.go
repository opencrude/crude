package viewmodel

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"crude/workspace"
	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreclient"
	"crude/core/shellport"
	"crude/tui/screens/diffview"
	"crude/tui/screens/gitmerge"
	"crude/tui/screens/gitpanel"
	"crude/tui/ui"
	"crude/tui/wm"
	"crude/types/statuscenter"
)

const (
	gitMessageEditorOverlay ui.OverlayID = "git-message-editor"
	gitMergeOverlay         ui.OverlayID = "git-merge"
)

// cancelRemote asks the owned command to stop. Its completion still owns
// the busy state unless the workspace or sequence has changed.
func (g *gitFeature) cancelRemote() {
	if g.remoteCancel != nil {
		g.remoteCancel()
		g.remoteCancel = nil
	}
}

// runGitRemote runs one fetch, pull, push or merge with a Stop the user can
// press. Its completion is identified by its own sequence, so a refresh the
// user starts meanwhile never strands the busy label.
func (m *App) runGitRemote(label, done string, op func(context.Context, shellport.GitService) (gitrepo.SyncResult, error)) tea.Cmd {
	if m.git.panel == nil || m.git.panel.RemoteBusy() != "" {
		return nil
	}
	m.git.cancelChangesPreparation()
	m.ws.EnsureGit()
	service, logger := m.gitPanelService(), m.ws.Logger()
	if service == nil {
		return nil
	}
	m.git.cancelRemote()
	ctx, cancel := context.WithCancel(context.Background())
	m.git.remoteCancel = cancel
	m.git.remoteSeq++
	seq, workspaceGen := m.git.remoteSeq, m.workspaces.switchGen.Load()
	gen := m.git.refreshGen.Add(1)
	before := m.git.panel.Snapshot().Head
	m.git.readsInFlight++
	m.recordGitOperation(gen, label)
	m.git.panel.SetRemoteBusy(label)
	base := sourceControlResultMsg{gen: gen, remoteSeq: seq, workspaceGen: workspaceGen, remoteLabel: label}
	run := m.clientIOCommand(context.Background(), func(ioCtx context.Context) tea.Msg {
		stop := context.AfterFunc(ioCtx, cancel)
		defer stop()
		defer cancel()
		msg := base
		if err := ctx.Err(); err != nil {
			msg.err = err
			return msg
		}
		result, err := op(ctx, service)
		var uncertain *coreclient.UncertainError
		if errors.As(err, &uncertain) && uncertain.ResultKnown {
			if logger != nil {
				logger.Warn("GIT", "remote_cleanup_unconfirmed", "operation", label, "error", uncertain.Error())
			}
			// The core sent the original final result. An ACK failure is not
			// the result of the operation. Keep a decoded refusal or success.
			fault := uncertain.ResultFault
			switch {
			case fault == nil:
				err = nil
			case fault.Code == "cancelled":
				err = context.Canceled
			default:
				err = fault
			}
		}
		msg.err = err
		if err != nil {
			return msg
		}
		msg.completed, msg.notice, msg.conflicts = true, done, result.Conflicts
		if len(result.Conflicts) > 0 {
			msg.notice = fmt.Sprintf("%s stopped: %s", label, gitCountNoun(len(result.Conflicts), "conflicted file"))
		}
		readCtx, readCancel := m.git.sourceControlContext()
		defer readCancel()
		stopRead := context.AfterFunc(ioCtx, readCancel)
		defer stopRead()
		msg.snapshot, msg.err = service.Snapshot(readCtx)
		if label == gitPullLabel && msg.err == nil && len(msg.conflicts) == 0 {
			msg.pull, msg.notice = readGitPullResult(readCtx, service, before, msg.snapshot, done)
		}
		return msg
	})
	return func() tea.Msg {
		if msg := run(); msg != nil {
			return msg
		}
		// The joined owner declined admission after a workspace boundary.
		// A late result is discarded; a failed switch can still settle it.
		msg := base
		msg.err = context.Canceled
		return msg
	}
}

func (m *App) applyGitRemoteResult(msg sourceControlResultMsg) tea.Cmd {
	if msg.remoteSeq != m.git.remoteSeq || msg.workspaceGen != m.workspaces.switchGen.Load() || m.git.panel == nil {
		return nil
	}
	m.git.remoteCancel = nil
	m.git.panel.SetRemoteBusy("")
	if msg.completed && msg.tagChange != nil {
		m.git.recordTagChange(*msg.tagChange)
	}
	if msg.err != nil {
		if msg.completed {
			m.finishGitWithStatusError(msg)
			return nil
		}
		if uncertain, ok := errors.AsType[*coreclient.UncertainError](msg.err); ok {
			summary := msg.remoteLabel + " outcome unknown. Check the remote before you try again."
			if msg.remoteLabel == "Create worktree" {
				summary = "Check the worktree and setup results before you try again."
			}
			// The status operation could not confirm the result; do not
			// report that the Git effect failed or that Stop took effect.
			m.finishGitOperation(msg.gen, statuscenter.OperationFailed, summary)
			m.git.panel.SetRemoteError(summary)
			m.ws.Status().SetIssue(statuscenter.IssueSnapshot{ID: "git", Owner: statuscenter.ResourceRef{Kind: statuscenter.ResourceGit, ID: m.ws.RootPath()}, Severity: statuscenter.SeverityWarning, Summary: summary})
			if logger := m.ws.Logger(); logger != nil {
				logger.Warn("GIT", "remote_outcome_unknown", "operation", msg.remoteLabel, "error", uncertain.Error())
			}
			m.requestGitSnapshot(time.Now())
			return m.startGitSnapshotRead()
		}
		if errors.Is(msg.err, context.Canceled) {
			m.finishGitOperation(msg.gen, statuscenter.OperationCancelled, "")
			if m.Feedback != nil {
				m.Feedback.NotifyInfo(msg.remoteLabel + " stopped")
			}
			return m.refreshSourceControl()
		}
		summary, detail := gitRemoteFailureText(msg.remoteLabel, msg.err)
		if problem, ok := errors.AsType[*worktreeSetupError](msg.err); ok {
			summary = gitReason(problem.error)
		}
		m.finishGitOperation(msg.gen, statuscenter.OperationFailed, detail)
		m.ws.Status().SetIssue(statuscenter.IssueSnapshot{ID: "git", Owner: statuscenter.ResourceRef{Kind: statuscenter.ResourceGit, ID: m.ws.RootPath()}, Severity: statuscenter.SeverityError, Summary: summary, Detail: detail})
		// The panel keeps the failure through the refresh below, until the
		// next remote command starts or succeeds.
		m.git.panel.SetRemoteError(summary)
		if m.Feedback != nil {
			m.Feedback.NotifyErrorDetail(summary, detail)
		}
		if logger := m.ws.Logger(); logger != nil {
			logger.Warn("GIT", "remote_failed", "operation", msg.remoteLabel, "output", detail)
		}
		return m.refreshSourceControl()
	}
	m.finishGitOperation(msg.gen, statuscenter.OperationSucceeded, "")
	m.ws.Status().ResolveIssue("git")
	m.git.panel.SetRemoteError("")
	m.git.snapshotAt = time.Now()
	m.presentGitSnapshot(msg.snapshot)
	if m.Feedback != nil && msg.notice != "" {
		if len(msg.conflicts) > 0 {
			m.Feedback.NotifyError(msg.notice)
		} else if msg.pull.Tip != "" {
			m.notifyGitPull(msg)
		} else {
			m.Feedback.NotifyInfo(msg.notice)
		}
	}
	var cmds []tea.Cmd
	if msg.pull.Tip != "" {
		if target, ok := m.gitRefTargetNow(); ok {
			cmds = append(cmds, m.reviewSubmodules(target, true))
		}
	}
	if msg.pull.Tip != "" && m.gitLogVisible() {
		cmds = append(cmds, m.showGitPull(msg.pull))
	}
	if m.Tree != nil && m.Tree.Model != nil {
		cmds = append(cmds, m.Tree.Model.RefreshGitStatus())
	}
	if len(msg.conflicts) > 0 && !m.liveGitMerge(m.git.merge) {
		cmds = append(cmds, m.openGitMergeDialog())
	}
	return tea.Batch(cmds...)
}

// gitRemoteFailureText splits a remote failure into the sentence the user
// reads and the full text for details. The workspace writes the sentence
// first and Git's output after a blank line; an error without that shape
// still names the operation that failed.
func gitRemoteFailureText(label string, err error) (summary, detail string) {
	detail = gitErrorText(err)
	summary, _, _ = strings.Cut(detail, "\n\n")
	summary = strings.Join(strings.Fields(summary), " ")
	if command, reason, ok := strings.Cut(summary, " failed. "); ok && !strings.Contains(command, " ") {
		summary = label + " failed. " + reason // Amend runs git commit
	}
	if !strings.HasPrefix(summary, label+" failed") {
		if summary != "" {
			summary = strings.ToUpper(summary[:1]) + summary[1:]
		}
		summary = label + " failed. " + strings.TrimSuffix(summary, ".") + "."
	}
	return summary, detail
}

// pushGitBranch pushes the current branch to its upstream, or as a new branch
// to the usual remote.
func (m *App) pushGitBranch() tea.Cmd {
	return m.runGitRemote("Push", "Pushed "+m.git.panel.Snapshot().Branch, func(ctx context.Context, service shellport.GitService) (gitrepo.SyncResult, error) {
		return gitrepo.SyncResult{}, service.Push(ctx)
	})
}

func (m *App) handleGitSyncAction(action ui.Action) (tea.Cmd, bool) {
	switch action.ID {
	case gitpanel.ActionFetch:
		return m.runGitRemote("Fetch", "Fetched from remotes", func(ctx context.Context, service shellport.GitService) (gitrepo.SyncResult, error) {
			return gitrepo.SyncResult{}, service.Fetch(ctx)
		}), true
	case gitpanel.ActionPull:
		return m.runGitRemote(gitPullLabel, "Pulled from "+m.git.panel.Snapshot().Upstream, func(ctx context.Context, service shellport.GitService) (gitrepo.SyncResult, error) {
			return service.Pull(ctx)
		}), true
	case gitpanel.ActionPush:
		return m.pushGitBranch(), true
	case gitpanel.ActionStopRemote:
		m.git.cancelRemote()
		return nil, true
	case gitpanel.ActionResolve:
		return m.openGitMergeDialog(), true
	case gitpanel.ActionAbortOperation:
		m.confirmAbortGitOperation()
		return nil, true
	case gitpanel.ActionContinueOperation:
		return m.continueGitOperation(), true
	case gitpanel.ActionEditMessage:
		text, _ := action.Payload.(string)
		if port, ok := m.ws.(shellport.GitRepositories); ok && text == "" && !m.showingGitAllChanges() && m.git.panel.Snapshot().RepositoryRoot != "" {
			target := gitRefTarget{owner: m.workspaces.switchGen.Load(), repositoryGen: m.git.repositoryGen, root: m.git.panel.Snapshot().RepositoryRoot, port: port}
			return m.readGitCommitWorkflow(target, func(ctx context.Context, service shellport.GitService, msg *gitCommitWorkflowMsg) error {
				msg.seed = true
				if reader, ok := service.(shellport.GitReviewedCommit); ok {
					var err error
					msg.selectedMessage, err = reader.CommitMessageSeed(ctx)
					return err
				}
				return nil
			}), true
		}
		m.openGitMessageEditor(text)
		return nil, true
	case gitpanel.ActionBranchMenu:
		if branch, ok := action.Payload.(gitrepo.BranchSummary); ok {
			m.openGitBranchMenu(branch)
		}
		return nil, true
	}
	return nil, false
}

func (m *App) gitBranchMenuAt(mouse tea.Mouse) *ui.ContextMenuState {
	if !m.gitPanelOpen() || m.git.panel.Mode() != gitpanel.ModeBranches {
		return nil
	}
	rect, ok := m.screenRectOf(gitpanel.BranchesID)
	if !ok || !rect.Contains(mouse.X, mouse.Y) {
		return nil
	}
	item, ok := m.git.panel.BranchRows().ItemAtRow(mouse.Y - rect.Y)
	branch, isBranch := item.Payload.(gitrepo.BranchSummary)
	if !ok || !isBranch {
		return nil
	}
	return m.gitBranchMenu(branch)
}

func (m *App) openGitBranchMenu(branch gitrepo.BranchSummary) {
	m.openListRowMenu(m.git.panel.BranchRows(), "branch:"+branch.Name, m.gitBranchMenu(branch))
}

func (m *App) gitBranchMenu(branch gitrepo.BranchSummary) *ui.ContextMenuState {
	snapshot := m.git.panel.Snapshot()
	list := m.git.panel.BranchRows()
	selection := m.selectionSection(list.SelectionItems("branch:" + branch.Name))
	rows := list.ActionRows("branch:" + branch.Name)
	if len(rows) < 2 {
		return &ui.ContextMenuState{Title: branch.Name, Sections: append(m.gitBranchActions(snapshot, branch), selection)}
	}
	var names []string
	for _, row := range rows {
		names = append(names, strings.TrimPrefix(row.ID, "branch:"))
	}
	items := []ui.ContextMenuItem{m.withMenuIcon(ui.CopyIcon, ui.ContextMenuItem{Label: "Copy branch names", Action: func() { m.copyToClipboard(strings.Join(names, "\n")) }})}
	if _, ok := m.gitPanelService().(shellport.GitHistory); ok && len(names) == 2 {
		gen, repo := m.workspaces.switchGen.Load(), m.git.repositoryGen
		items = append(items, m.withMenuIcon(ui.CompareIcon, ui.ContextMenuItem{Label: "Compare selected branches", Action: func() {
			if gen == m.workspaces.switchGen.Load() && repo == m.git.repositoryGen {
				m.runDetachedAsyncCmd(m.readGitComparison(snapshot, gitrepo.BranchCompareQuery{Base: names[0], Target: names[1]}, names[0], names[1]))
			}
		}}))
	}
	if target, refs := m.gitRefTargetNow(); refs {
		var local []gitrepo.BranchSummary
		for _, branch := range snapshot.Branches {
			if !branch.Remote && !branch.Current && slices.Contains(names, branch.Name) {
				local = append(local, branch)
			}
		}
		if len(local) > 0 {
			items = append(items, ui.ContextMenuItem{Label: "Delete " + countNoun(len(local), "branch") + "…", Mark: m.menuMark(ui.TrashIcon), Danger: true, Action: func() { m.runDetachedAsyncCmd(m.deleteGitBranches(target, local)) }})
		}
	}
	return &ui.ContextMenuState{Title: countNoun(len(names), "branch"), Sections: []ui.ContextMenuSection{{Items: items}, selection}}
}

// gitBranchActions are the things to do with one branch. The Branches tab and
// the branch menu of the header have the same ones.
func (m *App) gitBranchActions(snapshot gitrepo.Snapshot, branch gitrepo.BranchSummary) []ui.ContextMenuSection {
	var sections []ui.ContextMenuSection
	add := func(items ...ui.ContextMenuItem) {
		if len(items) > 0 {
			sections = append(sections, ui.ContextMenuSection{Items: items})
		}
	}
	target, refs := m.gitRefTargetNow()
	_, reads := m.gitPanelService().(shellport.GitHistory)
	var open []ui.ContextMenuItem
	if !branch.Current {
		open = append(open, m.withMenuIcon(ui.BranchIcon, ui.ContextMenuItem{Label: "Switch to " + branch.Name, Action: func() { m.startGitCheckout(branch) }}))
	}
	if refs {
		open = append(open, m.withMenuIcon(ui.AddIcon, ui.ContextMenuItem{Label: "New branch from " + branch.Name + "…", Action: func() { m.openGitNewBranch(target, branch.Tip, branch.Name) }}))
	}
	if reads && refs {
		open = append(open, m.withMenuIcon(ui.HistoryIcon, ui.ContextMenuItem{Label: "Show history", Action: func() { m.showGitBranchHistory(target, branch.Name) }}))
	}
	add(open...)
	if !branch.Current && snapshot.Operation == "" && !snapshot.Detached && !strings.HasPrefix(snapshot.Branch, "detached@") {
		var join []ui.ContextMenuItem
		if reads {
			join = append(join, m.withMenuIcon(ui.CompareIcon, ui.ContextMenuItem{Label: "Compare with " + snapshot.Branch, Action: func() { m.runDetachedAsyncCmd(m.compareGitBranches(snapshot, branch)) }}))
		}
		join = append(join, m.withMenuIcon(ui.MergeIcon, ui.ContextMenuItem{Label: "Merge into " + snapshot.Branch + "…", Action: func() { m.openGitMergeOptions(snapshot, branch) }}))
		if refs {
			join = append(join, ui.ContextMenuItem{Label: "Rebase " + snapshot.Branch + " onto this…", Action: func() { m.runDetachedAsyncCmd(m.rebaseGitBranch(target, snapshot, branch)) }})
		}
		add(join...)
	}
	names := []ui.ContextMenuItem{m.withMenuIcon(ui.CopyIcon, ui.ContextMenuItem{Label: "Copy branch name", Action: func() { m.copyToClipboard(branch.Name) }})}
	if refs && !branch.Remote {
		names = append(names, m.gitBranchManageItems(target, branch)...)
	}
	add(names...)
	return sections
}

// gitRefTargetNow is the open repository for branch, tag and stash actions.
func (m *App) gitRefTargetNow() (gitRefTarget, bool) {
	port, ok := m.ws.(shellport.GitRepositories)
	_, actions := m.gitPanelService().(shellport.GitRefActions)
	root := m.git.panel.Snapshot().RepositoryRoot
	return gitRefTarget{owner: m.workspaces.switchGen.Load(), repositoryGen: m.git.repositoryGen, root: root, port: port}, ok && actions && root != ""
}

// confirmAbortGitOperation asks before abandoning the merge: resolutions
// already written to the working tree are discarded with it.
func (m *App) confirmAbortGitOperation() {
	snapshot := m.git.panel.Snapshot()
	if snapshot.Operation == "" {
		return
	}
	doing := strings.ToLower(gitOperationName(snapshot.Operation))
	owner, gen := m.workspaces.switchGen.Load(), m.git.repositoryGen
	m.askGit(gitQuestion{
		title: "Abort " + doing, question: "Abort the " + doing + "?",
		note: "The branch goes back to how it was before. Conflicts that you resolved are lost.", danger: true,
		current: func() bool { return gen == m.git.repositoryGen && m.gitPushCurrent(owner, snapshot.RepositoryRoot) },
		answers: []gitAnswer{{label: "Abort " + doing, danger: true, run: func() tea.Cmd {
			m.closeGitMergeDialog()
			return m.sourceControlMutation("Aborted the "+doing, nil, func(ctx context.Context, service shellport.GitService) error {
				return service.AbortOperation(ctx)
			})
		}}},
	})
}

func gitOperationName(operation string) string {
	switch operation {
	case gitrepo.OperationRebase:
		return "Rebase"
	case gitrepo.OperationCherryPick:
		return "Cherry-pick"
	case gitrepo.OperationRevert:
		return "Revert"
	}
	return "Merge"
}

func (m *App) continueGitOperation() tea.Cmd {
	snapshot := m.git.panel.Snapshot()
	if snapshot.Operation == "" {
		return nil
	}
	m.closeGitMergeDialog()
	name := strings.ToLower(gitOperationName(snapshot.Operation))
	return m.sourceControlMutation("Completed the "+name, nil, func(ctx context.Context, service shellport.GitService) error {
		return service.ContinueOperation(ctx)
	})
}

// gitMessageEditorMsg carries the editor's decision and edited text.
type gitMessageEditorMsg struct {
	window                      *wm.FloatingWindow
	grouped                     bool
	workspaceGen, repositoryGen uint64
	root                        string
	action, text                string
}

// openGitMessageEditor shows the full commit message in its own dialog. The
// panel draft is the authority; the dialog edits a copy.
func (m *App) openGitMessageEditor(text string) {
	if m.overlayHost == nil || m.git.panel == nil {
		return
	}
	tokens := ui.NewTokenSet(m.Theme)
	snapshot := m.git.panel.Snapshot()
	scope := gitMessageEditorMsg{grouped: m.showingGitAllChanges(), workspaceGen: m.workspaces.switchGen.Load(),
		repositoryGen: m.git.repositoryGen, root: snapshot.RepositoryRoot}
	canCommit := scope.grouped || snapshot.Operation == "" && len(snapshot.ConflictedPaths()) == 0
	body := gitpanel.NewMessageEditor(tokens, text, canCommit, func(action, text string) tea.Cmd {
		decision := scope
		decision.action, decision.text = action, text
		return func() tea.Msg { return decision }
	})
	w, h := min(96, max(40, m.width-6)), min(28, max(10, m.height-4))
	title := "Commit message"
	if scope.grouped {
		title = "Commit message for all repositories"
	}
	frame := ui.NewWindowFrameWidget(m.Theme, "git-message-editor/frame", ui.FrameDialog, title, body, nil, false, w, h)
	frame.Host().Focus(gitpanel.MessageEditorID)
	fw := wm.NewFloatingWindow(string(gitMessageEditorOverlay), "", frame, w, h, wm.WithDecoration(true), wm.WithMovable(true), wm.WithResizable(true), wm.WithModal(true), wm.WithFocusable(true), wm.WithClosable(false), wm.WithClickOutside(wm.ClickOutsideIgnore))
	scope.window = fw
	m.placeWindow(fw)
	m.overlayHost.Open(gitMessageEditorOverlay, fw, ui.ModalDialogPolicy(), nil)
}

func (m *App) applyGitMessageEditor(msg gitMessageEditorMsg) tea.Cmd {
	if m.overlayHost == nil || msg.window == nil || m.overlayHost.Window(gitMessageEditorOverlay) != msg.window {
		return nil
	}
	m.overlayHost.Close(gitMessageEditorOverlay)
	if m.git.panel == nil || msg.workspaceGen != m.workspaces.switchGen.Load() || msg.action == gitpanel.ActionMessageCancel {
		return nil
	}
	if msg.grouped != m.showingGitAllChanges() || m.git.repositoryGen != msg.repositoryGen ||
		!msg.grouped && msg.root != m.git.panel.Snapshot().RepositoryRoot {
		m.gitRefused("Could not apply the message", errors.New("the repository changed. Open the message again"))
		return nil
	}
	m.git.panel.SetMessage(msg.text)
	if msg.action != gitpanel.ActionMessageCommit {
		return nil
	}
	if msg.grouped {
		m.commitGitRepositories(msg.text)
		return nil
	}
	request, err := m.gitCommitRequest()
	if err != nil {
		m.gitRefused("Could not commit", err)
		return nil
	}
	m.git.panel.SetBusy("Committing")
	return m.commitGit(request)
}

// gitMergeDialog is the open conflict resolver and its workspace generation.
type gitMergeDialog struct {
	resolver     *gitmerge.Resolver
	frame        *ui.WindowFrameWidget
	workspaceGen uint64
	sequence     uint64
}

type gitMergeDecisionMsg struct {
	dialog   *gitMergeDialog
	decision gitmerge.Decision
}

type gitConflictLoadedMsg struct {
	dialog   *gitMergeDialog
	sequence uint64
	file     gitrepo.ConflictFile
	prepared diffview.Prepared
	err      error
}

type gitConflictSavedMsg struct {
	dialog   *gitMergeDialog
	path     string
	snapshot gitrepo.Snapshot
	err      error
}

func (m *App) liveGitMerge(dialog *gitMergeDialog) bool {
	return dialog != nil && m.git.merge == dialog && dialog.workspaceGen == m.workspaces.switchGen.Load() &&
		m.overlayHost != nil && m.overlayHost.IsOpen(gitMergeOverlay)
}

func (m *App) closeGitMergeDialog() {
	if m.git.merge != nil && m.overlayHost != nil {
		m.overlayHost.Close(gitMergeOverlay)
	}
	m.git.merge = nil
}

// openGitMergeDialog opens (or focuses) the resolver for the operation that
// stopped, loading the first conflicted file.
func (m *App) openGitMergeDialog() tea.Cmd {
	if m.overlayHost == nil || m.git.panel == nil {
		return nil
	}
	snapshot := m.git.panel.Snapshot()
	if snapshot.Operation == "" && len(snapshot.ConflictedPaths()) == 0 {
		return nil
	}
	if m.liveGitMerge(m.git.merge) {
		m.syncGitMergeDialog(snapshot)
		return nil
	}
	dialog := &gitMergeDialog{workspaceGen: m.workspaces.switchGen.Load()}
	tokens := ui.NewTokenSet(m.Theme)
	dialog.resolver = gitmerge.New(tokens, func(decision gitmerge.Decision) tea.Cmd {
		return func() tea.Msg { return gitMergeDecisionMsg{dialog: dialog, decision: decision} }
	})
	w, h := min(150, max(50, m.width-4)), min(46, max(14, m.height-4))
	dialog.frame = ui.NewWindowFrameWidget(m.Theme, "git-merge/frame", ui.FrameDialog, "Resolve conflicts", dialog.resolver, nil, true, w, h)
	dialog.frame.Host().Focus(dialog.resolver.DocumentID())
	fw := wm.NewFloatingWindow(string(gitMergeOverlay), "", dialog.frame, w, h, wm.WithDecoration(true), wm.WithMovable(true), wm.WithResizable(true), wm.WithModal(true), wm.WithFocusable(true), wm.WithClosable(true), wm.WithClickOutside(wm.ClickOutsideIgnore))
	m.placeWindow(fw)
	m.overlayHost.Open(gitMergeOverlay, fw, ui.ModalDialogPolicy(), func() {
		if m.git.merge == dialog {
			m.git.merge = nil
		}
	})
	m.git.merge = dialog
	return m.syncGitMergeDialog(snapshot)
}

// syncGitMergeDialog follows a new snapshot: the operation's end closes the
// dialog, and a resolver without a loaded file reads the first conflict.
func (m *App) syncGitMergeDialog(snapshot gitrepo.Snapshot) tea.Cmd {
	dialog := m.git.merge
	if !m.liveGitMerge(dialog) {
		return nil
	}
	if snapshot.Operation == "" && len(snapshot.ConflictedPaths()) == 0 {
		m.closeGitMergeDialog()
		return nil
	}
	conflicts := snapshot.ConflictedPaths()
	dialog.resolver.SetConflicts(snapshot.Operation, conflicts)
	m.git.markMergeDirty()
	if _, loaded := dialog.resolver.File(); loaded || dialog.resolver.Loading() != "" || len(conflicts) == 0 {
		return nil
	}
	return m.loadGitConflict(dialog, conflicts[0])
}

func (g *gitFeature) markMergeDirty() {
	if dialog := g.merge; dialog != nil && dialog.frame != nil {
		dialog.frame.Host().MarkLayout()
		dialog.frame.MarkContentDirty()
	}
}

func (m *App) loadGitConflict(dialog *gitMergeDialog, path string) tea.Cmd {
	m.ws.EnsureGit()
	service := m.gitPanelService()
	if service == nil {
		return nil
	}
	dialog.sequence++
	sequence := dialog.sequence
	dialog.resolver.SetLoading(path)
	m.git.markMergeDirty()
	return func() tea.Msg {
		ctx, cancel := m.git.sourceControlContext()
		defer cancel()
		file, err := service.ConflictFile(ctx, path)
		var prepared diffview.Prepared
		if err == nil {
			prepared, err = gitmerge.Prepare(ctx, file)
		}
		return gitConflictLoadedMsg{dialog: dialog, sequence: sequence, file: file, prepared: prepared, err: err}
	}
}

func (m *App) applyGitConflictLoaded(msg gitConflictLoadedMsg) tea.Cmd {
	if !m.liveGitMerge(msg.dialog) || msg.sequence != msg.dialog.sequence {
		return nil
	}
	if msg.err != nil {
		msg.dialog.resolver.SetError(msg.err)
	} else {
		msg.dialog.resolver.SetFile(msg.file, msg.prepared)
		msg.dialog.frame.Host().Focus(msg.dialog.resolver.DocumentID())
	}
	m.git.markMergeDirty()
	return nil
}

func (m *App) applyGitMergeDecision(msg gitMergeDecisionMsg) tea.Cmd {
	dialog := msg.dialog
	if !m.liveGitMerge(dialog) {
		return nil
	}
	decision := msg.decision
	switch decision.Kind {
	case gitmerge.DecideSelect:
		return m.loadGitConflict(dialog, decision.Path)
	case gitmerge.DecideClose:
		m.closeGitMergeDialog()
	case gitmerge.DecideOpen:
		root := m.git.panel.Snapshot().RepositoryRoot
		m.closeGitMergeDialog()
		m.openFileAtLine(filepath.Join(root, filepath.FromSlash(decision.Path)), decision.Line)
	case gitmerge.DecideAbort:
		m.confirmAbortGitOperation()
	case gitmerge.DecideSuggest:
		if target, ok := m.gitRefTargetNow(); ok {
			m.askGitHelp(target, workspace.GitHelpRequest{Conflict: decision.Path, Fingerprint: decision.Fingerprint}, dialog)
		}
	case gitmerge.DecideSimple:
		return m.gitSimpleConflicts(dialog, nil)
	case gitmerge.DecideComplete:
		return m.continueGitOperation()
	case gitmerge.DecideSave:
		if path := m.gitDirtyEditor([]gitrepo.Change{{Path: decision.Path, AbsolutePath: filepath.Join(m.git.panel.Snapshot().RepositoryRoot, filepath.FromSlash(decision.Path))}}); path != "" {
			dialog.resolver.SetError(fmt.Errorf("%s has unsaved changes. Save the file or close it first", path))
			m.git.markMergeDirty()
			return nil
		}
		dialog.resolver.SetBusy("Saving " + decision.Path)
		m.git.markMergeDirty()
		owner, service := m.ws, m.gitPanelService()
		root := m.git.repository
		return func() tea.Msg {
			ctx, cancel := m.git.sourceControlContext()
			defer cancel()
			var err error
			if root != "" {
				_, err = owner.(shellport.GitRepositorySafety).ResolveGitConflictAt(ctx, root, decision.Path, decision.Fingerprint, decision.Choices)
			} else {
				_, err = owner.ResolveGitConflict(ctx, decision.Path, decision.Fingerprint, decision.Choices)
			}
			var snapshot gitrepo.Snapshot
			if err == nil {
				snapshot, err = service.Snapshot(ctx)
			}
			return gitConflictSavedMsg{dialog: dialog, path: decision.Path, snapshot: snapshot, err: err}
		}
	}
	m.git.markMergeDirty()
	return nil
}

func (m *App) applyGitConflictSaved(msg gitConflictSavedMsg) tea.Cmd {
	if !m.liveGitMerge(msg.dialog) {
		return nil
	}
	resolver := msg.dialog.resolver
	if msg.err != nil {
		if errors.Is(msg.err, gitrepo.ErrReviewStale) {
			resolver.SetError(fmt.Errorf("%s changed. Review the file and choose the changes again", msg.path))
			m.git.markMergeDirty()
			return m.loadGitConflict(msg.dialog, msg.path)
		}
		resolver.SetError(msg.err)
		m.git.markMergeDirty()
		return nil
	}
	resolver.SetBusy("")
	if m.Feedback != nil {
		m.Feedback.NotifyInfo("Resolved " + msg.path + " · recoverable in Local History")
	}
	// Syncing first returns the read of the next conflicted file as this
	// result's command; presenting the snapshot then finds it already loading.
	cmds := []tea.Cmd{m.syncGitMergeDialog(msg.snapshot)}
	m.presentGitSnapshot(msg.snapshot)
	if m.Tree != nil && m.Tree.Model != nil {
		cmds = append(cmds, m.Tree.Model.RefreshGitStatus())
	}
	return tea.Batch(cmds...)
}
