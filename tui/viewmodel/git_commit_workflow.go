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
	options         workspace.GitCommitOptions
	push            bool
	warnings        []string
	selectedMessage string
	initialDraft    string
	seed            bool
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
		{Label: "Commit with options…", Action: func() { m.runDetachedAsyncCmd(m.reviewStagedCommit(target, false)) }},
		{Label: "Commit message history…", Action: func() { m.runDetachedAsyncCmd(m.readGitCommitMessages(target, "")) }},
		{Label: "Commit and Push…", Action: func() { m.runDetachedAsyncCmd(m.reviewStagedCommit(target, true)) }},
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
			return errors.New("commit message history is unavailable")
		}
		page, err := history.Log(ctx, workspace.GitLogQuery{Limit: 30})
		for _, entry := range page.Entries {
			msg.messages = append(msg.messages, gitCommitMessage{entry.Hash, entry.Subject})
		}
		return err
	})
}

func (m *App) reviewStagedCommit(target gitRefTarget, push bool) tea.Cmd {
	if !m.gitRefTargetCurrent(target) {
		return nil
	}
	request, ok := m.gitPanel.CommitRequest()
	if !ok || request.StageAll {
		m.reportGitRefError(errors.New("Stage the changes and enter a commit message first"))
		return nil
	}
	snapshot := m.gitPanel.Snapshot()
	if snapshot.Operation != "" || push && (snapshot.Detached || snapshot.Head == "") {
		m.reportGitRefError(errors.New("finish the current operation and switch to a branch with commits first"))
		return nil
	}
	return m.readGitCommitWorkflow(target, func(ctx context.Context, service shellport.GitService, msg *gitCommitWorkflowMsg) error {
		owned, ok := service.(shellport.GitReviewedCommit)
		if !ok {
			return errors.New("reviewed commit is unavailable")
		}
		review, err := owned.ReviewCommit(ctx)
		if err != nil {
			return err
		}
		if review.RepositoryRoot != target.root || review.Head != snapshot.Head || len(review.Comparisons) == 0 {
			return workspace.ErrGitReviewStale
		}
		msg.request, msg.review = request, review
		msg.push = push
		msg.warnings = gitCommitWarnings(review, snapshot.Detached)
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
		m.openStagedCommitReview(msg)
		return
	}
	if msg.seed || msg.selectedMessage != "" {
		if m.gitPanel.Message() != msg.initialDraft {
			m.reportGitRefError(errors.New("the commit draft changed. Select the message again"))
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

func (m *App) commitReviewedWithOptions(msg gitCommitWorkflowMsg) tea.Cmd {
	if !m.gitRefTargetCurrent(msg.target) || m.gitPanel.Message() != msg.request.Message || m.gitPanel.Snapshot().Head != msg.review.Head {
		m.reportGitRefError(workspace.ErrGitReviewStale)
		return nil
	}
	if m.gitReadsInFlight != 0 || m.gitPanel.RemoteBusy() != "" || m.gitPanel.Writing() {
		m.reportGitRefError(errors.New("finish the current Git action and try again"))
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
			return errors.New("reviewed commit is unavailable")
		}
		return owned.CommitReviewed(ctx, msg.request.Paths, msg.request.Message, msg.review.Fingerprint, msg.options)
	})
	return func() tea.Msg {
		result := cmd().(sourceControlResultMsg)
		result.pushAfterCommit = msg.push && result.completed && result.err == nil && result.snapshot.Head != msg.review.Head
		return result
	}
}
