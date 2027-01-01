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
)

type gitCommitWorkflowMsg struct {
	target          gitRefTarget
	request         gitpanel.CommitRequest
	review          gitrepo.CommitReview
	messages        []gitCommitMessage
	options         gitrepo.CommitOptions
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
	target := gitRefTarget{owner: owner, root: root, repositoryGen: m.git.repositoryGen, port: port}
	items := []ui.ContextMenuItem{
		{Label: "Commit with options…", Action: func() { m.runDetachedAsyncCmd(m.reviewStagedCommit(target, false)) }},
		{Label: "Recent commit messages…", Action: func() { m.runDetachedAsyncCmd(m.readGitCommitMessages(target, "")) }},
		{Label: "Commit and push…", Action: func() { m.runDetachedAsyncCmd(m.reviewStagedCommit(target, true)) }},
	}
	return append(items, m.gitCommitChecksMenuItems(target)...)
}

// gitCommitTarget is the open repository for the actions beside Commit.
func (m *App) gitCommitTarget() (gitRefTarget, bool) {
	port, ok := m.ws.(shellport.GitRepositories)
	root := m.git.panel.Snapshot().RepositoryRoot
	return gitRefTarget{owner: m.workspaces.switchGen.Load(), root: root, repositoryGen: m.git.repositoryGen, port: port}, ok && root != ""
}

// openGitCommitOptions opens the other ways to commit at their button.
func (m *App) openGitCommitOptions() tea.Cmd {
	target, ok := m.gitCommitTarget()
	if !ok {
		return nil
	}
	items := []ui.ContextMenuItem{
		{Label: "Commit with options…", Action: func() { m.runDetachedAsyncCmd(m.reviewStagedCommit(target, false)) }},
		{Label: "Edit message in a window…", Action: func() { m.openGitMessageEditor(m.git.panel.Message()) }},
	}
	menu := &ui.ContextMenuState{Title: "Commit options", Sections: []ui.ContextMenuSection{{Items: items}, {Items: m.gitCommitChecksMenuItems(target)}}}
	return m.openGitControlMenu(gitpanel.CommitOptionsID, menu)
}

// openGitControlMenu opens a menu at the control that asked for it.
func (m *App) openGitControlMenu(id ui.ComponentID, menu *ui.ContextMenuState) tea.Cmd {
	if rect, ok := m.screenRectOf(id); ok && !rect.Empty() {
		return m.openMenuFor(rect, menu)
	}
	return m.openMenuFor(ui.Rect{}, menu)
}

func (m *App) readGitCommitMessages(target gitRefTarget, hash string) tea.Cmd {
	if !m.gitRefTargetCurrent(target) {
		return nil
	}
	draft := m.git.panel.Message()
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
		page, err := history.Log(ctx, gitrepo.LogQuery{Limit: 30})
		for _, entry := range page.Entries {
			msg.messages = append(msg.messages, gitCommitMessage{entry.Hash, entry.Subject})
		}
		return err
	})
}

// signsOffCommits is Sign off on the Git page of Settings.
func (m *App) signsOffCommits() bool {
	return m.ws != nil && m.ws.LoadAppSettings().Git.SignOffOrDefault()
}

// gitCommitRequest is what Commit takes now, or the reason why it cannot.
func (m *App) gitCommitRequest() (gitpanel.CommitRequest, error) {
	request, ok := m.git.panel.CommitRequest()
	switch {
	case ok && len(request.Paths) != 0:
		return request, nil
	case len(m.git.panel.Snapshot().ConflictedPaths()) != 0:
		return request, errors.New("resolve the conflicts before you commit")
	case len(m.git.panel.CommitPaths()) == 0:
		return request, errors.New("stage the files to commit first")
	case strings.TrimSpace(m.git.panel.Message()) == "":
		return request, errors.New("write a commit message first")
	}
	return request, errors.New("finish the current Git action and try again")
}

func (m *App) reviewStagedCommit(target gitRefTarget, push bool) tea.Cmd {
	if !m.gitRefTargetCurrent(target) {
		return nil
	}
	snapshot := m.git.panel.Snapshot()
	request, err := m.gitCommitRequest()
	switch {
	case err != nil:
		m.gitRefused("Could not commit", err)
		return nil
	case snapshot.Operation != "":
		m.gitRefused("Could not commit", errors.New("finish the current operation before you commit"))
		return nil
	case push && (snapshot.Detached || snapshot.Head == ""):
		m.gitRefused("Could not commit", errors.New("switch to a branch with commits before you push"))
		return nil
	}
	if path := m.gitDirtyEditor(request.Changes); path != "" {
		m.gitRefused("Could not commit", fmt.Errorf("%s has unsaved edits. Save it before you commit it", path))
		return nil
	}
	signOff := m.signsOffCommits()
	return m.readGitCommitWorkflow(target, func(ctx context.Context, service shellport.GitService, msg *gitCommitWorkflowMsg) error {
		msg.options.SignOff = signOff // the review can change it for this commit
		owned, ok := service.(shellport.GitReviewedCommit)
		if !ok {
			return errors.New("reviewed commit is unavailable")
		}
		review, err := owned.ReviewCommit(ctx)
		if err != nil {
			return err
		}
		if review.RepositoryRoot != target.root || review.Head != snapshot.Head {
			return gitrepo.ErrReviewStale
		}
		// The checked files are staged only when the person confirms.
		if review.Comparisons, err = gitReviewedChanges(ctx, service, review.Comparisons, request.Changes); err != nil {
			return err
		}
		if len(review.Comparisons) == 0 {
			return gitrepo.ErrReviewStale
		}
		msg.request, msg.review = request, review
		msg.push = push
		msg.warnings = gitCommitWarnings(review, snapshot.Detached)
		return nil
	})
}

// gitReviewedChanges puts the files that Commit stages first beside the staged
// ones. A file with both parts shows what the commit then holds.
func gitReviewedChanges(ctx context.Context, service shellport.GitService, staged []gitrepo.Comparison, changes []gitrepo.Change) ([]gitrepo.Comparison, error) {
	if len(changes) == 0 {
		return staged, nil
	}
	results, err := service.CompareChanges(ctx, changes)
	if err != nil {
		return nil, err
	}
	place := make(map[string]int, len(staged))
	for i, comparison := range staged {
		place[comparison.Path] = i
	}
	for i, result := range results {
		comparison := result.Comparison
		if result.Err != nil {
			// A file too large to compare is still part of the commit.
			comparison = gitrepo.Comparison{Path: changes[i].Path}
		}
		if at, found := place[comparison.Path]; found {
			comparison.Before, comparison.BeforePresent = staged[at].Before, staged[at].BeforePresent
			staged[at] = comparison
			continue
		}
		staged = append(staged, comparison)
	}
	return staged, nil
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
	if !m.gitAnswer(m.gitRefTargetCurrent(msg.target), "Could not prepare the commit", msg.err) {
		return
	}
	if msg.review.Fingerprint != "" {
		m.openStagedCommitReview(msg)
		return
	}
	if msg.seed || msg.selectedMessage != "" {
		if m.git.panel.Message() != msg.initialDraft {
			m.gitRefused("Could not commit", errors.New("the commit draft changed. Select the message again"))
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
	const title = "Recent commit messages"
	m.runDetachedAsyncCmd(m.openGitControlMenu(gitpanel.CommitRecentID, &ui.ContextMenuState{Title: title, Sections: []ui.ContextMenuSection{{SectionLabel: title, Items: items}}}))
}

func (m *App) commitReviewedWithOptions(msg gitCommitWorkflowMsg) tea.Cmd {
	if m.formatBeforeCommit() {
		return m.formatGitFiles(msg.target, msg.request, func() tea.Cmd { return m.commitGitOptionsPrepared(msg) })
	}
	return m.commitGitOptionsPrepared(msg)
}

func (m *App) commitGitOptionsPrepared(msg gitCommitWorkflowMsg) tea.Cmd {
	if !m.gitRefTargetCurrent(msg.target) || m.git.panel.Message() != msg.request.Message || m.git.panel.Snapshot().Head != msg.review.Head {
		m.gitRefused("Could not commit", gitrepo.ErrReviewStale)
		return nil
	}
	if m.git.readsInFlight != 0 || m.git.panel.RemoteBusy() != "" || m.git.panel.Writing() {
		m.gitRefused("Could not commit", errors.New("finish the current Git action and try again"))
		return nil
	}
	m.git.panel.SetBusy("Committing")
	cmd := m.sourceControlMutation(fmt.Sprintf("Committed %s", gitCountNoun(len(msg.request.Paths), "file")), &msg.request, func(ctx context.Context, _ shellport.GitService) error {
		service, err := msg.target.port.ResolveGitRepository(msg.target.root)
		if err != nil {
			return err
		}
		owned, ok := service.(shellport.GitReviewedCommit)
		if !ok {
			return errors.New("reviewed commit is unavailable")
		}
		fingerprint := msg.review.Fingerprint
		if len(msg.request.Stage) != 0 {
			review, err := owned.ReviewCommit(ctx)
			if err != nil {
				return err
			}
			if review.Fingerprint != fingerprint {
				return gitrepo.ErrReviewStale
			}
			if err := service.Stage(ctx, msg.request.Stage...); err != nil {
				return err
			}
			if review, err = owned.ReviewCommit(ctx); err != nil {
				return err
			}
			fingerprint = review.Fingerprint
		}
		return owned.CommitReviewed(ctx, msg.request.Paths, msg.request.Message, fingerprint, msg.options)
	})
	return func() tea.Msg {
		result := cmd().(sourceControlResultMsg)
		result.pushAfterCommit = msg.push && result.completed && result.err == nil && result.snapshot.Head != msg.review.Head
		return result
	}
}
