package viewmodel

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/editor"
	"crude/tui/ui"
	"crude/tui/window"
	"crude/workspace"
)

type gitLineHistoryState struct {
	sequence uint64
	cancel   context.CancelFunc
}

type gitLineHistoryTarget struct {
	workspace uint64
	editor    *editor.Editor
	token     string
	query     workspace.GitLineHistoryQuery
}

type gitLineHistoryLoadedMsg struct {
	sequence uint64
	target   gitLineHistoryTarget
	root     string
	service  shellport.GitService
	page     workspace.GitLineHistoryPage
	err      error
}

func (m *App) cancelGitLineHistory() {
	m.gitLineHistory.sequence++
	if m.gitLineHistory.cancel != nil {
		m.gitLineHistory.cancel()
		m.gitLineHistory.cancel = nil
	}
}

func (m *App) gitLineHistoryItem(ed *editor.Editor) (ui.ContextMenuItem, bool) {
	if ed == nil || !ed.IsOpen() || !ed.HasSelection() || m.fileOnly() || !filepath.IsAbs(ed.FilePath()) {
		return ui.ContextMenuItem{}, false
	}
	if _, ok := m.ws.(shellport.GitFileRepository); !ok {
		return ui.ContextMenuItem{}, false
	}
	if _, ok := m.ws.(shellport.GitRepositories); !ok {
		return ui.ContextMenuItem{}, false
	}
	item := ui.ContextMenuItem{Label: "Show line history"}
	if ed.HasMultipleCarets() {
		item.Detail, item.Disabled = "Select one range", true
		return item, true
	}
	if !gitLineHistorySaved(ed) {
		item.Detail, item.Disabled = "Save the file first", true
		return item, true
	}
	first, _, last, endCol := ed.SelectionRange()
	if last > first && endCol == 0 {
		last-- // the selection ends before the first byte of this line
	}
	target := gitLineHistoryTarget{workspace: m.workspaceSwitchGen.Load(), editor: ed, token: ed.ActionToken(),
		query: workspace.GitLineHistoryQuery{Path: ed.FilePath(), First: first + 1, Last: last + 1}}
	item.Action = func() { m.runDetachedAsyncCmd(m.readGitLineHistory(target, "")) }
	return item, true
}

func gitLineHistorySaved(ed *editor.Editor) bool {
	state := ed.DocumentState()
	return !ed.Modified() && state.PendingEdits == 0 && !state.InFlight && !state.UndoPending && !state.HistoryQueued && state.Conflict == nil
}

func (m *App) gitLineHistoryCurrent(target gitLineHistoryTarget) bool {
	ed := target.editor
	return target.workspace == m.workspaceSwitchGen.Load() && m.EditorState != nil && m.EditorState.Editor == ed &&
		ed.IsOpen() && ed.FilePath() == target.query.Path && gitLineHistorySaved(ed) && ed.ActionToken() == target.token
}

func (m *App) readGitLineHistory(target gitLineHistoryTarget, expectedRoot string) tea.Cmd {
	if !m.gitLineHistoryCurrent(target) {
		m.Feedback.NotifyInfo("The selection changed. Select lines again.")
		return nil
	}
	resolver, resolveOK := m.ws.(shellport.GitFileRepository)
	repos, reposOK := m.ws.(shellport.GitRepositories)
	if !resolveOK || !reposOK {
		return nil
	}
	m.ws.EnsureGit()
	m.cancelGitLineHistory()
	sequence := m.gitLineHistory.sequence
	ctx, cancel := m.sourceControlContext()
	m.gitLineHistory.cancel = cancel
	var text string
	if target.query.Digest == "" {
		text = target.editor.Value()
	}
	return m.comparisonCommand(cancel, func() tea.Msg {
		defer cancel()
		msg := gitLineHistoryLoadedMsg{sequence: sequence, target: target}
		if msg.target.query.Digest == "" {
			msg.target.query.Digest = workspace.GitLineHistoryDigest(text)
		}
		msg.root, _, msg.err = resolveExplorerGit(ctx, resolver, target.query.Path)
		if msg.err != nil {
			return msg
		}
		if expectedRoot != "" && msg.root != expectedRoot {
			msg.err = errors.New("The file belongs to a different Git repository.")
			return msg
		}
		msg.service, msg.err = repos.ResolveGitRepository(msg.root)
		if msg.err != nil {
			return msg
		}
		history, ok := msg.service.(shellport.GitLineHistory)
		if !ok {
			msg.err = errors.New("Line history is unavailable for this repository.")
			return msg
		}
		msg.page, msg.err = history.LineHistory(ctx, msg.target.query)
		return msg
	})
}

func (m *App) applyGitLineHistory(msg gitLineHistoryLoadedMsg) tea.Cmd {
	if msg.target.workspace != m.workspaceSwitchGen.Load() || msg.sequence != m.gitLineHistory.sequence {
		return nil
	}
	m.gitLineHistory.cancel = nil
	if !m.gitLineHistoryCurrent(msg.target) {
		return nil
	}
	if msg.err != nil {
		m.Feedback.NotifyError(msg.err.Error())
		return nil
	}
	page := msg.page.Page
	if page.RepositoryRoot != msg.root || msg.root == "" || msg.page.Head == "" ||
		(msg.target.query.Head != "" && msg.target.query.Head != msg.page.Head) {
		m.Feedback.NotifyError("The repository changed. Open line history again.")
		return nil
	}
	items := make([]ui.ContextMenuItem, 0, len(page.Entries)+1)
	for _, entry := range page.Entries {
		items = append(items, ui.ContextMenuItem{Label: entry.ShortHash + " " + entry.Subject, Detail: entry.When.Format("2006-01-02"), Action: func() {
			if msg.target.workspace == m.workspaceSwitchGen.Load() && msg.sequence == m.gitLineHistory.sequence {
				m.runDetachedAsyncCmd(m.openGitLineCommitReview(msg.root, msg.service, entry.GitCommitSummary))
			}
		}})
	}
	if len(items) == 0 {
		items = append(items, ui.ContextMenuItem{Label: "No more commits for these lines.", Disabled: true})
	}
	if page.HasMore {
		next := msg.target
		next.query.Head = msg.page.Head
		next.query.Offset += len(page.Entries)
		items = append(items, ui.ContextMenuItem{Label: "More commits", Action: func() {
			if msg.sequence == m.gitLineHistory.sequence {
				m.runDetachedAsyncCmd(m.readGitLineHistory(next, msg.root))
			}
		}})
	}
	query := msg.target.query
	m.openGitPushMenu(fmt.Sprintf("Line history: %s (%d–%d)", filepath.Base(query.Path), query.First, query.Last), items)
	return nil
}

func (m *App) openGitLineCommitReview(root string, service shellport.GitService, commit workspace.GitCommitSummary) tea.Cmd {
	resource := window.Resource{Kind: window.ResourceGitReview, ID: fmt.Sprintf("line-commit:%d:%s:%s", len(root), root, commit.Hash)}
	view := m.openGitReviewTab(resource, "Commit "+commit.ShortHash)
	view.commit, view.root, view.service = commit.Hash, root, service
	view.screen.ShowCommit(workspace.GitCommitEvidence{Commit: commit}, nil)
	view.screen.SetLoading(true)
	m.activateGitReviewTab(view)
	return m.inspectGitCommitInto(commit, view)
}
