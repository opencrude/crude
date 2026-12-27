package viewmodel

import (
	"context"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"crude/workspace/gitrepo"
	"crude/workspace/pathbrowse"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/text/indentation"
	"crude/tui/filetree"
)

// newClientFileTree never constructs a client Git resolver or disk watcher for
// a connected workspace. Sequence state belongs to this exact model lifetime.
func newClientFileTree(m *App) *filetree.Model {
	files, ok := m.ws.(shellport.ClientFiles)
	if !ok {
		model := filetree.NewPlaceholderFileTreeModel(m.ws.RootPath())
		model.SetShowHidden(m.tree.showHidden())
		return model
	}
	var model *filetree.Model
	var mu sync.Mutex
	sequences := make(map[string]uint64)
	generation := m.workspaces.switchGen.Load()
	model = filetree.NewRemoteModel(m.ws.RootPath(), nil)
	model.SetShowHidden(m.tree.showHidden())
	model.SetDirectoryLoader(func(parent context.Context, path string) tea.Cmd {
		mu.Lock()
		sequences[path]++
		sequence := sequences[path]
		mu.Unlock()
		answer := func(entries []filetree.DirectoryEntry, err error) tea.Msg {
			return clientTreeDirectoryMsg{generation: generation, latest: func() uint64 { mu.Lock(); defer mu.Unlock(); return sequences[path] }, result: filetree.RemoteDirectoryMsg{Model: model, Path: path, Generation: sequence, Entries: entries, Err: err}}
		}
		read := m.clientIOCommand(parent, func(ctx context.Context) tea.Msg {
			ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			entries, err := files.BrowseDirectory(ctx, path)
			converted := make([]filetree.DirectoryEntry, len(entries))
			for i, e := range entries {
				converted[i] = filetree.DirectoryEntry{Name: e.Name, Path: e.Path, IsDir: e.IsDir, IsSymlink: e.IsSymlink, ModTime: e.ModTime}
			}
			return answer(converted, err)
		})
		return func() tea.Msg {
			if msg := read(); msg != nil {
				return msg
			}
			return answer(nil, context.Canceled) // the reader waits for an end
		}
	})
	return model
}

// A tree toggle is this client's remembered choice. Only a changed preference
// replaces it; unrelated settings publications leave the user's view alone.
func (m *App) applyTreeHiddenSetting() tea.Cmd {
	if m == nil || m.ws == nil {
		return nil
	}
	show := m.ws.LoadAppSettings().UI.ShowHiddenFilesOrDefault()
	if show == m.tree.hiddenSetting {
		return nil
	}
	m.tree.hiddenSetting = show
	m.tree.hiddenChoice = nil
	if m.tree.screen == nil {
		return nil
	}
	return m.tree.screen.SetShowHidden(show)
}

type clientTreeDirectoryMsg struct {
	generation uint64
	latest     func() uint64
	result     filetree.RemoteDirectoryMsg
}

func (m *App) applyClientTreeDirectory(msg clientTreeDirectoryMsg) tea.Cmd {
	if m.asyncIOStopped.Load() || msg.generation != m.workspaces.switchGen.Load() || m.Tree == nil || m.Tree.Model != msg.result.Model {
		return nil
	}
	if msg.latest != nil {
		msg.result.Model.InstallRemoteDirectory(msg.result, msg.latest())
	}
	return m.settleTreeRead(msg.result)
}

// The header, panel and connected tree share the same core-owned status read.
// Collapse both index/worktree entries using the established tree precedence.
func (m *App) projectTreeGitSnapshot(snapshot gitrepo.Snapshot) {
	if _, connected := m.ws.(shellport.ClientFiles); !connected || m.Tree == nil || m.Tree.Model == nil {
		return
	}
	statuses := make(map[string]filetree.GitStatus, len(snapshot.Changes))
	for _, change := range snapshot.Changes {
		path := change.AbsolutePath
		if path == "" {
			path = filepath.Join(snapshot.RepositoryRoot, filepath.FromSlash(change.Path))
		}
		status := filetree.GitStatusFromCode(change.Code)
		statuses[filepath.Clean(path)] = filetree.DominantGitStatus(statuses[filepath.Clean(path)], status)
	}
	m.Tree.Model.SetRemoteGitStatuses(statuses)
	if m.tree.screen != nil {
		m.tree.screen.RefreshStatus()
	}
}

func (m *App) beginClientFileTreeLoad() tea.Cmd {
	if _, ok := m.ws.(shellport.ClientFiles); !ok || m.Tree == nil || m.Tree.Model == nil {
		return nil
	}
	return m.Tree.Model.RequestRemoteDirectory(m.ws.RootPath())
}

// applyCoreFileChanges refreshes metadata using the core read port. The feed
// never authorizes disk reads, tree watchers or local Git subprocesses.
func (m *App) applyCoreFileChanges(changes []coreprotocol.FileChange) tea.Cmd {
	now := time.Now()
	diagnosticsChanged := false
	for _, change := range changes {
		if ids := change.RetiredDiagnosticIDs; ids != [2]string{} {
			fact := m.lsp.facts[change.Path]
			// A diagnostic reply may already be in flight when the
			// matching source event arrives. Retire only the named IDs.
			if fact.ID == "" || slices.Contains(ids[:], fact.ID) {
				if m.lsp.retired == nil {
					m.lsp.retired = make(map[string][2]string)
				}
				m.lsp.retired[change.Path] = ids
				m.projectTreeDiagnostic(change.Path, fact)
				diagnosticsChanged = true
			}
		}
		if change.Resync || gitrepo.IsTopologyPath(filepath.Base(change.Path)) {
			m.requestGitRepositoryRefresh(now)
		}
		if change.Resync && m.showingGitAllChanges() {
			m.git.queueAllChanges(true)
		}
		m.git.expireRepositoryState(change.Path)
	}
	if diagnosticsChanged {
		m.syncProblemsPanel()
	}
	for _, change := range changes {
		if change.Resync || indentation.ProjectFile(change.Path) {
			m.editor.invalidateConfiguration()
			break
		}
	}
	if len(changes) != 0 {
		// Working-tree bytes matter just as much as .git metadata. A save can
		// change M/U/D markers without touching the index or branch files.
		m.requestGitSnapshot(now)
	}
	if _, ok := m.ws.(shellport.ClientFiles); !ok || m.Tree == nil || m.Tree.Model == nil {
		return nil
	}
	paths := make(map[string]bool)
	for _, change := range changes {
		if change.Resync {
			return tea.Batch(m.refreshTreeSearch(changes), m.treeReader().want(nil, now))
		}
		if change.Path != "" {
			paths[filepath.Dir(change.Path)] = true
		}
	}
	return tea.Batch(m.refreshTreeSearch(changes), m.treeReader().want(paths, now))
}

func clientDirectoryListing(path string, entries []coreprotocol.ClientDirectoryEntry) pathbrowse.DirectoryListing {
	listing := pathbrowse.DirectoryListing{Path: path, Entries: make([]pathbrowse.DirectoryEntry, len(entries))}
	for i, e := range entries {
		listing.Entries[i] = pathbrowse.DirectoryEntry{Name: e.Name, Path: e.Path, IsDir: e.IsDir, ModTime: e.ModTime, Size: e.Size}
	}
	return listing
}
