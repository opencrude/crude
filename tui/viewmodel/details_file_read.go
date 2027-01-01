package viewmodel

import (
	"context"
	"os"
	"path/filepath"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/editor"
	"crude/workspace/gitrepo"
)

type detailsFileMsg struct {
	owner            shellport.Workspace
	generation, read uint64
	file             detailsFile
}

// A fresh file or edit invalidates only the readings tied to that source.
// A cursor move reuses the outline. Never export the document for these rows.
func (m *App) readFileDetails() tea.Cmd {
	d := &m.details
	f := &d.file
	t := f.target
	if t.path == "" {
		return nil
	}
	var revision, disk uint64
	var head string
	var git, connected bool
	lsp := m.ws.LSPMgr()
	if t.ed != nil {
		disk = t.ed.DiskGeneration()
	}
	if t.ed != nil && t.kind == "" {
		revision = t.ed.Revision()
		git = m.editorHasGit(t.ed)
		if git && m.git.panel != nil {
			head = m.git.panel.Snapshot().Head
		}
		if lsp != nil {
			ok, status, _ := lsp.Status()
			connected = ok && status == editor.LSPConnected
		}
	}
	if f.requested && f.disk == disk && f.revision == revision && f.head == head && f.git == git && f.connected == connected {
		return nil
	}
	d.cancelRead()
	first := !f.requested
	needStat := first || f.disk != disk || f.changed.IsZero()
	if first && m.Tree != nil && m.Tree.Model != nil {
		if node := m.Tree.Model.NodeByPath(t.path); node != nil && !node.ModTime.IsZero() && !node.IsSymlink {
			f.size, f.changed, needStat = node.Size, node.ModTime, false
		}
	}
	f.disk = disk
	lookup := git && (first || f.head != head || !f.git || f.commit.Hash == "")
	if !git || lookup {
		f.commit = gitrepo.CommitSummary{}
	}
	if first && !connected && t.ed != nil && t.kind == "" && lsp != nil {
		f.symbols = flattenOutline(lsp.DocumentSymbols(t.path))
	}
	if revision != f.revision && !first {
		f.symbols = nil
	}
	f.revision, f.head, f.requested, f.git, f.connected = revision, head, true, git, connected
	if !connected && !needStat && !lookup {
		return nil
	}
	root := m.ws.RootPath()
	msg := detailsFileMsg{owner: m.ws, generation: m.workspaces.switchGen.Load(), read: d.read, file: *f}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	d.cancel = cancel
	return m.clientIOCommand(ctx, func(ctx context.Context) tea.Msg {
		defer cancel()
		if needStat {
			msg.file.size, msg.file.changed = detailsFileStat(ctx, msg.owner, root, t.path)
		}
		if ctx.Err() == nil && lookup {
			msg.file.commit = detailsLastCommit(ctx, msg.owner, t.path)
		}
		if ctx.Err() == nil && connected {
			msg.file.symbols = flattenOutline(lsp.RequestDocumentSymbols(ctx, t.path))
		}
		if ctx.Err() != nil {
			return nil
		}
		return msg
	})
}

func detailsFileStat(ctx context.Context, owner shellport.Workspace, root, path string) (int64, time.Time) {
	if port, ok := owner.(shellport.ClientFiles); ok {
		if !clientPathWithinRoot(root, path) {
			return 0, time.Time{}
		}
		entries, err := port.BrowseDirectory(ctx, filepath.Dir(path))
		if err == nil {
			for _, entry := range entries {
				if entry.Path == path && !entry.IsDir && !entry.IsSymlink {
					return entry.Size, entry.ModTime
				}
			}
		}
	} else if _, remote := owner.(shellport.Replica); !remote {
		if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() {
			return info.Size(), info.ModTime()
		}
	}
	return 0, time.Time{}
}

func detailsLastCommit(ctx context.Context, owner shellport.Workspace, path string) gitrepo.CommitSummary {
	var empty gitrepo.CommitSummary
	resolver, ok := owner.(shellport.GitFileRepository)
	repositories, canBind := owner.(shellport.GitRepositories)
	if !ok || !canBind {
		return empty
	}
	root, scope, err := resolveExplorerGit(ctx, resolver, path)
	if err != nil || scope == "" || ctx.Err() != nil {
		return empty
	}
	service, err := repositories.ResolveGitRepository(root)
	history, ok := service.(shellport.GitHistory)
	if err != nil || !ok {
		return empty
	}
	page, err := history.Log(ctx, gitrepo.LogQuery{Path: scope, FollowFile: true, Limit: 1})
	if err == nil && page.RepositoryRoot == root && len(page.Entries) > 0 {
		return page.Entries[0].CommitSummary
	}
	return empty
}

func (m *App) applyDetailsFile(msg detailsFileMsg) {
	d := &m.details
	if !d.open || d.read != msg.read || msg.owner != m.ws || msg.generation != m.workspaces.switchGen.Load() || msg.file.target != m.currentDetailsFile() {
		return
	}
	d.cancel = nil
	if ed := msg.file.target.ed; ed != nil && (ed.DiskGeneration() != msg.file.disk || msg.file.target.kind == "" && ed.Revision() != msg.file.revision) {
		return
	}
	d.file = msg.file
}
