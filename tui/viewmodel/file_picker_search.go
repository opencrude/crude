package viewmodel

import (
	"context"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/filetree"
	filepickerscreen "crude/tui/screens/filepicker"
	"crude/tui/ui"
	"crude/workspace/pathbrowse"
)

type pickerPathSearchResultMsg struct {
	target     *filepickerscreen.Screen
	generation uint64
	intent     filepickerscreen.IntentToken
	query      string
	catalog    pathbrowse.Catalog
	matches    []filetree.PathMatch
	openFiles  *filetree.Model
	items      []ui.TreeItem
	err        error
}

type pickerSearchProjection struct {
	root       string
	openFile   bool
	showHidden bool
}

func (p pickerSearchProjection) rank(result pickerPathSearchResultMsg) pickerPathSearchResultMsg {
	entries := result.catalog.Entries
	if p.openFile && filepath.Clean(result.catalog.Root) != filepath.Clean(p.root) {
		// Project catalogs are cached in project-root coordinates. Match only
		// descendants and rank them relative to the picker folder.
		entries = nil
		for _, entry := range result.catalog.Entries {
			rel, err := filepath.Rel(p.root, entry.Path)
			if err == nil && rel != "." && filepath.IsLocal(rel) {
				entry.Relative = rel
				entries = append(entries, entry)
			}
		}
	}
	matches := filetree.RankPathEntries(entries, result.query)
	if p.openFile {
		result.openFiles = filetree.NewOpenFileSearchModel(p.root, matches)
		result.openFiles.SetShowHidden(p.showHidden)
		result.items = filetree.TreeItems(result.openFiles)
	} else {
		result.matches = matches
	}
	return result
}

func (m *App) beginPickerPathSearch(msg filepickerscreen.SearchMsg) tea.Cmd {
	if msg.Target == nil || !msg.ValidFor(m.FilePicker) {
		return nil
	}
	if strings.TrimSpace(msg.Query) == "" {
		m.pausePathSearch(msg.Target)
		msg.Target.ClearPathSearch()
		m.markFilePickerDirty()
		return nil
	}
	if !msg.Target.BeginPathSearch(msg.Query) {
		return nil
	}
	state := asyncIOStateFor(m)
	root := msg.Target.Current()
	directoriesOnly := msg.Target.Mode() == filepickerscreen.ModeFolder
	includeHidden := msg.Target.ShowHidden()
	projection := pickerSearchProjection{root: root, openFile: msg.Target.Mode() == filepickerscreen.ModeOpenFile, showHidden: includeHidden}
	state.mu.Lock()
	state.pathSearchQuery[msg.Target] = msg.Query
	state.pathSearchIntent[msg.Target] = msg.Intent()
	if state.pathSearchRoot[msg.Target] == root && state.pathSearchDirsOnly[msg.Target] == directoriesOnly && state.pathSearchHidden[msg.Target] == includeHidden {
		if state.pathSearchRunning[msg.Target] {
			// The active walk is independent of the query. Only the latest query
			// and intent need to be replaced; its completion will rank against
			// these values.
			state.mu.Unlock()
			return nil
		}
		if catalog, ok := state.pathSearchCatalog[msg.Target]; ok {
			state.nextPathSearch++
			generation := state.nextPathSearch
			state.latestPathSearch[msg.Target] = generation
			state.pathSearchRunning[msg.Target] = true
			state.mu.Unlock()
			return rankPickerCatalogCmd(msg.Target, generation, msg.Query, msg.Intent(), catalog, projection)
		}
	}
	if cancel := state.pathSearchCancel[msg.Target]; cancel != nil {
		cancel()
	}
	state.nextPathSearch++
	generation := state.nextPathSearch
	ctx, cancel := context.WithCancel(context.Background())
	state.latestPathSearch[msg.Target] = generation
	state.pathSearchCancel[msg.Target] = cancel
	state.pathSearchRoot[msg.Target] = root
	state.pathSearchDirsOnly[msg.Target] = directoriesOnly
	state.pathSearchHidden[msg.Target] = includeHidden
	state.pathSearchRunning[msg.Target] = true
	state.mu.Unlock()
	files, connected := m.ws.(shellport.ClientFiles)
	workspaceRoot := m.ws.RootPath()

	return func() tea.Msg {
		var catalog pathbrowse.Catalog
		var err error
		if connected {
			if folders, ok := files.(interface {
				CatalogFolders(context.Context, string, bool) (pathbrowse.Catalog, error)
			}); ok && directoriesOnly {
				catalog, err = folders.CatalogFolders(ctx, root, includeHidden)
			} else if browser, ok := files.(interface {
				CatalogExternalFiles(context.Context, string, bool) (pathbrowse.Catalog, error)
			}); ok && projection.openFile && !clientPathWithinRoot(files.CanonicalClientPath(workspaceRoot), files.CanonicalClientPath(root)) {
				catalog, err = browser.CatalogExternalFiles(ctx, root, includeHidden)
			} else {
				catalog, err = files.CatalogFiles(ctx, includeHidden)
			}
			if directoriesOnly {
				entries := catalog.Entries[:0]
				for _, entry := range catalog.Entries {
					if entry.IsDir {
						entries = append(entries, entry)
					}
				}
				catalog.Entries = entries
			}
		} else {
			catalog, err = pathbrowse.Scan(ctx, pathbrowse.Request{Root: root, DirectoriesOnly: directoriesOnly, IncludeHidden: includeHidden})
		}
		state.mu.Lock()
		query := state.pathSearchQuery[msg.Target]
		intent := state.pathSearchIntent[msg.Target]
		state.mu.Unlock()
		result := pickerPathSearchResultMsg{
			target: msg.Target, generation: generation, intent: intent,
			query: query, catalog: catalog, err: err,
		}
		if err == nil {
			return projection.rank(result)
		}
		return result
	}
}

func rankPickerCatalogCmd(
	target *filepickerscreen.Screen,
	generation uint64,
	query string,
	intent filepickerscreen.IntentToken,
	catalog pathbrowse.Catalog,
	projection pickerSearchProjection,
) tea.Cmd {
	return func() tea.Msg {
		return projection.rank(pickerPathSearchResultMsg{
			target: target, generation: generation, intent: intent,
			query: query, catalog: catalog,
		})
	}
}

func (m *App) applyPickerPathSearchResult(result pickerPathSearchResultMsg) tea.Cmd {
	if m == nil || result.target == nil {
		return nil
	}
	state := asyncIOStateFor(m)
	state.mu.Lock()
	latest := state.latestPathSearch[result.target]
	if result.generation == 0 || result.generation != latest {
		state.mu.Unlock()
		return nil
	}
	currentQuery := state.pathSearchQuery[result.target]
	currentIntent := state.pathSearchIntent[result.target]
	if result.err == nil {
		state.pathSearchCatalog[result.target] = result.catalog
	}
	state.pathSearchRunning[result.target] = false
	if cancel := state.pathSearchCancel[result.target]; cancel != nil {
		delete(state.pathSearchCancel, result.target)
	}
	state.mu.Unlock()

	if result.err != nil {
		if result.target.IsCurrentIntent(currentIntent.Epoch, currentIntent.Sequence) {
			result.target.SetError(result.err)
			m.markFilePickerDirty()
		}
		return nil
	}
	if !result.target.IsCurrentIntent(currentIntent.Epoch, currentIntent.Sequence) {
		return nil
	}
	if result.query != currentQuery {
		state.mu.Lock()
		state.pathSearchRunning[result.target] = true
		state.mu.Unlock()
		projection := pickerSearchProjection{root: result.target.Current(),
			openFile: result.target.Mode() == filepickerscreen.ModeOpenFile, showHidden: result.target.ShowHidden()}
		return rankPickerCatalogCmd(result.target, result.generation, currentQuery, currentIntent, result.catalog, projection)
	}
	if result.target != m.FilePicker || !result.target.IsOpen() {
		return nil
	}
	if result.openFiles != nil {
		result.target.ApplyOpenFileSearch(currentQuery, result.openFiles, result.items, result.catalog.Truncated)
	} else {
		result.target.ApplyPathSearch(currentQuery, result.matches)
	}
	m.markFilePickerDirty()
	return nil
}

// pausePathSearch stops an incomplete walk but retains a completed catalog for
// the same picker root so clearing and retyping a query never rescans it.
func (m *App) pausePathSearch(target *filepickerscreen.Screen) {
	if m == nil || target == nil {
		return
	}
	state := asyncIOStateFor(m)
	state.mu.Lock()
	state.nextPathSearch++
	delete(state.latestPathSearch, target)
	delete(state.pathSearchQuery, target)
	delete(state.pathSearchIntent, target)
	state.pathSearchRunning[target] = false
	if cancel := state.pathSearchCancel[target]; cancel != nil {
		cancel()
		delete(state.pathSearchCancel, target)
	}
	state.mu.Unlock()
}

func (m *App) invalidatePathSearch(target *filepickerscreen.Screen) {
	if m == nil || target == nil {
		return
	}
	state := asyncIOStateFor(m)
	state.mu.Lock()
	state.nextPathSearch++
	delete(state.latestPathSearch, target)
	delete(state.pathSearchRoot, target)
	delete(state.pathSearchDirsOnly, target)
	delete(state.pathSearchHidden, target)
	delete(state.pathSearchCatalog, target)
	delete(state.pathSearchRunning, target)
	delete(state.pathSearchQuery, target)
	delete(state.pathSearchIntent, target)
	if cancel := state.pathSearchCancel[target]; cancel != nil {
		cancel()
		delete(state.pathSearchCancel, target)
	}
	state.mu.Unlock()
}
