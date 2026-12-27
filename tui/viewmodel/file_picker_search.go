package viewmodel

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/tui/filetree"
	filepickerscreen "crude/tui/screens/filepicker"
	"crude/tui/ui"
	"crude/types/usertext"
	"crude/workspace/pathbrowse"
)

type pickerLookupFailure struct {
	intent filepickerscreen.NavigateMsg
	reason string
}

func (m *App) resolvePickerPath(msg filepickerscreen.NavigateMsg) tea.Cmd {
	owner := m.ws
	marks := msg.Target.SelectedPaths()
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, directoryAsyncTimeout)
		defer cancel()
		var entry coreprotocol.ClientDirectoryEntry
		var err error
		if host, ok := owner.(interface {
			ResolvePickerPath(context.Context, string) (coreprotocol.ClientDirectoryEntry, error)
		}); ok {
			entry, err = host.ResolvePickerPath(ctx, msg.Path)
		} else if _, connected := owner.(shellport.ClientFiles); connected {
			err = errors.New("host path lookup is unavailable")
		} else {
			entry.Path, err = filepath.EvalSymlinks(msg.Path)
			if err == nil {
				var info os.FileInfo
				info, err = os.Stat(entry.Path)
				entry.IsDir = err == nil && info.IsDir()
			}
		}
		if err != nil {
			reason := usertext.ReasonOr(err, "Check the path and its permissions.")
			if fault, ok := errors.AsType[*coreprotocol.Fault](err); ok && fault.Code == "path_unavailable" {
				reason = fault.Message
			}
			return pickerLookupFailure{msg, reason}
		}
		if entry.IsDir {
			msg.Path, msg.Resolve = entry.Path, false
			return msg
		}
		if len(marks) > 0 && !slices.Contains(marks, entry.Path) {
			marks = append(marks, entry.Path)
		}
		return filepickerscreen.SelectMsg{Target: msg.Target, Path: entry.Path, Paths: marks, Epoch: msg.Epoch, Sequence: msg.Sequence}
	})
}

type pickerPathSearchResultMsg struct {
	target     *filepickerscreen.Screen
	generation uint64
	intent     filepickerscreen.IntentToken
	query      string
	catalog    pathbrowse.Catalog
	changes    uint64 // pathSearchChanges before the names were read
	model      *filetree.Model
	items      []ui.TreeItem
	err        error
}

type pickerSearchProjection struct {
	root       string
	folders    bool
	showHidden bool
}

func (p pickerSearchProjection) rank(result pickerPathSearchResultMsg) pickerPathSearchResultMsg {
	entries := result.catalog.Entries
	if pathbrowse.HostPath(result.catalog.Root) != pathbrowse.HostPath(p.root) {
		// Project catalogs are cached in project-root coordinates. Match only
		// descendants and rank them relative to the picker folder.
		entries = nil
		for _, entry := range result.catalog.Entries {
			if rel, ok := pathbrowse.Descendant(p.root, entry.Path); ok {
				entry.Relative = rel
				entries = append(entries, entry)
			}
		}
	}
	matches := filetree.RankPathEntries(entries, result.query)
	result.model = filetree.NewSearchModel(p.root, filetree.ModelOptions{DirectoriesOnly: p.folders}, matches)
	result.model.SetShowHidden(p.showHidden)
	result.items = filetree.TreeItems(result.model)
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
	projection := pickerSearchProjection{root: root, folders: directoriesOnly, showHidden: includeHidden}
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
			return rankPickerCatalogCmd(msg.Target, generation, msg.Query, msg.Intent(), catalog, state.pathSearchChanges, projection)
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
	changes := state.pathSearchChanges
	state.mu.Unlock()
	files, connected := m.pickerFiles(msg.Target)
	workspaceRoot := m.ws.RootPath()
	if m.remoteFoldersFor(msg.Target) != nil {
		workspaceRoot = ""
	}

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
			}); ok && !directoriesOnly && !clientPathWithinRoot(files.CanonicalClientPath(workspaceRoot), files.CanonicalClientPath(root)) {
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
			query: query, catalog: catalog, changes: changes, err: err,
		}
		if err == nil {
			return projection.rank(result)
		}
		return result
	}
}

// rankPickerCatalogCmd ranks names that are current: a change of the files
// clears the kept catalog.
func rankPickerCatalogCmd(
	target *filepickerscreen.Screen,
	generation uint64,
	query string,
	intent filepickerscreen.IntentToken,
	catalog pathbrowse.Catalog,
	changes uint64,
	projection pickerSearchProjection,
) tea.Cmd {
	return func() tea.Msg {
		return projection.rank(pickerPathSearchResultMsg{
			target: target, generation: generation, intent: intent,
			query: query, catalog: catalog, changes: changes,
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
	if result.err == nil && result.changes == state.pathSearchChanges {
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
		projection := pickerSearchProjection{root: result.target.Current(), folders: result.target.Mode() == filepickerscreen.ModeFolder,
			showHidden: result.target.ShowHidden()}
		return rankPickerCatalogCmd(result.target, result.generation, currentQuery, currentIntent, result.catalog, result.changes, projection)
	}
	if result.target != m.FilePicker || !result.target.IsOpen() {
		return nil
	}
	result.target.ApplyPathSearch(currentQuery, result.model, result.items, result.catalog.Truncated)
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
