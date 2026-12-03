package viewmodel

import (
	"context"
	"errors"
	"path"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/screens/gitpanel"
	"crude/tui/ui"
	"crude/workspace"
)

const gitLogPageSize = 50

type gitLogOwner struct {
	workspace          uint64
	root, source, head string
}

type gitLogState struct {
	owner    gitLogOwner
	sequence uint64
	query    workspace.GitLogQuery
	cancel   context.CancelFunc
	entries  []workspace.GitLogEntry
	offset   int
	started  bool
	hasMore  bool
	waiting  bool
}

type gitLogResultMsg struct {
	owner    gitLogOwner
	sequence uint64
	offset   int
	page     workspace.GitLogPage
	entries  []workspace.GitLogEntry
	graph    gitpanel.HistoryGraph
	err      error
}

func (m *App) currentGitLogOwner() gitLogOwner {
	snapshot := m.gitPanel.Snapshot()
	return gitLogOwner{m.workspaceSwitchGen.Load(), snapshot.RepositoryRoot, snapshot.SourceID, snapshot.Head}
}

func (m *App) gitLogVisible() bool {
	return m.gitPanelOpen() && m.gitPanel.Mode() == gitpanel.ModeHistory
}

// syncGitLog keeps the History rows bound to the selected repository. Ordinary
// working-tree changes do not replace them or restart a read.
func (m *App) syncGitLog() tea.Cmd {
	if m.gitPanel == nil {
		return nil
	}
	state, owner := &m.gitLog, m.currentGitLogOwner()
	if state.owner != owner {
		if state.cancel != nil {
			state.cancel()
		}
		query := state.query
		if state.owner.workspace != owner.workspace || state.owner.root != owner.root || state.owner.source != owner.source {
			query = workspace.GitLogQuery{}
			m.cancelGitLogPreview()
		}
		*state = gitLogState{owner: owner, sequence: state.sequence + 1, query: query}
		m.gitPanel.SetHistorySearch(query.Search, gitLogFilterCount(query))
		m.gitPanel.SetLog(nil, gitpanel.HistoryGraph{}, "", false)
		m.gitPanel.SetLogStatus(false, false, nil)
	}
	if !m.gitLogVisible() {
		m.cancelGitLog()
		return nil
	}
	if state.started || state.waiting {
		return nil
	}
	return m.readGitLog(false)
}

func (m *App) cancelGitLog() {
	state := &m.gitLog
	if state.cancel == nil {
		return
	}
	state.cancel()
	state.cancel = nil
	state.sequence++
	state.started = state.offset != 0
	if m.gitPanel != nil {
		m.gitPanel.SetLogStatus(false, state.hasMore, nil)
	}
}

func (m *App) refreshGitLog() tea.Cmd {
	if !m.gitLogVisible() || m.gitLog.cancel != nil {
		return nil
	}
	if m.gitLog.owner != m.currentGitLogOwner() {
		return m.syncGitLog()
	}
	return m.readGitLog(false)
}

func (m *App) cancelGitLogPreview() {
	if cancel := m.gitEvidenceCancel[0]; cancel != nil {
		cancel()
		delete(m.gitEvidenceCancel, 0)
	}
	m.gitPreviewSequence = 0
}

func (m *App) readGitLog(more bool) tea.Cmd {
	state := &m.gitLog
	if !m.gitLogVisible() || state.owner.root == "" || state.owner != m.currentGitLogOwner() {
		return nil
	}
	service, ok := m.gitPanelService().(shellport.GitHistory)
	if !ok || (more && (!state.hasMore || state.cancel != nil || state.waiting)) {
		return nil
	}
	if state.cancel != nil {
		state.cancel()
	}
	if !more {
		state.entries, state.offset, state.hasMore = nil, 0, false
		m.cancelGitLogPreview()
		m.gitPanel.SetLog(nil, gitpanel.HistoryGraph{}, gitLogLabel(state.query), false)
	}
	state.waiting = false
	m.gitPanel.SetHistorySearch(state.query.Search, gitLogFilterCount(state.query))
	parent, cancel := context.WithCancel(context.Background())
	state.cancel, state.started = cancel, true
	state.sequence++
	query := state.query
	query.Limit, query.Offset = gitLogPageSize, state.offset
	// Keep all pages of the current branch on the observed commit. Snapshot
	// reconciliation restarts the walk when HEAD changes.
	if query.Ref == "" && !query.AllRefs {
		query.Ref = state.owner.head
	}
	base := gitLogResultMsg{owner: state.owner, sequence: state.sequence, offset: query.Offset}
	timeout := m.sourceControlTimeout
	if timeout <= 0 {
		timeout = defaultSourceControlTimeout
	}
	prior := state.entries
	m.gitPanel.SetLogStatus(true, state.hasMore, nil)
	return m.clientIOCommand(parent, func(ctx context.Context) tea.Msg {
		defer cancel()
		ctx, cancelDeadline := context.WithTimeout(ctx, timeout)
		defer cancelDeadline()
		msg := base
		msg.page, msg.err = service.Log(ctx, query)
		if msg.err == nil && (msg.page.RepositoryRoot != msg.owner.root || msg.page.HasMore && msg.page.NextOffset <= msg.offset) {
			msg.err = errors.New("could not read history for this repository")
		}
		if msg.err == nil && ctx.Err() == nil {
			msg.entries = mergeGitLogPages(prior, msg.page.Entries)
			msg.graph = gitpanel.PrepareHistoryGraph(msg.entries)
		}
		if msg.err == nil {
			msg.err = ctx.Err()
		}
		return msg
	})
}

// Workers receive immutable slices of accepted pages; no graph walk or
// deduplication pass over the retained history runs in Update.
func mergeGitLogPages(prior, page []workspace.GitLogEntry) []workspace.GitLogEntry {
	if len(prior) == 0 {
		return page
	}
	out := make([]workspace.GitLogEntry, len(prior), len(prior)+len(page))
	copy(out, prior)
	seen := make(map[string]bool, len(out)+len(page))
	for _, entry := range prior {
		seen[entry.Hash] = true
	}
	for _, entry := range page {
		if !seen[entry.Hash] {
			out = append(out, entry)
			seen[entry.Hash] = true
		}
	}
	return out
}

func (m *App) applyGitLogResult(msg gitLogResultMsg) tea.Cmd {
	state := &m.gitLog
	if m.gitPanel == nil || state.cancel == nil || msg.sequence != state.sequence || msg.offset != state.offset ||
		msg.owner != state.owner || msg.owner != m.currentGitLogOwner() {
		return nil
	}
	state.cancel = nil
	if !m.gitLogVisible() {
		state.started = state.offset != 0
		m.gitPanel.SetLogStatus(false, state.hasMore, nil)
		return nil
	}
	prior, _ := m.gitPanel.SelectedCommit()
	if msg.err == nil {
		state.entries = msg.entries
		state.offset = msg.page.NextOffset
		state.hasMore = msg.page.HasMore && len(msg.page.Entries) != 0
		m.gitPanel.SetLog(state.entries, msg.graph, gitLogLabel(state.query), msg.offset != 0)
	} else if m.Feedback != nil {
		m.Feedback.NotifyError(msg.err.Error())
	}
	m.gitPanel.SetLogStatus(false, state.hasMore, msg.err)
	m.hostFor(gitpanel.HistoryID).MarkLayout()
	if msg.err == nil {
		if commit, ok := m.gitPanel.SelectedCommit(); ok && (msg.offset == 0 || commit.Hash != prior.Hash) {
			return m.inspectGitCommit(commit)
		}
	}
	return nil
}

func (m *App) handleGitLogAction(action ui.Action) (tea.Cmd, bool) {
	switch action.ID {
	case gitpanel.ActionLogEnter:
		if cmd := m.syncGitLog(); cmd != nil {
			return cmd, true
		}
		if m.gitLogVisible() && m.gitLog.cancel == nil {
			if commit, ok := m.gitPanel.SelectedCommit(); ok {
				return m.inspectGitCommit(commit), true
			}
		}
		return nil, true
	case gitpanel.ActionLogFilters:
		return m.openGitLogFilters(), true
	case gitpanel.ActionHistoryFiltersApply, gitpanel.ActionHistoryFiltersClear, gitpanel.ActionHistoryFiltersClose:
		return m.applyGitLogFilters(action.ID), true
	case gitpanel.ActionLogCommitActions:
		return m.openGitCommitActions(), true
	case gitpanel.ActionLogSearch:
		if m.gitLogVisible() && m.gitLog.owner == m.currentGitLogOwner() {
			text, _ := action.Payload.(string)
			return m.editGitLogSearch(text), true
		}
		return nil, true
	}
	return nil, false
}

func (m *App) editGitLogSearch(text string) tea.Cmd {
	state := &m.gitLog
	m.cancelGitLog()
	m.cancelGitLogPreview()
	state.query.Search = text
	state.waiting = strings.TrimSpace(text) != ""
	state.entries, state.offset, state.started, state.hasMore = nil, 0, false, false
	if !state.waiting {
		return m.readGitLog(false)
	}
	m.gitPanel.SetLog(nil, gitpanel.HistoryGraph{}, gitLogLabel(state.query), false)
	m.gitPanel.SetLogStatus(true, false, nil)
	return nil
}

func (m *App) applyGitLogSearch(msg ui.SearchDebouncedMsg) tea.Cmd {
	if m.gitPanel == nil || !m.gitLog.waiting || m.gitLog.owner != m.currentGitLogOwner() ||
		msg.Value != m.gitLog.query.Search || !m.gitPanel.AcceptsHistorySearch(msg) {
		return nil
	}
	m.gitLog.waiting = false
	return m.readGitLog(false)
}

func gitLogLabel(query workspace.GitLogQuery) string {
	label := "Current branch"
	if query.AllRefs {
		label = "All refs"
	} else if query.Ref != "" {
		label = query.Ref
	}
	if query.ExcludeCommit != "" {
		label = gitRefCommitDetail(query.ExcludeCommit) + ".." + gitRefCommitDetail(query.Ref)
	}
	return label
}

func gitLogFilterCount(query workspace.GitLogQuery) int {
	n := 0
	for _, active := range []bool{query.Message != "", query.Author != "", query.Path != "", query.FirstParent, !query.Since.IsZero(), !query.Until.IsZero(), query.Ref != "" || query.AllRefs} {
		if active {
			n++
		}
	}
	return n
}

func setGitLogPath(query *workspace.GitLogQuery, value string) error {
	if value != "" && (path.IsAbs(value) || path.Clean(value) != value || value == ".") {
		return errors.New("enter a path from the repository root")
	}
	for _, part := range strings.Split(value, "/") {
		if part == ".." || strings.EqualFold(part, ".git") || strings.ContainsRune(part, 0) {
			return errors.New("enter a path within the repository")
		}
	}
	query.Path = value
	return nil
}

func gitLogDateText(value time.Time) string {
	if value.IsZero() {
		return ""
	}
	return value.Format(time.DateOnly)
}

func setGitLogDate(query *workspace.GitLogQuery, value string, until bool) error {
	var date time.Time
	if value = strings.TrimSpace(value); value != "" {
		var err error
		date, err = time.Parse(time.DateOnly, value)
		if err != nil || date.IsZero() {
			return errors.New("enter a date as YYYY-MM-DD")
		}
		if until {
			date = date.Add(24*time.Hour - time.Second)
		}
	}
	if until {
		query.Until = date
	} else {
		query.Since = date
	}
	if !query.Since.IsZero() && !query.Until.IsZero() && query.Since.After(query.Until) {
		return errors.New("the start date must not be after the end date")
	}
	return nil
}
