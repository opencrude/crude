package viewmodel

import (
	"context"
	"path/filepath"
	"slices"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/screens/gitpanel"
	"crude/tui/screens/termdock"
	"crude/tui/ui"
	"crude/workspace"
)

const (
	gitRepositoryRefreshIdle  = 400 * time.Millisecond
	gitRepositoryRefreshBurst = 2 * time.Second
	// Connected shells may not receive a topology event for an external move
	// or for a newly initialized nested repository. Reconcile on a timer only
	// while the Repositories tab shows the list.
	gitRepositoryRefreshFallback = 5 * time.Second
)

// gitRepositoryCatalog is the shell's projection of the workspace worktrees.
// Opening the Git panel reads it once for the tab count and the status row;
// topology events and Ctrl+R refresh it; the Repositories tab also
// reconciles it on a timer.
type gitRepositoryCatalog struct {
	eventAt, burstAt time.Time
	rows             []workspace.GitRepositorySummary
	state            string
	manualRoot       string
	next             time.Time
	scanned          bool
	// autoOpened records that this showing of the panel already tried to
	// open the repository of the active editor's file.
	autoOpened bool
	request    *gitRepositoryCatalogRequest
	// states are row details read for visible rows; stateRead is the batch
	// in flight.
	states    map[string]gitRepositoryStateEntry
	stateRead *gitRepositoryCatalogRequest
}

type gitRepositoryStateEntry struct {
	state gitpanel.RepositoryState
	at    time.Time
}

type gitRepositoryStatesMsg struct {
	read   *gitRepositoryCatalogRequest
	states map[string]gitpanel.RepositoryState
}

const (
	// Row details stay fresh this long; a file change in the repository
	// expires them sooner.
	gitRepositoryStateTTL = time.Minute
	// Reads at once: each is one Git status process and a few file reads.
	gitRepositoryStateWorkers = 4
)

// tickGitRepositoryStates reads the details of the rows on screen that have
// none or old ones. Thousands of repositories cost only what is visible.
func (m *App) tickGitRepositoryStates(now time.Time) tea.Cmd {
	s := &m.gitRepositoryCatalog
	if s.stateRead != nil || !m.gitPanelOpen() || m.gitPanel.Mode() != gitpanel.ModeRepositories || m.workspaceAttachPending || m.asyncIOStopped.Load() {
		return nil
	}
	port, ok := m.ws.(shellport.GitRepositories)
	if !ok {
		return nil
	}
	current := m.gitPanel.Snapshot().RepositoryRoot
	var roots []string
	for _, root := range m.gitPanel.VisibleRepositories() {
		if entry, ok := s.states[root]; root == current || ok && now.Sub(entry.at) < gitRepositoryStateTTL {
			continue
		}
		roots = append(roots, root)
	}
	if len(roots) == 0 {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	read := &gitRepositoryCatalogRequest{owner: m.workspaceSwitchGen.Load(), cancel: cancel}
	s.stateRead = read
	return m.clientIOCommand(ctx, func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, defaultSourceControlTimeout)
		defer cancel()
		states := make(map[string]gitpanel.RepositoryState, len(roots))
		var mu sync.Mutex
		var wg sync.WaitGroup
		jobs := make(chan string)
		for range min(gitRepositoryStateWorkers, len(roots)) {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for root := range jobs {
					state := readGitRepositoryState(ctx, port, root)
					mu.Lock()
					states[root] = state
					mu.Unlock()
				}
			}()
		}
		for _, root := range roots {
			if ctx.Err() != nil {
				break
			}
			jobs <- root
		}
		close(jobs)
		wg.Wait()
		return gitRepositoryStatesMsg{read: read, states: states}
	})
}

func readGitRepositoryState(ctx context.Context, port shellport.GitRepositories, root string) gitpanel.RepositoryState {
	service, err := port.ResolveGitRepository(root)
	if err != nil || service == nil {
		return gitpanel.RepositoryState{Known: true, Failed: true}
	}
	snapshot, err := service.Snapshot(ctx)
	if err != nil || snapshot.RepositoryRoot != root {
		return gitpanel.RepositoryState{Known: true, Failed: true}
	}
	return gitpanel.RepositoryStateOf(snapshot)
}

func (m *App) applyGitRepositoryStates(msg gitRepositoryStatesMsg) {
	s := &m.gitRepositoryCatalog
	if msg.read == nil || msg.read != s.stateRead {
		return
	}
	s.stateRead.cancel()
	s.stateRead = nil
	if msg.read.owner != m.workspaceSwitchGen.Load() {
		return
	}
	if s.states == nil {
		s.states = make(map[string]gitRepositoryStateEntry, len(msg.states))
	}
	now := time.Now()
	for root, state := range msg.states {
		s.states[root] = gitRepositoryStateEntry{state: state, at: now}
	}
	m.projectGitRepositoryCatalog()
}

// expireGitRepositoryState marks the details of the repository that holds a
// changed file as old, so the row reads them again while it is visible.
func (m *App) expireGitRepositoryState(path string) {
	s := &m.gitRepositoryCatalog
	if path == "" || len(s.states) == 0 {
		return
	}
	if root := gitRepositoryForFile(s.rows, path); root != "" {
		delete(s.states, root)
	}
}

type gitRepositoryCatalogRequest struct {
	owner   uint64
	cancel  context.CancelFunc
	started time.Time
}

type gitRepositoryCatalogMsg struct {
	request *gitRepositoryCatalogRequest
	rows    []workspace.GitRepositorySummary
	err     error
}

// requestGitRepositoryRefresh coalesces topology changes while the Git panel is visible.
func (m *App) requestGitRepositoryRefresh(now time.Time) {
	if !m.gitPanelOpen() {
		return
	}
	s := &m.gitRepositoryCatalog
	s.eventAt = now
	if s.burstAt.IsZero() {
		s.burstAt = now
	}
}

// Reconcile only a visible panel. Catalog reads are independent of Git actions
// and use only HEAD metadata, not one full status snapshot per repository.
func (m *App) tickGitRepositoryCatalog(now time.Time) tea.Cmd {
	if !m.gitPanelOpen() || m.workspaceAttachPending || m.asyncIOStopped.Load() {
		m.hideGitRepositoryCatalog()
		return nil
	}
	if cmd := m.openGitRepositoryOfActiveFile(); cmd != nil {
		return cmd
	}
	s := &m.gitRepositoryCatalog
	if s.request != nil {
		return nil
	}
	switch {
	case !s.eventAt.IsZero():
		if now.Sub(s.eventAt) < gitRepositoryRefreshIdle && now.Sub(s.burstAt) < gitRepositoryRefreshBurst {
			return nil
		}
	case s.scanned && m.gitPanel.Mode() != gitpanel.ModeRepositories:
		return nil
	case now.Before(s.next):
		return nil
	}
	port, ok := m.ws.(shellport.GitRepositoryCatalog)
	if !ok {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	req := &gitRepositoryCatalogRequest{owner: m.workspaceSwitchGen.Load(), cancel: cancel, started: now}
	s.request = req
	s.eventAt, s.burstAt = time.Time{}, time.Time{}
	if s.next.IsZero() && len(s.rows) == 0 {
		s.state = "Finding repositories…"
		m.projectGitRepositoryCatalog()
	}
	return m.clientIOCommand(ctx, func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, defaultSourceControlTimeout)
		defer cancel()
		rows, err := port.RepositorySummaries(ctx)
		return gitRepositoryCatalogMsg{request: req, rows: rows, err: err}
	})
}

func (m *App) applyGitRepositoryCatalog(msg gitRepositoryCatalogMsg) {
	s := &m.gitRepositoryCatalog
	if msg.request == nil || msg.request != s.request {
		return
	}
	if msg.request.owner != m.workspaceSwitchGen.Load() || !m.gitPanelOpen() || m.workspaceAttachPending {
		m.hideGitRepositoryCatalog()
		return
	}
	s.request.cancel()
	s.request = nil
	s.scanned = true
	// The timer never spends more than a tenth of the time scanning: a large
	// folder that takes 2 s to list is reconciled every 20 s, not every 5 s.
	s.next = time.Now().Add(max(gitRepositoryRefreshFallback, 10*time.Since(msg.request.started)))
	state := ""
	if msg.err != nil {
		state = "Could not list repositories."
		msg.rows = s.rows
	}
	if state == s.state && slices.Equal(msg.rows, s.rows) {
		return
	}
	s.state, s.rows = state, msg.rows
	m.projectGitRepositoryCatalog()
}

func (m *App) hideGitRepositoryCatalog() {
	s := &m.gitRepositoryCatalog
	if s.request != nil {
		s.request.cancel()
		s.request = nil
	}
	if s.stateRead != nil {
		s.stateRead.cancel()
		s.stateRead = nil
	}
	s.next, s.scanned, s.autoOpened = time.Time{}, false, false
}

// openGitRepositoryOfActiveFile opens a repository when the workspace folder
// is not one and nothing is open yet: the one that holds the active editor's
// file, as the JetBrains branch widget follows the current file, or the only
// repository in the folder. It never replaces a repository the user opened.
func (m *App) openGitRepositoryOfActiveFile() tea.Cmd {
	s := &m.gitRepositoryCatalog
	if s.autoOpened || !s.scanned || m.gitRepository != "" || m.gitPanel.Snapshot().RepositoryRoot != "" || m.gitReadsInFlight != 0 {
		return nil
	}
	s.autoOpened = true
	root := ""
	if m.EditorState.Editor != nil && m.EditorState.Editor.IsOpen() {
		root = gitRepositoryForFile(s.rows, m.EditorState.Editor.FilePath())
	}
	if root == "" && len(s.rows) == 1 {
		root = s.rows[0].Root
	}
	if root == "" {
		return nil
	}
	return m.selectGitWorktreeIn(root, false, gitpanel.ModeChanges)
}

// gitRepositoryForFile is the deepest listed worktree that contains path.
func gitRepositoryForFile(rows []workspace.GitRepositorySummary, path string) string {
	best := ""
	for _, row := range rows {
		rel, err := filepath.Rel(row.Root, path)
		if err == nil && filepath.IsLocal(rel) && len(row.Root) > len(best) {
			best = row.Root
		}
	}
	return best
}

func (m *App) resetGitRepositoryCatalog() {
	m.hideGitRepositoryCatalog()
	m.gitRepositoryCatalog = gitRepositoryCatalog{}
	if m.gitPanel != nil {
		m.gitPanel.SetRepositories(nil, "")
	}
}

func (m *App) projectGitRepositoryCatalog() {
	if m.gitPanel == nil {
		return
	}
	s := &m.gitRepositoryCatalog
	rows := make([]gitpanel.RepositoryRow, 0, len(s.rows))
	active := m.gitPanel.Snapshot()
	for _, row := range s.rows {
		rows = append(rows, gitpanel.RepositoryRow(row))
	}
	// An explicitly opened worktree can be deeper than the discovery limit.
	if root := s.manualRoot; root != "" && root == active.RepositoryRoot && !slices.ContainsFunc(s.rows, func(row workspace.GitRepositorySummary) bool { return row.Root == root }) {
		path, err := filepath.Rel(m.ws.RootPath(), root)
		if err != nil || !filepath.IsLocal(path) {
			path = root
		}
		rows = append(rows, gitpanel.RepositoryRow{Root: root, Name: filepath.Base(root), Path: filepath.ToSlash(path), Branch: active.Branch})
	}
	m.gitPanel.SetRepositories(rows, s.state)
	states := make(map[string]gitpanel.RepositoryState, len(s.states))
	for root, entry := range s.states {
		states[root] = entry.state
	}
	m.gitPanel.SetRepositoryStates(states)
	if tab := m.panelTab(termdock.PanelGit); tab != nil && m.mainPanes != nil {
		if window := m.mainPanes.windows[tab.Group]; window != nil {
			window.frame.Host().MarkLayout()
			window.fw.MarkContentDirty()
			return
		}
	}
	if m.rootHost != nil {
		m.hostFor(m.gitPanel.ID()).MarkLayout()
	}
}

// selectGitRepositoryRow scopes the Git panel to a listed worktree and then
// shows it in mode. Files, terminals and agents keep the workspace root.
func (m *App) selectGitRepositoryRow(root string, mode gitpanel.Mode) tea.Cmd {
	if !m.gitPanelOpen() || root == "" {
		return nil
	}
	if root == m.gitPanel.Snapshot().RepositoryRoot {
		return m.showGitPanelMode(mode)
	}
	if !slices.ContainsFunc(m.gitRepositoryCatalog.rows, func(row workspace.GitRepositorySummary) bool { return row.Root == root }) {
		return nil
	}
	if cmd := m.selectGitWorktreeIn(root, false, mode); cmd != nil {
		return cmd
	}
	m.notifyGitRepositoryBusy()
	return nil
}

// showGitPanelMode switches the visible Git panel tab and focuses it.
func (m *App) showGitPanelMode(mode gitpanel.Mode) tea.Cmd {
	if mode == "" || !m.gitPanelOpen() {
		return nil
	}
	m.gitPanel.SetMode(mode)
	m.gitPanel.TakePendingFocus()
	m.focusGitPanelControl(m.gitPanel.PreferredFocus())
	cmd, _ := m.handleGitLogAction(ui.Action{ID: gitpanel.ActionLogEnter})
	return cmd
}

// focusGitPanelControl lays the panel out first: a control on the tab that
// was just shown is not mounted until then.
func (m *App) focusGitPanelControl(id ui.ComponentID) {
	if id == "" {
		return
	}
	if host := m.hostFor(m.gitPanel.ID()); host != nil {
		host.MarkLayout()
		host.Layout()
		host.Focus(id)
	}
}
