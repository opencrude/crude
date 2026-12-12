package viewmodel

import (
	"context"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/screens/gitpanel"
	"crude/tui/screens/termdock"
	"crude/tui/ui"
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
	discovered       []gitrepo.RepositorySummary
	excluded         map[string]bool
	rows             []gitrepo.RepositorySummary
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
	paths     map[string]string // worktree and metadata path to exact root
	pending   map[string]bool   // roots whose change rows need a read
	inFlight  map[string]bool   // true when invalidated during the current batch
	nextSweep time.Time
	stateRead *gitRepositoryCatalogRequest
}

type gitRepositoryStateEntry struct {
	state   gitpanel.RepositoryState
	changes []gitrepo.Change
	at      time.Time
}

type gitRepositoryStatesMsg struct {
	read   *gitRepositoryCatalogRequest
	states map[string]gitRepositoryStateEntry
}

const (
	// Row details stay fresh this long; a file change in the repository
	// expires them sooner.
	gitRepositoryStateTTL = time.Minute
	// Reads at once: each is one Git status process and a few file reads.
	gitRepositoryStateWorkers = 4
	gitRepositoryStateBatch   = 16
)

// tickGitRepositoryStates checks visible repository rows or a bounded batch
// of the cold or invalidated groups. It never schedules a process per repo at once.
func (m *App) tickGitRepositoryStates(now time.Time) tea.Cmd {
	s := &m.git.repositoryCatalog
	all := m.showingGitAllChanges()
	if s.stateRead != nil || !m.gitPanelOpen() || !all && m.git.panel.Mode() != gitpanel.ModeRepositories || m.workspaces.attachPending || m.asyncIOStopped.Load() {
		return nil
	}
	port, ok := m.ws.(shellport.GitRepositories)
	if !ok {
		return nil
	}
	current := m.git.panel.Snapshot().RepositoryRoot
	var roots []string
	if all {
		if !s.nextSweep.IsZero() && !now.Before(s.nextSweep) {
			m.git.queueAllChanges(true)
		}
		delete(s.pending, current) // the active snapshot has its own refresh owner
		for _, priority := range []bool{true, false} {
			for root, urgent := range s.pending {
				if len(roots) == gitRepositoryStateBatch {
					break
				}
				if urgent == priority {
					roots = append(roots, root)
				}
			}
		}
	} else {
		for _, root := range m.git.panel.VisibleRepositories() {
			if entry, ok := s.states[root]; root == current || ok && now.Sub(entry.at) < gitRepositoryStateTTL {
				continue
			}
			roots = append(roots, root)
			if len(roots) == gitRepositoryStateBatch {
				break
			}
		}
	}
	if len(roots) == 0 {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	read := &gitRepositoryCatalogRequest{owner: m.workspaces.switchGen.Load(), cancel: cancel}
	s.stateRead = read
	s.inFlight = make(map[string]bool, len(roots))
	for _, root := range roots {
		s.inFlight[root] = false
	}
	return m.clientIOCommand(ctx, func(ctx context.Context) tea.Msg {
		states := make(map[string]gitRepositoryStateEntry, len(roots))
		entries := make([]gitRepositoryStateEntry, len(roots))
		readGitRepositories(ctx, len(roots), func(ctx context.Context, i int) {
			entries[i] = readGitRepositoryState(ctx, port, roots[i])
		})
		for i, entry := range entries {
			if entry.state.Known {
				states[roots[i]] = entry
			}
		}
		return gitRepositoryStatesMsg{read: read, states: states}
	})
}

// readGitRepositories bounds native Git child processes without imposing a
// single-repository deadline on thousands of independent worktrees.
func readGitRepositories(ctx context.Context, count int, read func(context.Context, int)) {
	workers := min(gitRepositoryStateWorkers, count)
	var joined sync.WaitGroup
	for worker := range workers {
		joined.Go(func() {
			for i := worker; i < count && ctx.Err() == nil; i += workers {
				readCtx, cancel := context.WithTimeout(ctx, defaultSourceControlTimeout)
				read(readCtx, i)
				cancel()
			}
		})
	}
	joined.Wait()
}

func readGitRepositoryState(ctx context.Context, port shellport.GitRepositories, root string) gitRepositoryStateEntry {
	_, snapshot, err := loadGitGroupSnapshot(ctx, port, root)
	if err != nil {
		return gitRepositoryStateEntry{state: gitpanel.RepositoryState{Known: true, Failed: true}}
	}
	return gitRepositoryStateEntry{state: gitpanel.RepositoryStateOf(snapshot), changes: snapshot.Changes}
}

func (m *App) applyGitRepositoryStates(msg gitRepositoryStatesMsg) {
	s := &m.git.repositoryCatalog
	if msg.read == nil || msg.read != s.stateRead {
		return
	}
	s.stateRead.cancel()
	s.stateRead = nil
	inFlight := s.inFlight
	s.inFlight = nil
	if msg.read.owner != m.workspaces.switchGen.Load() {
		return
	}
	if s.states == nil {
		s.states = make(map[string]gitRepositoryStateEntry, len(msg.states))
	}
	now := time.Now()
	changed := false
	for root, entry := range msg.states {
		if inFlight[root] || s.paths[gitRepositoryPathKey(root)] != root {
			continue // a late result cannot clear a newer file change or removed row
		}
		old := s.states[root]
		if entry.state.Failed {
			entry.changes = old.changes
		}
		changed = changed || old.state.Failed != entry.state.Failed || !slices.Equal(old.changes, entry.changes)
		entry.at = now
		s.states[root] = entry
		delete(s.pending, root)
	}
	if m.showingGitAllChanges() {
		if len(s.pending) == 0 && s.nextSweep.IsZero() {
			s.nextSweep = now.Add(gitAllChangesSweep)
		}
		m.projectGitAllChanges(changed)
	} else {
		m.projectGitRepositoryStates()
	}
}

// expireRepositoryState maps filesystem events to the deepest worktree or
// its separate metadata directory. It only invalidates that repository.
func (g *gitFeature) expireRepositoryState(filename string) {
	s := &g.repositoryCatalog
	if filename == "" || len(s.paths) == 0 {
		return
	}
	for dir := gitRepositoryPathKey(filename); ; dir = path.Dir(dir) {
		if root, known := s.paths[dir]; known {
			if root != "" {
				g.invalidateRepositoryState(root)
			}
			return
		}
		if dir == path.Dir(dir) {
			return
		}
	}
}

func (g *gitFeature) invalidateRepositoryState(root string) {
	s := &g.repositoryCatalog
	if entry, ok := s.states[root]; ok {
		entry.at = time.Time{}
		s.states[root] = entry
	}
	if _, ok := s.inFlight[root]; ok {
		s.inFlight[root] = true
	}
	if s.pending != nil {
		s.pending[root] = true
	}
}

type gitRepositoryCatalogRequest struct {
	owner   uint64
	cancel  context.CancelFunc
	started time.Time
}

type gitRepositoryCatalogMsg struct {
	request *gitRepositoryCatalogRequest
	rows    []gitrepo.RepositorySummary
	err     error
}

// requestGitRepositoryRefresh coalesces topology changes while the Git panel is visible.
func (m *App) requestGitRepositoryRefresh(now time.Time) {
	if !m.gitPanelOpen() {
		return
	}
	s := &m.git.repositoryCatalog
	s.eventAt = now
	if s.burstAt.IsZero() {
		s.burstAt = now
	}
}

// Reconcile only a visible panel. Catalog reads are independent of Git actions
// and use only HEAD metadata, not one full status snapshot per repository.
func (m *App) tickGitRepositoryCatalog(now time.Time) tea.Cmd {
	if !m.gitPanelOpen() || m.workspaces.attachPending || m.asyncIOStopped.Load() {
		m.git.hideRepositoryCatalog()
		return nil
	}
	if cmd := m.openGitRepositoryOfActiveFile(); cmd != nil {
		return cmd
	}
	s := &m.git.repositoryCatalog
	if s.request != nil {
		return nil
	}
	switch {
	case !s.eventAt.IsZero():
		if now.Sub(s.eventAt) < gitRepositoryRefreshIdle && now.Sub(s.burstAt) < gitRepositoryRefreshBurst {
			return nil
		}
	case s.scanned && m.git.panel.Mode() != gitpanel.ModeRepositories && !m.showingGitAllChanges():
		return nil
	case now.Before(s.next):
		return nil
	}
	port, ok := m.ws.(shellport.GitRepositoryCatalog)
	if !ok {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	req := &gitRepositoryCatalogRequest{owner: m.workspaces.switchGen.Load(), cancel: cancel, started: now}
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
	s := &m.git.repositoryCatalog
	if msg.request == nil || msg.request != s.request {
		return
	}
	if msg.request.owner != m.workspaces.switchGen.Load() || !m.gitPanelOpen() || m.workspaces.attachPending {
		m.git.hideRepositoryCatalog()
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
		msg.rows = s.discovered
	}
	excluded := m.ws.LoadWorkspaceOverrides().GitMappings().Excluded
	if state == s.state && slices.Equal(msg.rows, s.discovered) && maps.Equal(excluded, s.excluded) {
		return
	}
	s.state, s.discovered = state, msg.rows
	m.projectGitRepositoryMappings(excluded)
}

func (m *App) applyGitRepositoryMappings(excluded map[string]bool) {
	if m.git.panel != nil && !maps.Equal(excluded, m.git.repositoryCatalog.excluded) {
		m.projectGitRepositoryMappings(excluded)
	}
}

func (s *gitRepositoryCatalog) indexPaths() {
	paths := make(map[string]string, len(s.rows))
	for _, row := range s.rows {
		paths[gitRepositoryPathKey(row.Root)] = row.Root
		if row.GitDir != "" {
			paths[gitRepositoryPathKey(row.GitDir)] = row.Root
		}
	}
	if len(s.excluded) > 0 {
		for _, row := range s.discovered {
			if s.isExcluded(row.Root) {
				paths[gitRepositoryPathKey(row.Root)] = ""
				if row.GitDir != "" {
					paths[gitRepositoryPathKey(row.GitDir)] = ""
				}
			}
		}
	}
	for root := range s.states {
		if paths[gitRepositoryPathKey(root)] != root {
			delete(s.states, root)
		}
	}
	for root := range s.pending {
		if paths[gitRepositoryPathKey(root)] != root {
			delete(s.pending, root)
		}
	}
	s.paths = paths
}

func (m *App) projectGitRepositoryMappings(excluded map[string]bool) {
	s := &m.git.repositoryCatalog
	if !maps.Equal(s.excluded, excluded) {
		m.git.repositoryGen++ // pending selection, group or fetch confirmations cannot use the old scope
		s.autoOpened = false
		s.excluded = maps.Clone(excluded)
	}
	s.rows = s.discovered
	if len(excluded) > 0 {
		s.rows = make([]gitrepo.RepositorySummary, 0, len(s.discovered))
		for _, row := range s.discovered {
			if !s.isExcluded(row.Root) {
				s.rows = append(s.rows, row)
			}
		}
	}
	s.indexPaths()
	m.projectGitRepositoryCatalog()
	if m.showingGitAllChanges() {
		m.git.queueAllChanges(false)
		m.projectGitAllChanges(true)
	}
}

func (g *gitFeature) hideRepositoryCatalog() {
	s := &g.repositoryCatalog
	if s.request != nil {
		s.request.cancel()
		s.request = nil
	}
	if s.stateRead != nil {
		s.stateRead.cancel()
		s.stateRead = nil
		s.inFlight = nil
	}
	s.next, s.scanned, s.autoOpened = time.Time{}, false, false
}

// openGitRepositoryOfActiveFile opens a repository when the workspace folder
// is not one and nothing is open yet: the one that holds the active editor's
// file, as the JetBrains branch widget follows the current file, or the only
// repository in the folder. It never replaces a repository the user opened.
func (m *App) openGitRepositoryOfActiveFile() tea.Cmd {
	s := &m.git.repositoryCatalog
	if s.autoOpened || !s.scanned || m.git.repository != "" || m.git.panel.Snapshot().RepositoryRoot != "" || m.git.readsInFlight != 0 {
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
	// Automatic discovery may update the active branch, but must not
	// override the grouped view or the tab the user selected meanwhile.
	return m.selectGitWorktree(root, false)
}

// gitRepositoryForFile is the deepest listed worktree that contains path.
func gitRepositoryForFile(rows []gitrepo.RepositorySummary, path string) string {
	best := ""
	for _, row := range rows {
		rel, err := filepath.Rel(row.Root, path)
		if err == nil && filepath.IsLocal(rel) && len(row.Root) > len(best) {
			best = row.Root
		}
	}
	return best
}

func (g *gitFeature) resetRepositoryCatalog() {
	g.hideRepositoryCatalog()
	g.repositoryCatalog = gitRepositoryCatalog{}
	if g.panel != nil {
		g.panel.SetRepositories(nil, "")
		g.panel.SetAllRepositoryChanges(false)
		g.panel.SetAllChanges(nil, "", true)
	}
}

func (m *App) projectGitRepositoryCatalog() {
	if m.git.panel == nil {
		return
	}
	s := &m.git.repositoryCatalog
	rows := make([]gitpanel.RepositoryRow, 0, len(s.rows))
	active := m.git.panel.Snapshot()
	for _, row := range s.rows {
		rows = append(rows, gitpanel.RepositoryRow{Root: row.Root, Name: row.Name, Path: row.Path, Branch: row.Branch})
	}
	// An explicitly opened worktree can be deeper than the discovery limit.
	if root := s.manualRoot; root != "" && root == active.RepositoryRoot && !s.isExcluded(root) && !slices.ContainsFunc(s.rows, func(row gitrepo.RepositorySummary) bool { return row.Root == root }) {
		path, err := filepath.Rel(m.ws.RootPath(), root)
		if err != nil || !filepath.IsLocal(path) {
			path = root
		}
		rows = append(rows, gitpanel.RepositoryRow{Root: root, Name: filepath.Base(root), Path: filepath.ToSlash(path), Branch: active.Branch})
	}
	all := m.git.panel.AllRepositoryChanges()
	m.git.panel.SetRepositories(rows, s.state)
	if !all && m.git.panel.AllRepositoryChanges() {
		// Several repositories open on every repository's Changes.
		m.git.queueAllChanges(false)
		m.projectGitAllChanges(true)
	}
	m.projectGitRepositoryStates()
}

func (m *App) projectGitRepositoryStates() {
	s := &m.git.repositoryCatalog
	states := make(map[string]gitpanel.RepositoryState, len(s.states))
	for root, entry := range s.states {
		states[root] = entry.state
	}
	m.git.panel.SetRepositoryStates(states)
	if tab := m.panelTab(termdock.PanelGit); tab != nil && m.panes.layout != nil {
		if window := m.panes.layout.windows[tab.Group]; window != nil {
			window.frame.Host().MarkLayout()
			window.fw.MarkContentDirty()
			return
		}
	}
	if m.rootHost != nil {
		m.hostFor(m.git.panel.ID()).MarkLayout()
	}
}

// selectGitRepositoryRow scopes the Git panel to a listed worktree and then
// shows it in mode. Files, terminals and agents keep the workspace root.
func (m *App) selectGitRepositoryRow(root string, mode gitpanel.Mode) tea.Cmd {
	if !m.gitPanelOpen() || root == "" {
		return nil
	}
	if root == m.git.panel.Snapshot().RepositoryRoot {
		if mode == gitpanel.ModeChanges {
			m.git.panel.SetAllRepositoryChanges(false)
		}
		return m.showGitPanelMode(mode)
	}
	if !slices.ContainsFunc(m.git.repositoryCatalog.rows, func(row gitrepo.RepositorySummary) bool { return row.Root == root }) {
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
	m.git.panel.SetMode(mode)
	m.git.panel.TakePendingFocus()
	m.focusGitPanelControl(m.git.panel.PreferredFocus())
	cmd, _ := m.handleGitLogAction(ui.Action{ID: gitpanel.ActionLogEnter})
	return cmd
}

// focusGitPanelControl lays the panel out first: a control on the tab that
// was just shown is not mounted until then.
func (m *App) focusGitPanelControl(id ui.ComponentID) {
	if id == "" {
		return
	}
	if host := m.hostFor(m.git.panel.ID()); host != nil {
		host.MarkLayout()
		host.Layout()
		host.Focus(id)
	}
}
