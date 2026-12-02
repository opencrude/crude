package viewmodel

import (
	"context"
	"errors"
	"fmt"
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
}

type gitLogResultMsg struct {
	owner    gitLogOwner
	sequence uint64
	offset   int
	page     workspace.GitLogPage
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
		m.gitPanel.SetLog(nil, "", false, false, nil)
	}
	if !m.gitLogVisible() {
		m.cancelGitLog()
		return nil
	}
	if state.started {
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
		m.gitPanel.SetLog(state.entries, gitLogLabel(state.query), false, state.hasMore, nil)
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
	if !ok || (more && (!state.hasMore || state.cancel != nil)) {
		return nil
	}
	if state.cancel != nil {
		state.cancel()
	}
	if !more {
		state.entries, state.offset, state.hasMore = nil, 0, false
		m.cancelGitLogPreview()
	}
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
	m.gitPanel.SetLog(state.entries, gitLogLabel(state.query), true, false, nil)
	return m.clientIOCommand(parent, func(ctx context.Context) tea.Msg {
		defer cancel()
		ctx, cancelDeadline := context.WithTimeout(ctx, timeout)
		defer cancelDeadline()
		msg := base
		msg.page, msg.err = service.Log(ctx, query)
		return msg
	})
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
		m.gitPanel.SetLog(state.entries, gitLogLabel(state.query), false, state.hasMore, nil)
		return nil
	}
	if msg.err == nil && msg.page.RepositoryRoot != msg.owner.root {
		msg.err = errors.New("could not read history for this repository")
	}
	if msg.err == nil {
		seen := make(map[string]bool, len(state.entries)+len(msg.page.Entries))
		for _, commit := range state.entries {
			seen[commit.Hash] = true
		}
		for _, entry := range msg.page.Entries {
			if !seen[entry.Hash] {
				state.entries = append(state.entries, entry)
				seen[entry.Hash] = true
			}
		}
		state.offset += len(msg.page.Entries)
		state.hasMore = msg.page.HasMore && len(msg.page.Entries) != 0
	}
	prior, _ := m.gitPanel.SelectedCommit()
	m.gitPanel.SetLog(state.entries, gitLogLabel(state.query), false, state.hasMore, msg.err)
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
	case gitpanel.ActionLogCommitActions:
		return m.openGitCommitActions(), true
	case gitpanel.ActionLogMore:
		return m.readGitLog(true), true
	}
	return nil, false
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
	n := 0
	for _, active := range []bool{query.Message != "", query.Author != "", query.Path != "", query.FirstParent, !query.Since.IsZero(), !query.Until.IsZero()} {
		if active {
			n++
		}
	}
	switch n {
	case 0:
		return label
	case 1:
		return label + " · 1 filter"
	default:
		return fmt.Sprintf("%s · %d filters", label, n)
	}
}

func (m *App) openGitLogFilters() tea.Cmd {
	if !m.gitLogVisible() {
		return nil
	}
	owner := m.currentGitLogOwner()
	if owner.root == "" || owner != m.gitLog.owner {
		return nil
	}
	if _, ok := m.gitPanelService().(shellport.GitHistory); !ok {
		return nil
	}
	query := m.gitLog.query
	current := func() bool { return m.gitLogVisible() && m.currentGitLogOwner() == owner && m.gitLog.query == query }
	apply := func(next workspace.GitLogQuery) {
		if current() {
			m.gitLog.query = next
			m.runDetachedAsyncCmd(m.readGitLog(false))
		}
	}
	text := func(label, prompt, value string, set func(*workspace.GitLogQuery, string) error) ui.ContextMenuItem {
		return ui.ContextMenuItem{Label: label, Detail: value, Action: func() {
			if !current() {
				return
			}
			m.openTextPrompt(ui.TextPromptGeneric, label, prompt, value, func(value string) error {
				next := query
				if err := set(&next, value); err != nil {
					return err
				}
				apply(next)
				return nil
			})
		}}
	}
	items := []ui.ContextMenuItem{
		text("Search commit messages", "Enter text. Leave blank to clear.", query.Message, func(q *workspace.GitLogQuery, value string) error {
			q.Message = value
			return nil
		}),
		text("Author", "Enter a name or email. Leave blank to clear.", query.Author, func(q *workspace.GitLogQuery, value string) error {
			q.Author = value
			return nil
		}),
		text("File or folder", "Path from the repository root. Blank clears.", query.Path, setGitLogPath),
		text("Branch, tag or commit", "Leave blank to use the current branch.", query.Ref, func(q *workspace.GitLogQuery, value string) error {
			q.Ref, q.AllRefs, q.ExcludeCommit = strings.TrimSpace(value), false, ""
			return nil
		}),
		text("Since", "Commit date in UTC (YYYY-MM-DD). Blank clears.", gitLogDateText(query.Since), func(q *workspace.GitLogQuery, value string) error {
			return setGitLogDate(q, value, false)
		}),
		text("Until", "Commit date in UTC (YYYY-MM-DD). Blank clears.", gitLogDateText(query.Until), func(q *workspace.GitLogQuery, value string) error {
			return setGitLogDate(q, value, true)
		}),
	}
	allRefs := "Include all branches and tags"
	if query.AllRefs {
		allRefs = "Use the current branch only"
	}
	firstParent := "Follow only the first parent"
	if query.FirstParent {
		firstParent = "Follow all parents"
	}
	items = append(items,
		ui.ContextMenuItem{Label: allRefs, Action: func() {
			next := query
			next.Ref, next.AllRefs, next.ExcludeCommit = "", !query.AllRefs, ""
			apply(next)
		}},
		ui.ContextMenuItem{Label: firstParent, Action: func() { next := query; next.FirstParent = !query.FirstParent; apply(next) }},
		ui.ContextMenuItem{Label: "Clear filters", Disabled: query == (workspace.GitLogQuery{}), Action: func() { apply(workspace.GitLogQuery{}) }})
	return m.openContextMenuState(tea.Mouse{X: max(0, m.width/2-18), Y: max(m.shellTopRow(), m.height/2)}, &ui.ContextMenuState{
		Title: "History filters", Sections: []ui.ContextMenuSection{{Items: items}},
	})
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
