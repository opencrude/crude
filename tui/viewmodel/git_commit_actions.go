package viewmodel

import (
	"context"
	"errors"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/screens/gitpanel"
	"crude/tui/ui"
	"crude/tui/wm"
	"crude/workspace"
)

const (
	gitCommitActionOverlay ui.OverlayID = "git-commit-action"
	gitAmendEditorOverlay  ui.OverlayID = "git-amend-message"
)

type gitCommitActionPreviewMsg struct {
	target    gitRefTarget
	sequence  uint64
	selection workspace.GitCommitSelection
	preview   workspace.GitCommitActionPreview
	subject   string
	decision  string
	message   string
	err       error
}

func (m *App) openGitCommitActions() tea.Cmd {
	if !m.gitLogVisible() {
		return nil
	}
	commit, ok := m.gitPanel.SelectedCommit()
	if !ok {
		return nil
	}
	rect, ok := m.screenRectOf(gitpanel.HistoryID)
	if !ok {
		return nil
	}
	return m.openContextMenuState(tea.Mouse{X: rect.X + 1, Y: rect.Y + min(max(0, rect.H-1), max(0, m.gitPanel.SelectedCommitRow()))}, m.gitCommitMenu(commit))
}

func (m *App) gitCommitMenuAt(mouse tea.Mouse) *ui.ContextMenuState {
	if !m.gitLogVisible() {
		return nil
	}
	rect, ok := m.screenRectOf(gitpanel.HistoryID)
	if !ok || !rect.Contains(mouse.X, mouse.Y) {
		return nil
	}
	commit, ok := m.gitPanel.CommitAt(mouse.Y - rect.Y)
	if !ok {
		return nil
	}
	return m.gitCommitMenu(commit)
}

func (m *App) gitCommitMenu(commit workspace.GitCommitSummary) *ui.ContextMenuState {
	snapshot := m.gitPanel.Snapshot()
	if snapshot.RepositoryRoot == "" || snapshot.Head == "" {
		return nil
	}
	port, canResolve := m.ws.(shellport.GitRepositories)
	target := gitRefTarget{owner: m.workspaceSwitchGen.Load(), repositoryGen: m.gitRepositoryGen, root: snapshot.RepositoryRoot, port: port}
	base := gitCommitActionPreviewMsg{target: target, subject: commit.Subject,
		selection: workspace.GitCommitSelection{Commit: commit.Hash, Head: snapshot.Head, Branch: snapshot.Branch}}
	run := func(action func()) func() {
		return func() {
			if !m.gitLogVisible() || !m.gitRefTargetCurrent(target) {
				m.reportGitRefError(workspace.ErrGitCommitActionStale)
				return
			}
			action()
		}
	}
	menu := ui.QuickMenu("Commit "+gitRefCommitDetail(commit.Hash), ui.ContextMenuItem{Label: "Open commit", Action: run(func() {
		m.runDetachedAsyncCmd(m.openGitCommitReview(commit))
	})})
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
	menu.Sections = append(menu.Sections, ui.ContextMenuSection{Items: refs})
	if snapshot.Detached || snapshot.Branch == "" {
		return menu
	}
	var edits []ui.ContextMenuItem
	if _, ok := m.gitPanelService().(shellport.GitCommitActions); ok {
		for _, kind := range []workspace.GitCommitAction{workspace.GitCommitAmend, workspace.GitCommitUndo, workspace.GitCommitCherryPick, workspace.GitCommitRevert} {
			detail := ""
			if commit.Hash != snapshot.Head && (kind == workspace.GitCommitAmend || kind == workspace.GitCommitUndo) {
				detail = "Latest commit only"
			}
			edits = append(edits, ui.ContextMenuItem{Label: gitCommitActionLabel(kind) + "…", Detail: detail, Disabled: detail != "", Action: run(func() {
				m.gitCommitActionPreviewSeq++
				msg := base
				msg.sequence, msg.selection.Action = m.gitCommitActionPreviewSeq, kind
				m.runDetachedAsyncCmd(m.readGitCommitActionPreview(msg))
			})})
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

func gitCommitActionLabel(action workspace.GitCommitAction) string {
	switch action {
	case workspace.GitCommitUndo:
		return "Undo last commit"
	case workspace.GitCommitCherryPick:
		return "Cherry-pick"
	case workspace.GitCommitRevert:
		return "Revert"
	default:
		return "Amend"
	}
}

func (m *App) gitCommitActionCurrent(msg gitCommitActionPreviewMsg) bool {
	if msg.sequence != m.gitCommitActionPreviewSeq || !m.gitRefTargetCurrent(msg.target) {
		return false
	}
	snapshot := m.gitPanel.Snapshot()
	return !snapshot.Detached && snapshot.Head == msg.selection.Head && snapshot.Branch == msg.selection.Branch
}

func (m *App) gitCommitActionReady(msg gitCommitActionPreviewMsg) error {
	if !m.gitCommitActionCurrent(msg) || !m.gitLogVisible() {
		return workspace.ErrGitCommitActionStale
	}
	if m.gitPanel.Writing() || m.gitPanel.RemoteBusy() != "" {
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
		m.reportGitRefError(err)
		return nil
	}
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
	if m.overlayHost == nil || msg.sequence != m.gitCommitActionPreviewSeq {
		return nil
	}
	if msg.decision != "" {
		if !m.overlayHost.IsOpen(gitAmendEditorOverlay) {
			return nil
		}
		m.overlayHost.Close(gitAmendEditorOverlay)
		if msg.decision != gitpanel.ActionMessageSave {
			return nil
		}
	}
	if !m.gitLogVisible() || !m.gitRefTargetCurrent(msg.target) {
		return nil
	}
	if !m.gitCommitActionCurrent(msg) {
		m.reportGitRefError(workspace.ErrGitCommitActionStale)
		return nil
	}
	if msg.err != nil {
		m.reportGitRefError(msg.err)
		return nil
	}
	if msg.preview.RepositoryRoot != msg.target.root || msg.preview.Token == "" {
		m.reportGitRefError(workspace.ErrGitCommitActionStale)
		return nil
	}
	if msg.selection.Action == workspace.GitCommitAmend {
		if msg.decision == "" {
			m.editGitAmendMessage(msg)
			return nil
		}
		if strings.TrimSpace(msg.message) == "" {
			m.reportGitRefError(errors.New("enter a commit message"))
			msg.preview.Message = msg.message
			m.editGitAmendMessage(msg)
			return nil
		}
	}
	m.confirmGitCommitAction(msg)
	return nil
}

func (m *App) editGitAmendMessage(msg gitCommitActionPreviewMsg) {
	title := "Amend message: " + gitRefCommitDetail(msg.selection.Commit)
	// Save keeps this draft for the separate amend confirmation. There is no
	// direct Commit button here: replacing the current commit needs consent.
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
	case workspace.GitCommitUndo:
		question = "Move " + msg.selection.Branch + " back to " + gitRefCommitDetail(msg.preview.Parent) + "?"
		detail += "\nFiles and the index stay unchanged. The original commit stays on " + msg.preview.RecoveryBranch + "."
		severity = ui.ConfirmPromptWarning
	case workspace.GitCommitRevert:
		question = "Create a commit that reverses these changes on " + msg.selection.Branch + "?"
	case workspace.GitCommitAmend:
		question = "Replace the latest commit on " + msg.selection.Branch + "?"
		severity = ui.ConfirmPromptWarning
		detail += "\nThis changes the commit ID. Do not amend a commit others are using."
		if msg.preview.Staged != 0 {
			detail += fmt.Sprintf("\nThis includes staged changes at %s.", gitCountNoun(msg.preview.Staged, "path"))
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
		if err := m.gitCommitActionReady(msg); err != nil {
			m.reportGitRefError(err)
			return nil
		}
		return m.runGitRemote(label, "Updated "+msg.selection.Branch, func(ctx context.Context, _ shellport.GitService) (workspace.GitSyncResult, error) {
			if msg.target.owner != m.workspaceSwitchGen.Load() {
				return workspace.GitSyncResult{}, context.Canceled
			}
			service, err := resolveGitCommitActions(msg.target)
			if err != nil {
				return workspace.GitSyncResult{}, err
			}
			return service.ApplyCommitAction(ctx, msg.selection, msg.preview.Token, msg.message)
		})
	})
}
