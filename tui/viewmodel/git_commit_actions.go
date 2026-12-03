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
	port, ok := m.ws.(shellport.GitRepositories)
	if !ok || !m.gitLogVisible() || m.gitLog.owner != m.currentGitLogOwner() || m.gitLog.cancel != nil {
		return nil
	}
	if _, ok := m.gitPanelService().(shellport.GitCommitActions); !ok {
		return nil
	}
	commit, ok := m.gitPanel.SelectedCommit()
	if !ok {
		return nil
	}
	snapshot := m.gitPanel.Snapshot()
	if snapshot.RepositoryRoot == "" || snapshot.Head == "" || snapshot.Branch == "" {
		m.reportGitRefError(errors.New("switch to a local branch to use commit actions"))
		return nil
	}
	target := gitRefTarget{owner: m.workspaceSwitchGen.Load(), repositoryGen: m.gitRepositoryGen, root: snapshot.RepositoryRoot, port: port}
	m.gitCommitActionPreviewSeq++
	base := gitCommitActionPreviewMsg{target: target, sequence: m.gitCommitActionPreviewSeq, subject: commit.Subject,
		selection: workspace.GitCommitSelection{Commit: commit.Hash, Head: snapshot.Head, Branch: snapshot.Branch}}
	items := []ui.ContextMenuItem{m.gitCreateRefItem(target, commit.Hash, "Create branch here…", false, false), m.gitCreateRefItem(target, commit.Hash, "Create tag here…", true, false), m.gitCreateRefItem(target, commit.Hash, "Create annotated tag here…", true, true)}
	items = append(items, ui.ContextMenuItem{Label: "Compare with revision…", Action: func() { m.promptGitCommitComparison(target, snapshot, commit.Hash) }})
	items = append(items, ui.ContextMenuItem{Label: "Check out this commit…", Action: func() { m.runDetachedAsyncCmd(m.readRevisionCheckout(target, commit.Hash)) }})
	if snapshot.Detached {
		m.openGitPushMenu("Commit "+gitRefCommitDetail(commit.Hash), items)
		return nil
	}
	for _, kind := range []workspace.GitCommitAction{workspace.GitCommitCherryPick, workspace.GitCommitRevert, workspace.GitCommitAmend, workspace.GitCommitUndo} {
		msg := base
		msg.selection.Action = kind
		items = append(items, ui.ContextMenuItem{Label: gitCommitActionLabel(kind) + "…", Disabled: (kind == workspace.GitCommitUndo || kind == workspace.GitCommitAmend) && commit.Hash != snapshot.Head,
			Action: func() { m.runDetachedAsyncCmd(m.readGitCommitActionPreview(msg)) }})
	}
	items = append(items, ui.ContextMenuItem{Label: "Interactive rebase from here…", Disabled: commit.Hash == snapshot.Head, Action: func() {
		if m.gitCommitActionCurrent(base) {
			m.runDetachedAsyncCmd(m.openGitRebasePlan())
		}
	}})
	m.openGitPushMenu("Commit "+gitRefCommitDetail(commit.Hash), items)
	return nil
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
	return snapshot.Head == msg.selection.Head && snapshot.Branch == msg.selection.Branch
}

func (m *App) gitCommitActionReady(msg gitCommitActionPreviewMsg) error {
	if !m.gitCommitActionCurrent(msg) {
		return workspace.ErrGitCommitActionStale
	}
	if m.gitPanel.Writing() || m.gitPanel.RemoteBusy() != "" || m.gitReadsInFlight != 0 {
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
	if !m.gitCommitActionCurrent(msg) || !m.gitLogVisible() {
		if msg.decision != "" {
			m.reportGitRefError(workspace.ErrGitCommitActionStale)
		}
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
			detail += fmt.Sprintf("\nThis includes %s.", gitCountNoun(msg.preview.Staged, "staged file"))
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
