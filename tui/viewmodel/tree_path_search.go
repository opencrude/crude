package viewmodel

import (
	"context"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/tui/filetree"
	"crude/tui/screens/shelltree"
	"crude/workspace/pathbrowse"
)

type treePathSearchState struct {
	next    uint64
	latest  map[*shelltree.Screen]uint64
	cancel  map[*shelltree.Screen]context.CancelFunc
	root    map[*shelltree.Screen]string
	hidden  map[*shelltree.Screen]bool
	running map[*shelltree.Screen]bool
	query   map[*shelltree.Screen]string
	catalog map[*shelltree.Screen]pathbrowse.Catalog
	// changes counts new and removed names. A list that was read before the
	// last one is used once and not kept.
	changes uint64
	timer   bool          // a rescan is on its way
	took    time.Duration // the last scan
}

// The names under an open search are read again after treeSearchRest times the
// last scan, within these limits, however often files change.
const (
	treeSearchRest    = 10
	treeSearchLeast   = 250 * time.Millisecond
	treeSearchLongest = 30 * time.Second
)

// treeSearchDueMsg reads the names again for the search that is open.
type treeSearchDueMsg struct {
	target     *shelltree.Screen
	generation uint64 // of the workspace
}

// refreshTreeSearch keeps searches for files honest after names changed. A
// closed search reads the names when it opens; an open one reads them again.
func (m *App) refreshTreeSearch(changes []coreprotocol.FileChange) tea.Cmd {
	if !slices.ContainsFunc(changes, func(c coreprotocol.FileChange) bool {
		return c.Resync || !c.Git && (c.Created || c.Removed)
	}) {
		return nil
	}
	target := m.tree.screen
	parent := asyncIOStateFor(m)
	parent.mu.Lock()
	defer parent.mu.Unlock()
	clear(parent.pathSearchCatalog)
	parent.pathSearchChanges++
	state := parent.treePathSearch
	state.changes++
	clear(state.catalog)
	if target == nil || state.timer || strings.TrimSpace(state.query[target]) == "" {
		return nil
	}
	state.timer = true
	due := treeSearchDueMsg{target, m.workspaces.switchGen.Load()}
	return tea.Tick(min(max(state.took*treeSearchRest, treeSearchLeast), treeSearchLongest), func(time.Time) tea.Msg { return due })
}

func (m *App) rescanTreeSearch(due treeSearchDueMsg) tea.Cmd {
	parent := asyncIOStateFor(m)
	parent.mu.Lock()
	state := parent.treePathSearch
	state.timer = false
	query, running := state.query[due.target], state.running[due.target]
	parent.mu.Unlock()
	if due.target != m.tree.screen || due.generation != m.workspaces.switchGen.Load() || m.asyncIOStopped.Load() || strings.TrimSpace(query) == "" {
		return nil
	}
	if running { // its result is older than the change
		return m.refreshTreeSearch([]coreprotocol.FileChange{{Resync: true}})
	}
	return m.beginTreePathSearch(query)
}

func newTreePathSearchState() *treePathSearchState {
	return &treePathSearchState{
		latest:  make(map[*shelltree.Screen]uint64),
		cancel:  make(map[*shelltree.Screen]context.CancelFunc),
		root:    make(map[*shelltree.Screen]string),
		hidden:  make(map[*shelltree.Screen]bool),
		running: make(map[*shelltree.Screen]bool),
		query:   make(map[*shelltree.Screen]string),
		catalog: make(map[*shelltree.Screen]pathbrowse.Catalog),
	}
}

func (s *treePathSearchState) clear() {
	for key := range s.latest {
		delete(s.latest, key)
	}
	for key := range s.root {
		delete(s.root, key)
	}
	for key := range s.hidden {
		delete(s.hidden, key)
	}
	for key := range s.running {
		delete(s.running, key)
	}
	for key := range s.query {
		delete(s.query, key)
	}
	for key := range s.catalog {
		delete(s.catalog, key)
	}
}

type treePathSearchResultMsg struct {
	target     *shelltree.Screen
	generation uint64
	query      string
	catalog    pathbrowse.Catalog
	changes    uint64 // state.changes before the names were read
	matches    []filetree.PathMatch
	err        error
}

func (m *App) beginTreePathSearch(query string) tea.Cmd {
	if m == nil || m.tree.screen == nil || m.Tree == nil || m.Tree.Model == nil {
		return nil
	}
	target := m.tree.screen
	if strings.TrimSpace(query) == "" {
		m.pauseTreePathSearch(target)
		target.ClearPathSearch()
		return nil
	}
	if !target.BeginPathSearch(query) {
		return nil
	}
	state := asyncIOStateFor(m).treePathSearch
	root := m.Tree.Model.RootPath()
	includeHidden := m.Tree.Model.ShowHidden()
	stateParent := asyncIOStateFor(m)
	stateParent.mu.Lock()
	state.query[target] = query
	if state.root[target] == root && state.hidden[target] == includeHidden {
		if state.running[target] {
			stateParent.mu.Unlock()
			return nil
		}
		if catalog, ok := state.catalog[target]; ok {
			state.next++
			generation := state.next
			state.latest[target] = generation
			stateParent.mu.Unlock()
			return rankTreeCatalogCmd(target, generation, query, catalog, state.changes)
		}
	}
	if cancel := state.cancel[target]; cancel != nil {
		cancel()
	}
	state.next++
	generation := state.next
	ctx, cancel := context.WithCancel(context.Background())
	state.latest[target] = generation
	state.cancel[target] = cancel
	state.root[target] = root
	state.hidden[target] = includeHidden
	state.running[target] = true
	changes := state.changes
	stateParent.mu.Unlock()
	files, connected := m.ws.(shellport.ClientFiles)

	return func() tea.Msg {
		began := time.Now()
		var catalog pathbrowse.Catalog
		var err error
		if connected {
			catalog, err = files.CatalogFiles(ctx, includeHidden)
		} else {
			catalog, err = pathbrowse.Scan(ctx, pathbrowse.Request{Root: root, IncludeHidden: includeHidden})
		}
		stateParent.mu.Lock()
		latestQuery := state.query[target]
		state.took = time.Since(began)
		stateParent.mu.Unlock()
		result := treePathSearchResultMsg{target: target, generation: generation, query: latestQuery, catalog: catalog, changes: changes, err: err}
		if err == nil {
			result.matches = filetree.RankPathEntries(catalog.Entries, latestQuery)
		}
		return result
	}
}

func rankTreeCatalogCmd(target *shelltree.Screen, generation uint64, query string, catalog pathbrowse.Catalog, changes uint64) tea.Cmd {
	return func() tea.Msg {
		return treePathSearchResultMsg{
			target: target, generation: generation, query: query, catalog: catalog, changes: changes,
			matches: filetree.RankPathEntries(catalog.Entries, query),
		}
	}
}

func (m *App) applyTreePathSearchResult(result treePathSearchResultMsg) tea.Cmd {
	if m == nil || result.target == nil {
		return nil
	}
	stateParent := asyncIOStateFor(m)
	stateParent.mu.Lock()
	state := stateParent.treePathSearch
	latest := state.latest[result.target]
	if result.generation == 0 || result.generation != latest {
		stateParent.mu.Unlock()
		return nil
	}
	query := state.query[result.target]
	if result.err == nil && result.changes == state.changes {
		state.catalog[result.target] = result.catalog
	}
	state.running[result.target] = false
	delete(state.cancel, result.target)
	stateParent.mu.Unlock()
	if result.err != nil {
		return nil
	}
	if result.query != query {
		return rankTreeCatalogCmd(result.target, result.generation, query, result.catalog, result.changes)
	}
	if result.target != m.tree.screen || !result.target.Visible() {
		return nil
	}
	result.target.ApplyPathSearch(query, result.matches)
	if m.rootHost != nil {
		m.rootHost.MarkLayout()
	}
	return nil
}

func (m *App) pauseTreePathSearch(target *shelltree.Screen) {
	if m == nil || target == nil {
		return
	}
	stateParent := asyncIOStateFor(m)
	stateParent.mu.Lock()
	state := stateParent.treePathSearch
	state.next++
	delete(state.latest, target)
	delete(state.query, target)
	state.running[target] = false
	if cancel := state.cancel[target]; cancel != nil {
		cancel()
		delete(state.cancel, target)
	}
	stateParent.mu.Unlock()
}

func (m *App) invalidateTreePathSearch() {
	if m == nil || m.tree.screen == nil {
		return
	}
	stateParent := asyncIOStateFor(m)
	stateParent.mu.Lock()
	state := stateParent.treePathSearch
	state.next++
	if cancel := state.cancel[m.tree.screen]; cancel != nil {
		cancel()
	}
	delete(state.latest, m.tree.screen)
	delete(state.cancel, m.tree.screen)
	delete(state.root, m.tree.screen)
	delete(state.hidden, m.tree.screen)
	delete(state.running, m.tree.screen)
	delete(state.query, m.tree.screen)
	delete(state.catalog, m.tree.screen)
	stateParent.mu.Unlock()
}
