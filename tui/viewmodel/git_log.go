package viewmodel

import (
	"context"
	"errors"
	"path"
	"strings"
	"time"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/screens/gitpanel"
	"crude/tui/ui"
	"crude/types/usertext"
)

const gitLogPageSize = 50

type gitLogOwner struct {
	workspace                  uint64
	root, source, head         string
	branch, upstream, tracking string
}

type gitLogState struct {
	owner    gitLogOwner
	sequence uint64
	query    gitrepo.LogQuery
	cancel   context.CancelFunc
	entries  []gitrepo.LogEntry
	offset   int
	started  bool
	hasMore  bool
	waiting  bool
}

type gitLogResultMsg struct {
	owner    gitLogOwner
	sequence uint64
	offset   int
	page     gitrepo.LogPage
	entries  []gitrepo.LogEntry
	graph    gitpanel.HistoryGraph
	err      error
}

func (m *App) currentGitLogOwner() gitLogOwner {
	snapshot := m.git.panel.Snapshot()
	return gitLogOwner{workspace: m.workspaces.switchGen.Load(), root: snapshot.RepositoryRoot,
		source: snapshot.SourceID, head: snapshot.Head, branch: snapshot.Branch,
		upstream: snapshot.Upstream, tracking: snapshot.TrackingTip()}
}

func (m *App) gitLogVisible() bool {
	return m.gitPanelOpen() && m.git.panel.Mode() == gitpanel.ModeHistory
}

// syncGitLog keeps the History rows bound to the selected repository. Ordinary
// working-tree changes do not replace them or restart a read.
func (m *App) syncGitLog() tea.Cmd {
	if m.git.panel == nil {
		return nil
	}
	state, owner := &m.git.log, m.currentGitLogOwner()
	if state.owner != owner {
		if state.cancel != nil {
			state.cancel()
		}
		query := state.query
		if state.owner.workspace != owner.workspace || state.owner.root != owner.root || state.owner.source != owner.source {
			query = gitrepo.LogQuery{}
			m.git.cancelLogPreview()
		}
		*state = gitLogState{owner: owner, sequence: state.sequence + 1, query: query}
		m.git.panel.SetHistorySearch(query.Search, gitLogFilterCount(query))
		m.git.panel.SetLog(nil, gitpanel.HistoryGraph{}, "", false)
		m.git.panel.SetLogStatus(false, false, nil)
	}
	if !m.gitLogVisible() {
		m.git.cancelLog()
		return nil
	}
	if state.started || state.waiting {
		return nil
	}
	return m.readGitLog(false)
}

func (g *gitFeature) cancelLog() {
	state := &g.log
	if state.cancel == nil {
		return
	}
	state.cancel()
	state.cancel = nil
	state.sequence++
	state.started = state.offset != 0
	if g.panel != nil {
		g.panel.SetLogStatus(false, state.hasMore, nil)
	}
}

func (m *App) refreshGitLog() tea.Cmd {
	if !m.gitLogVisible() || m.git.log.cancel != nil {
		return nil
	}
	if m.git.log.owner != m.currentGitLogOwner() {
		return m.syncGitLog()
	}
	return m.readGitLog(false)
}

func (g *gitFeature) cancelLogPreview() {
	if cancel := g.evidenceCancel[0]; cancel != nil {
		cancel()
		delete(g.evidenceCancel, 0)
	}
	g.previewSequence = 0
}

func (m *App) readGitLog(more bool) tea.Cmd {
	state := &m.git.log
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
		m.git.cancelLogPreview()
		m.git.panel.SetLog(nil, gitpanel.HistoryGraph{}, gitLogLabel(state.query), false)
	}
	state.waiting = false
	m.git.panel.SetHistorySearch(state.query.Search, gitLogFilterCount(state.query))
	parent, cancel := context.WithCancel(context.Background())
	state.cancel, state.started = cancel, true
	state.sequence++
	query := state.query
	query.Limit, query.Offset = gitLogPageSize, state.offset
	// Keep all pages of the current branch on the observed commit. Snapshot
	// reconciliation restarts the walk when HEAD changes.
	if query.Ref == "" && !query.AllRefs {
		query.Ref = state.owner.head
		query.TrackingTip = state.owner.tracking
	}
	base := gitLogResultMsg{owner: state.owner, sequence: state.sequence, offset: query.Offset}
	timeout := m.git.timeout
	if timeout <= 0 {
		timeout = defaultSourceControlTimeout
	}
	prior := state.entries
	m.git.panel.SetLogStatus(true, state.hasMore, nil)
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
func mergeGitLogPages(prior, page []gitrepo.LogEntry) []gitrepo.LogEntry {
	if len(prior) == 0 {
		return page
	}
	out := make([]gitrepo.LogEntry, len(prior), len(prior)+len(page))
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
	state := &m.git.log
	if m.git.panel == nil || state.cancel == nil || msg.sequence != state.sequence || msg.offset != state.offset ||
		msg.owner != state.owner || msg.owner != m.currentGitLogOwner() {
		return nil
	}
	state.cancel = nil
	if !m.gitLogVisible() {
		state.started = state.offset != 0
		m.git.panel.SetLogStatus(false, state.hasMore, nil)
		return nil
	}
	prior, _ := m.git.panel.SelectedCommit()
	if msg.err == nil {
		state.entries = msg.entries
		state.offset = msg.page.NextOffset
		state.hasMore = msg.page.HasMore && len(msg.page.Entries) != 0
		m.git.panel.SetLog(state.entries, msg.graph, gitLogLabel(state.query), msg.offset != 0)
	} else if m.Feedback != nil {
		m.Feedback.NotifyFailure("Could not load the Git history", msg.err)
	}
	m.git.panel.SetLogStatus(false, state.hasMore, msg.err)
	m.hostFor(gitpanel.HistoryID).MarkLayout()
	if msg.err == nil {
		if commit, ok := m.git.panel.SelectedCommit(); ok && (msg.offset == 0 || commit.Hash != prior.Hash) {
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
		if m.gitLogVisible() && m.git.log.cancel == nil {
			if commit, ok := m.git.panel.SelectedCommit(); ok {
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
		if m.gitLogVisible() && m.git.log.owner == m.currentGitLogOwner() {
			text, _ := action.Payload.(string)
			return m.editGitLogSearch(text), true
		}
		return nil, true
	}
	return nil, false
}

func (m *App) editGitLogSearch(text string) tea.Cmd {
	state := &m.git.log
	m.git.cancelLog()
	m.git.cancelLogPreview()
	state.query.Search = text
	state.waiting = strings.TrimSpace(text) != ""
	state.entries, state.offset, state.started, state.hasMore = nil, 0, false, false
	if !state.waiting {
		return m.readGitLog(false)
	}
	m.git.panel.SetLog(nil, gitpanel.HistoryGraph{}, gitLogLabel(state.query), false)
	m.git.panel.SetLogStatus(true, false, nil)
	return nil
}

func (m *App) applyGitLogSearch(msg ui.SearchDebouncedMsg) tea.Cmd {
	if m.git.panel == nil || !m.git.log.waiting || m.git.log.owner != m.currentGitLogOwner() ||
		msg.Value != m.git.log.query.Search || !m.git.panel.AcceptsHistorySearch(msg) {
		return nil
	}
	m.git.log.waiting = false
	return m.readGitLog(false)
}

func gitLogLabel(query gitrepo.LogQuery) string {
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

func gitLogFilterCount(query gitrepo.LogQuery) int {
	n := 0
	for _, active := range []bool{query.Message != "", query.Author != "", query.Path != "", query.FirstParent, !query.Since.IsZero(), !query.Until.IsZero(), query.Ref != "" || query.AllRefs} {
		if active {
			n++
		}
	}
	return n
}

func setGitLogPath(query *gitrepo.LogQuery, value string) error {
	if value != "" && (path.IsAbs(value) || path.Clean(value) != value || value == ".") {
		return usertext.InputError("Enter a path from the repository root.")
	}
	for part := range strings.SplitSeq(value, "/") {
		if part == ".." || strings.EqualFold(part, ".git") || strings.ContainsRune(part, 0) {
			return usertext.InputError("Enter a path inside the repository.")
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

func setGitLogDate(query *gitrepo.LogQuery, value string, until bool) error {
	var date time.Time
	if value = strings.TrimSpace(value); value != "" {
		var err error
		date, err = time.Parse(time.DateOnly, value)
		if err != nil || date.IsZero() {
			return usertext.InputError("Enter a date as YYYY-MM-DD.")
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
		return usertext.InputError("Set the start date on or before the end date.")
	}
	return nil
}
