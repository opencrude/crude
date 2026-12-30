package viewmodel

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/screens/gitpanel"
	"crude/tui/ui"
	"crude/tui/wm"
)

const (
	gitCommitActionOverlay ui.OverlayID = "git-commit-action"
	gitAmendEditorOverlay  ui.OverlayID = "git-amend-message"
)

type gitCommitActionPreviewMsg struct {
	target    gitRefTarget
	sequence  uint64
	selection gitrepo.CommitSelection
	preview   gitrepo.CommitActionPreview
	subject   string
	decision  string
	message   string
	// inline is an amend in the Git panel. Without a message it reads the last
	// commit for the message box; with one it is Commit. files is the number of
	// files of that commit and stage names those it stages first.
	inline bool
	stage  []string
	files  int
	err    error
}

func (m *App) openGitCommitActions() tea.Cmd {
	if !m.gitLogVisible() {
		return nil
	}
	commit, ok := m.git.panel.SelectedCommit()
	if !ok {
		return nil
	}
	rect, ok := m.screenRectOf(gitpanel.HistoryID)
	if !ok {
		return nil
	}
	return m.openContextMenuState(tea.Mouse{X: rect.X + 1, Y: rect.Y + min(max(0, rect.H-1), max(0, m.git.panel.SelectedCommitRow()))}, m.gitCommitMenu(commit))
}

func (m *App) gitCommitMenuAt(mouse tea.Mouse) *ui.ContextMenuState {
	if !m.gitLogVisible() {
		return nil
	}
	rect, ok := m.screenRectOf(gitpanel.HistoryID)
	if !ok || !rect.Contains(mouse.X, mouse.Y) {
		return nil
	}
	commit, ok := m.git.panel.CommitAt(mouse.Y - rect.Y)
	if !ok {
		return nil
	}
	return m.gitCommitMenu(commit)
}

func (m *App) gitCommitMenu(commit gitrepo.CommitSummary) *ui.ContextMenuState {
	snapshot := m.git.panel.Snapshot()
	if snapshot.RepositoryRoot == "" || snapshot.Head == "" {
		return nil
	}
	port, canResolve := m.ws.(shellport.GitRepositories)
	target := gitRefTarget{owner: m.workspaces.switchGen.Load(), repositoryGen: m.git.repositoryGen, root: snapshot.RepositoryRoot, port: port}
	base := gitCommitActionPreviewMsg{target: target, subject: commit.Subject,
		selection: gitrepo.CommitSelection{Commit: commit.Hash, Head: snapshot.Head, Branch: snapshot.Branch}}
	run := func(action func()) func() {
		return func() {
			if !m.gitRefTargetCurrent(target) {
				m.gitRefused("Git did not start", gitrepo.ErrCommitActionStale)
				return
			}
			action()
		}
	}
	list := m.git.panel.HistoryRows()
	rows := list.ActionRows(commit.Hash)
	if len(rows) > 1 {
		var hashes, subjects []string
		for _, r := range rows {
			hashes = append(hashes, r.ID)
			subjects = append(subjects, r.Label)
		}
		menu := ui.QuickMenu(fmt.Sprintf("%d commits", len(rows)), ui.ContextMenuItem{Label: "Copy commit hashes", Action: run(func() { m.copyToClipboard(strings.Join(hashes, "\n")) })}, ui.ContextMenuItem{Label: "Copy subjects", Action: run(func() { m.copyToClipboard(strings.Join(subjects, "\n")) })})
		if _, ok := m.gitPanelService().(shellport.GitHistory); ok && len(rows) == 2 {
			menu.Sections[0].Items = append(menu.Sections[0].Items, ui.ContextMenuItem{Label: "Compare selected commits", Action: run(func() {
				m.runDetachedAsyncCmd(m.readGitComparison(snapshot, gitrepo.BranchCompareQuery{Base: hashes[1], Target: hashes[0]}, gitRefCommitDetail(hashes[1]), gitRefCommitDetail(hashes[0])))
			})})
		}
		menu.Sections = append(menu.Sections, ui.ContextMenuSection{Items: list.SelectionItems(commit.Hash)})
		return menu
	}
	menu := ui.QuickMenu("Commit "+gitRefCommitDetail(commit.Hash),
		ui.ContextMenuItem{Label: "Open commit", Action: run(func() { m.runDetachedAsyncCmd(m.openGitCommitReview(commit)) })},
		ui.ContextMenuItem{Label: "Copy commit hash", Action: run(func() { m.copyToClipboard(commit.Hash) })},
	)
	menu.Sections = append(menu.Sections, ui.ContextMenuSection{Items: list.SelectionItems(commit.Hash)})
	menu.Sections[0].SectionLabel = gitRefCommitDetail(commit.Hash) + "  " + gitRefStashSubject(commit.Subject)
	if !canResolve {
		return menu
	}
	menu.Sections[0].Items = append(menu.Sections[0].Items,
		ui.ContextMenuItem{Label: "Compare with revision…", Action: run(func() { m.promptGitCommitComparison(target, snapshot, commit.Hash) })},
		ui.ContextMenuItem{Label: "Check out this commit…", Action: run(func() { m.runDetachedAsyncCmd(m.readRevisionCheckout(target, commit.Hash)) })},
	)
	refs := []ui.ContextMenuItem{
		m.gitCreateRefItem(target, commit.Hash, "Create branch here…", false, false),
		m.gitCreateRefItem(target, commit.Hash, "Create tag here…", true, false),
		m.gitCreateRefItem(target, commit.Hash, "Create annotated tag here…", true, true),
	}
	for i := range refs {
		refs[i].Detail = ""
		refs[i].Action = run(refs[i].Action)
	}
	menu.Sections[0].Items = append(menu.Sections[0].Items, ui.MenuGroup("Create from commit", refs...))
	if snapshot.Detached || snapshot.Branch == "" {
		return menu
	}
	var edits []ui.ContextMenuItem
	if _, ok := m.gitPanelService().(shellport.GitCommitActions); ok {
		for _, kind := range []gitrepo.CommitAction{gitrepo.CommitReword, gitrepo.CommitAmend, gitrepo.CommitUndo, gitrepo.CommitCherryPick, gitrepo.CommitRevert} {
			detail := ""
			if commit.Hash != snapshot.Head && (kind == gitrepo.CommitAmend || kind == gitrepo.CommitUndo) {
				detail = "Latest commit only"
			}
			edits = append(edits, ui.ContextMenuItem{Label: gitCommitActionLabel(kind) + "…", Detail: detail, Disabled: detail != "", Action: run(func() { m.runDetachedAsyncCmd(m.startGitCommitAction(base, kind)) })})
		}
	}
	if _, ok := m.gitPanelService().(shellport.GitRebasePlanner); ok {
		detail := ""
		if commit.Hash == snapshot.Head {
			detail = "Select an earlier commit"
		}
		edits = append(edits, ui.ContextMenuItem{Label: "Interactive rebase from here…", Detail: detail, Disabled: detail != "", Action: run(func() {
			m.runDetachedAsyncCmd(m.openGitRebasePlan(commit))
		})})
	}
	if len(edits) > 0 {
		menu.Sections = append(menu.Sections, ui.ContextMenuSection{Items: edits})
	}
	return menu
}

// startGitCommitAction reads what the action would do, and then asks.
func (m *App) startGitCommitAction(msg gitCommitActionPreviewMsg, kind gitrepo.CommitAction) tea.Cmd {
	m.git.commitActionPreviewSeq++
	msg.sequence, msg.selection.Action = m.git.commitActionPreviewSeq, kind
	return m.readGitCommitActionPreview(msg)
}

func gitCommitActionLabel(action gitrepo.CommitAction) string {
	switch action {
	case gitrepo.CommitUndo:
		return "Undo last commit"
	case gitrepo.CommitCherryPick:
		return "Cherry-pick"
	case gitrepo.CommitRevert:
		return "Revert"
	case gitrepo.CommitReword:
		return "Edit message"
	default:
		return "Amend"
	}
}

// gitCommitActionFailure is the title of the window that says why it did not run.
func gitCommitActionFailure(action gitrepo.CommitAction) string {
	switch action {
	case gitrepo.CommitUndo:
		return "Could not undo the commit"
	case gitrepo.CommitCherryPick:
		return "Could not cherry-pick the commit"
	case gitrepo.CommitRevert:
		return "Could not revert the commit"
	case gitrepo.CommitReword:
		return "Could not edit the message"
	default:
		return "Could not amend the commit"
	}
}

func (m *App) gitCommitActionCurrent(msg gitCommitActionPreviewMsg) bool {
	if msg.sequence != m.git.commitActionPreviewSeq || !m.gitRefTargetCurrent(msg.target) {
		return false
	}
	snapshot := m.git.panel.Snapshot()
	return !snapshot.Detached && snapshot.Head == msg.selection.Head && snapshot.Branch == msg.selection.Branch
}

func (m *App) gitCommitActionReady(msg gitCommitActionPreviewMsg) error {
	if !m.gitCommitActionCurrent(msg) {
		return gitrepo.ErrCommitActionStale
	}
	if m.git.panel.Writing() || m.git.panel.RemoteBusy() != "" {
		return errors.New("finish the current Git action and try again")
	}
	return nil
}

func resolveGitCommitActions(target gitRefTarget) (shellport.GitCommitActions, error) {
	service, err := target.port.ResolveGitRepository(target.root)
	if err != nil {
		return nil, err
	}
	if actions, ok := service.(shellport.GitCommitActions); ok {
		return actions, nil
	}
	return nil, errors.New("commit actions are unavailable for this repository")
}

func (m *App) readGitCommitActionPreview(msg gitCommitActionPreviewMsg) tea.Cmd {
	if err := m.gitCommitActionReady(msg); err != nil {
		m.gitRefused(gitCommitActionFailure(msg.selection.Action), err)
		return nil
	}
	m.git.panel.SetBusy("Checking the commit")
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, defaultSourceControlTimeout)
		defer cancel()
		service, err := resolveGitCommitActions(msg.target)
		if err != nil {
			msg.err = err
			return msg
		}
		msg.preview, msg.err = service.PreviewCommitAction(ctx, msg.selection)
		return msg
	})
}

func (m *App) applyGitCommitActionPreview(msg gitCommitActionPreviewMsg) tea.Cmd {
	if m.overlayHost == nil || msg.sequence != m.git.commitActionPreviewSeq {
		return nil
	}
	if msg.decision == "" {
		m.git.panel.SetBusy("")
	} else {
		if !m.overlayHost.IsOpen(gitAmendEditorOverlay) {
			return nil
		}
		m.overlayHost.Close(gitAmendEditorOverlay)
		if msg.decision != gitpanel.ActionMessageSave {
			return nil
		}
	}
	what, err := gitCommitActionFailure(msg.selection.Action), msg.err
	if err == nil && (!m.gitCommitActionCurrent(msg) || msg.preview.RepositoryRoot != msg.target.root || msg.preview.Token == "") {
		err = gitrepo.ErrCommitActionStale
	}
	if !m.gitAnswer(m.gitRefTargetCurrent(msg.target), what, err) {
		return nil
	}
	if msg.inline {
		switch {
		case msg.message == "":
			m.git.panel.BeginAmend(msg.selection.Head, strings.TrimRight(msg.preview.Message, "\n"))
		case msg.preview.Published == "":
			// Only this repository has the commit, and Commit was the decision.
			return m.applyGitCommitAction(msg)
		default:
			m.confirmGitCommitAction(msg)
		}
		return nil
	}
	if msg.selection.Action == gitrepo.CommitAmend || msg.selection.Action == gitrepo.CommitReword {
		if msg.decision == "" {
			m.editGitAmendMessage(msg)
			return nil
		}
		if strings.TrimSpace(msg.message) == "" {
			m.gitRefused(what, errors.New("a commit needs a message. Nothing changed"))
			return nil
		}
	}
	if msg.selection.Action == gitrepo.CommitReword {
		if strings.TrimSpace(msg.message) == strings.TrimSpace(msg.preview.Message) {
			m.Feedback.NotifyInfo("The message did not change")
			return nil
		}
		if msg.preview.Published == "" && msg.preview.Signed == 0 {
			// Only this repository has these commits, and Save was the decision.
			return m.applyGitCommitAction(msg)
		}
	}
	m.confirmGitCommitAction(msg)
	return nil
}

func (m *App) editGitAmendMessage(msg gitCommitActionPreviewMsg) {
	title := "Amend message: " + gitRefCommitDetail(msg.selection.Commit)
	if msg.selection.Action == gitrepo.CommitReword {
		title = "Edit message: " + gitRefCommitDetail(msg.selection.Commit)
	}
	// Save hands the draft on. A commit that other people can have, and any
	// amend, still asks before it is replaced.
	body := gitpanel.NewMessageEditor(ui.NewTokenSet(m.Theme), msg.preview.Message, false, func(action, text string) tea.Cmd {
		result := msg
		result.decision, result.message = action, text
		return func() tea.Msg { return result }
	})
	w, h := min(96, max(40, m.width-6)), min(28, max(10, m.height-4))
	frame := ui.NewWindowFrameWidget(m.Theme, "git-amend-message/frame", ui.FrameDialog, title, body, nil, false, w, h)
	frame.Host().Focus(gitpanel.MessageEditorID)
	fw := wm.NewFloatingWindow(string(gitAmendEditorOverlay), "", frame, w, h, wm.WithDecoration(false), wm.WithMovable(true), wm.WithResizable(true), wm.WithModal(true), wm.WithFocusable(true), wm.WithClosable(false), wm.WithClickOutside(wm.ClickOutsideIgnore))
	wm.CenterOnScreen(fw, m.width, m.height)
	m.overlayHost.Open(gitAmendEditorOverlay, fw, ui.ModalDialogPolicy(), nil)
}

func (m *App) confirmGitCommitAction(msg gitCommitActionPreviewMsg) {
	label := gitCommitActionLabel(msg.selection.Action)
	question := "Copy this commit's changes to " + msg.selection.Branch + "?"
	detail := gitRefCommitDetail(msg.selection.Commit) + " " + gitRefStashSubject(msg.subject)
	severity := ui.ConfirmPromptQuestion
	switch msg.selection.Action {
	case gitrepo.CommitUndo:
		question = "Move " + msg.selection.Branch + " back to " + gitRefCommitDetail(msg.preview.Parent) + "?"
		detail += "\nFiles and the index stay unchanged. The original commit stays on " + msg.preview.RecoveryBranch + "."
		severity = ui.ConfirmPromptWarning
	case gitrepo.CommitRevert:
		question = "Create a commit that reverses these changes on " + msg.selection.Branch + "?"
	case gitrepo.CommitReword:
		question = "Give " + gitCountNoun(msg.preview.Rewrites, "commit") + " a new ID?"
		severity = ui.ConfirmPromptWarning
		detail = "This commit and the ones after it get new IDs. The files stay the same."
		if msg.preview.Published != "" {
			detail += "\n" + msg.preview.Published + " already has them. You will need to replace that branch when you push, and other people must fetch again."
		}
		if msg.preview.Signed != 0 {
			detail += "\n" + gitCountNoun(msg.preview.Signed, "commit") + " will lose the signature."
		}
	case gitrepo.CommitAmend:
		question = "Replace the latest commit on " + msg.selection.Branch + "?"
		severity = ui.ConfirmPromptWarning
		detail += "\nThis changes the commit ID."
		if msg.preview.Published != "" {
			detail += "\n" + msg.preview.Published + " already has this commit. You will need to replace that branch when you push, and other people must fetch again."
		}
		if files := max(msg.files, msg.preview.Staged); files != 0 {
			detail += "\nThe commit also gets the changes of " + gitCountNoun(files, "file") + "."
		}
	}
	frame := ui.BuildConfirmFrame(m.Theme, ui.ConfirmFrameSpec{Title: label, Question: question, Detail: detail, Severity: severity,
		Width: min(72, max(36, m.width-4)), FocusedIndex: 1,
		Buttons: []ui.ConfirmButtonSpec{{Label: label, ActionID: ui.ConfirmActionYes}, {Label: "Cancel", ActionID: ui.ConfirmActionCancel}},
	})
	m.openOneShotConfirm(gitCommitActionOverlay, frame, func(index int) tea.Cmd {
		if index != 0 {
			return nil
		}
		return m.applyGitCommitAction(msg)
	})
}

func (m *App) applyGitCommitAction(msg gitCommitActionPreviewMsg) tea.Cmd {
	if err := m.gitCommitActionReady(msg); err != nil {
		m.gitRefused(gitCommitActionFailure(msg.selection.Action), err)
		return nil
	}
	done := map[gitrepo.CommitAction]string{
		gitrepo.CommitReword: "Changed the commit message", gitrepo.CommitAmend: "Amended the latest commit",
		gitrepo.CommitUndo: "Undid the latest commit", gitrepo.CommitRevert: "Reverted " + gitRefCommitDetail(msg.selection.Commit),
		gitrepo.CommitCherryPick: "Copied " + gitRefCommitDetail(msg.selection.Commit) + " to " + msg.selection.Branch,
	}[msg.selection.Action]
	return m.runGitRemote(gitCommitActionLabel(msg.selection.Action), done, func(ctx context.Context, _ shellport.GitService) (gitrepo.SyncResult, error) {
		if msg.target.owner != m.workspaces.switchGen.Load() {
			return gitrepo.SyncResult{}, context.Canceled
		}
		service, err := resolveGitCommitActions(msg.target)
		if err != nil {
			return gitrepo.SyncResult{}, err
		}
		token := msg.preview.Token
		if len(msg.stage) != 0 {
			if token, err = stageForAmend(ctx, service, msg); err != nil {
				return gitrepo.SyncResult{}, err
			}
		}
		return service.ApplyCommitAction(ctx, msg.selection, token, msg.message)
	})
}

// stageForAmend stages the files that the person chose, only while the commit
// and the index are still the ones of the preview. It returns the new token.
func stageForAmend(ctx context.Context, actions shellport.GitCommitActions, msg gitCommitActionPreviewMsg) (string, error) {
	index, ok := actions.(shellport.GitService)
	if !ok {
		return "", errors.New("staging is unavailable for this repository")
	}
	now, err := actions.PreviewCommitAction(ctx, msg.selection)
	if err == nil && now.Token != msg.preview.Token {
		err = gitrepo.ErrCommitActionStale
	}
	if err == nil {
		err = index.Stage(ctx, msg.stage...)
	}
	if err == nil {
		now, err = actions.PreviewCommitAction(ctx, msg.selection)
	}
	return now.Token, err
}

// gitAmendMessage is the open repository's last commit for an amend in the
// panel, which Commit replaces without another window.
func (m *App) gitAmendMessage() (gitCommitActionPreviewMsg, bool) {
	target, ok := m.gitCommitTarget()
	snapshot := m.git.panel.Snapshot()
	msg := gitCommitActionPreviewMsg{target: target, inline: true,
		selection: gitrepo.CommitSelection{Commit: snapshot.Head, Head: snapshot.Head, Branch: snapshot.Branch}}
	for _, commit := range snapshot.RecentCommits {
		if commit.Hash == snapshot.Head {
			msg.subject = commit.Subject
		}
	}
	return msg, ok
}

// beginGitAmend puts the message of the last commit in the panel.
func (m *App) beginGitAmend() tea.Cmd {
	msg, ok := m.gitAmendMessage()
	if !ok {
		return nil
	}
	return m.startGitCommitAction(msg, gitrepo.CommitAmend)
}

// amendGit replaces the last commit with what Commit showed.
func (m *App) amendGit(request gitpanel.CommitRequest) tea.Cmd {
	m.git.panel.SetBusy("") // the check of the commit has its own label
	msg, ok := m.gitAmendMessage()
	if !ok || request.Head != msg.selection.Head {
		m.gitRefused(gitCommitActionFailure(gitrepo.CommitAmend), gitrepo.ErrCommitActionStale)
		return nil
	}
	msg.message, msg.stage, msg.files = request.Message, request.Stage, len(request.Paths)
	return m.startGitCommitAction(msg, gitrepo.CommitAmend)
}
