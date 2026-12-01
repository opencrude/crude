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
	"crude/workspace"
)

type gitCommitWorkflowMsg struct {
	target          gitRefTarget
	request         gitpanel.CommitRequest
	review          workspace.GitCommitReview
	messages        []gitCommitMessage
	selectedMessage string
	initialDraft    string
	err             error
}

type gitCommitMessage struct{ hash, subject string }

func (m *App) gitCommitWorkflowMenuItems(owner uint64, root string) []ui.ContextMenuItem {
	port, ok := m.ws.(shellport.GitRepositories)
	if !ok {
		return nil
	}
	target := gitRefTarget{owner: owner, root: root, repositoryGen: m.gitRepositoryGen, port: port}
	items := []ui.ContextMenuItem{
		{Label: "Commit message history…", Action: func() { m.runDetachedAsyncCmd(m.readGitCommitMessages(target, "")) }},
		{Label: "Commit and Push…", Action: func() { m.runDetachedAsyncCmd(m.reviewCommitAndPush(target)) }},
	}
	return append(items, m.gitCommitChecksMenuItems(target)...)
}

func (m *App) readGitCommitMessages(target gitRefTarget, hash string) tea.Cmd {
	if !m.gitRefTargetCurrent(target) {
		return nil
	}
	draft := m.gitPanel.Message()
	return m.readGitCommitWorkflow(target, func(ctx context.Context, service shellport.GitService, msg *gitCommitWorkflowMsg) error {
		msg.initialDraft = draft
		if hash != "" {
			evidence, err := service.InspectCommit(ctx, hash)
			msg.selectedMessage = evidence.Message
			return err
		}
		history, ok := service.(shellport.GitHistory)
		if !ok {
			return errors.New("Commit message history is unavailable.")
		}
		page, err := history.Log(ctx, workspace.GitLogQuery{Limit: 30})
		for _, entry := range page.Entries {
			msg.messages = append(msg.messages, gitCommitMessage{entry.Hash, entry.Subject})
		}
		return err
	})
}

func (m *App) reviewCommitAndPush(target gitRefTarget) tea.Cmd {
	if !m.gitRefTargetCurrent(target) {
		return nil
	}
	request, ok := m.gitPanel.CommitRequest()
	if !ok || request.StageAll {
		m.reportGitRefError(errors.New("Stage the changes and enter a commit message first."))
		return nil
	}
	snapshot := m.gitPanel.Snapshot()
	if snapshot.Operation != "" || strings.HasPrefix(snapshot.Branch, "detached@") || snapshot.Branch == "No commits" {
		m.reportGitRefError(errors.New("Finish the current operation and switch to a branch with commits first."))
		return nil
	}
	return m.readGitCommitWorkflow(target, func(ctx context.Context, service shellport.GitService, msg *gitCommitWorkflowMsg) error {
		owned, ok := service.(shellport.GitReviewedCommit)
		if !ok {
			return errors.New("Reviewed commit is unavailable.")
		}
		review, err := owned.ReviewCommit(ctx)
		if err != nil {
			return err
		}
		if review.RepositoryRoot != target.root || review.Head != snapshot.Head || len(review.Comparisons) == 0 {
			return workspace.ErrGitReviewStale
		}
		msg.request, msg.review = request, review
		return nil
	})
}

func (m *App) readGitCommitWorkflow(target gitRefTarget, read func(context.Context, shellport.GitService, *gitCommitWorkflowMsg) error) tea.Cmd {
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, defaultSourceControlTimeout)
		defer cancel()
		msg := gitCommitWorkflowMsg{target: target}
		service, err := target.port.ResolveGitRepository(target.root)
		if err == nil {
			err = read(ctx, service, &msg)
		}
		msg.err = err
		return msg
	})
}

func (m *App) applyGitCommitWorkflow(msg gitCommitWorkflowMsg) {
	if !m.gitRefTargetCurrent(msg.target) || m.overlayHost.Top() != nil {
		return
	}
	if msg.err != nil {
		m.reportGitRefError(msg.err)
		return
	}
	if msg.review.Fingerprint != "" {
		items := []ui.ContextMenuItem{{Label: msg.target.root, Disabled: true}, {Label: "Commit and review Push", Detail: "Push runs only after a separate review.", Action: func() { m.runDetachedAsyncCmd(m.commitThenReviewPush(msg)) }}}
		for _, line := range strings.Split(msg.request.Message, "\n") {
			if line != "" {
				items = append(items, ui.ContextMenuItem{Label: gitRefStashSubject(line), Disabled: true})
			}
		}
		for _, comp := range msg.review.Comparisons {
			items = append(items, ui.ContextMenuItem{Label: gitRefStashSubject(comp.Path), Disabled: true})
		}
		m.openGitPushMenu("Review staged commit", items)
		return
	}
	if msg.selectedMessage != "" {
		if m.gitPanel.Message() != msg.initialDraft {
			m.reportGitRefError(errors.New("The commit draft changed. Select the message again."))
			return
		}
		m.openGitMessageEditor(strings.TrimRight(msg.selectedMessage, "\n"))
		return
	}
	var items []ui.ContextMenuItem
	for _, entry := range msg.messages {
		items = append(items, ui.ContextMenuItem{Label: gitRefStashSubject(entry.subject), Detail: gitRefCommitDetail(entry.hash), Action: func() { m.runDetachedAsyncCmd(m.readGitCommitMessages(msg.target, entry.hash)) }})
	}
	if len(items) == 0 {
		items = append(items, ui.ContextMenuItem{Label: "No commit messages", Disabled: true})
	}
	m.openGitPushMenu("Commit message history", items)
}

func (m *App) commitThenReviewPush(msg gitCommitWorkflowMsg) tea.Cmd {
	if !m.gitRefTargetCurrent(msg.target) || m.gitPanel.Message() != msg.request.Message || m.gitPanel.Snapshot().Head != msg.review.Head {
		m.reportGitRefError(workspace.ErrGitReviewStale)
		return nil
	}
	if m.gitReadsInFlight != 0 || m.gitPanel.RemoteBusy() != "" || m.gitPanel.Writing() {
		m.reportGitRefError(errors.New("Finish the current Git action and try again."))
		return nil
	}
	m.gitPanel.SetBusy("Committing")
	cmd := m.sourceControlMutation(fmt.Sprintf("Committed %s", gitCountNoun(len(msg.request.Paths), "file")), &msg.request, func(ctx context.Context, _ shellport.GitService) error {
		service, err := msg.target.port.ResolveGitRepository(msg.target.root)
		if err != nil {
			return err
		}
		owned, ok := service.(shellport.GitReviewedCommit)
		if !ok {
			return errors.New("Reviewed commit is unavailable.")
		}
		return owned.CommitReviewed(ctx, msg.request.Paths, msg.request.Message, msg.review.Fingerprint)
	})
	return func() tea.Msg {
		result := cmd().(sourceControlResultMsg)
		result.pushAfterCommit = result.completed && result.err == nil && result.snapshot.Head != msg.review.Head
		return result
	}
}
