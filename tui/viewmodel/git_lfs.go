package viewmodel

import (
	"context"
	"path/filepath"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/ui"
)

func (m *App) gitLargeFiles(operation string, paths ...string) tea.Cmd {
	label := "Set up Git LFS"
	switch operation {
	case "pull":
		return m.runGitRemote("Downloading large files", "Downloaded large files", func(ctx context.Context, git shellport.GitService) (gitrepo.SyncResult, error) {
			return gitrepo.SyncResult{}, git.LFS(ctx, operation)
		})
	case "track":
		label = "Added Git LFS tracking"
	}
	return m.sourceControlMutation(label, nil, func(ctx context.Context, git shellport.GitService) error {
		return git.LFS(ctx, operation, paths...)
	})
}

// LFS attributes are host data. Offer the action only after a read for this
// exact mounted menu; a late reply cannot change another file's menu.
type gitLFSMenuMsg struct {
	menu       *ui.ContextMenuState
	generation uint64
	path, root string
	tracked    bool
	err        error
}

func (m *App) readLFSMenu(menu *ui.ContextMenuState, path string) tea.Cmd {
	reader, ok := m.ws.(shellport.GitFileRepository)
	if !ok || m.git.panel == nil {
		return nil
	}
	hasGit := false
	for _, s := range menu.Sections {
		if s.SectionLabel == "Git" {
			hasGit = true
			break
		}
	}
	if !hasGit {
		return nil
	}
	m.ws.EnsureGit()
	msg := gitLFSMenuMsg{menu: menu, path: path, generation: m.workspaces.switchGen.Load()}
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, defaultSourceControlTimeout)
		defer cancel()
		msg.root, msg.tracked, msg.err = reader.FileLFS(ctx, path)
		return msg
	})
}

func (m *App) applyLFSMenu(msg gitLFSMenuMsg) {
	if msg.err != nil || msg.tracked || msg.menu == nil || msg.menu != m.LastContextMenu || !m.gitPushCurrent(msg.generation, msg.root) {
		return
	}
	scope, ok := gitPathScope(msg.root, msg.path)
	if !ok || scope == "" {
		return
	}
	fw := m.overlayHost.Window(ui.OverlayContextMenu)
	if fw == nil {
		return
	}
	menu := msg.menu
	for i, section := range menu.Sections {
		if section.SectionLabel != "Git" {
			continue
		}
		if frame, ok := fw.Content.(*ui.ComponentWidget); ok {
			ui.SyncContextMenuCursor(frame, menu)
		}
		si, ii, selected := menu.FlatItemAt(menu.Cursor)
		menu.Sections[i].Items = append(section.Items, ui.ContextMenuItem{Label: "Track file with Git LFS", Action: func() { m.runDetachedAsyncCmd(m.requestLFSTrack(msg.generation, msg.root, scope)) }})
		menu.Build()
		if selected {
			for n := range menu.FlatItems {
				a, b, _ := menu.FlatItemAt(n)
				if a == si && b == ii {
					menu.Cursor = n
					break
				}
			}
		}
		menu.Touch = m.touchViewer()
		fw.SetContent(ui.BuildContextMenuFrame(m.Theme, menu))
		w, h := m.contextMenuSize(ui.ContextMenuPopupWidth(menu), ui.ContextMenuPopupHeight(menu))
		x, y := fw.Position()
		fw.SetSize(w, h)
		fw.SetPosition(m.clampShellPopupPosition(x, y, w, h))
		m.forceFrame()
		return
	}
}

func (m *App) requestLFSTrack(generation uint64, root, path string) tea.Cmd {
	if !m.gitPushCurrent(generation, root) {
		return nil
	}
	apply := func() tea.Cmd {
		if !m.gitPushCurrent(generation, root) {
			return nil
		}
		return m.explorerGitAction(filepath.Join(root, filepath.FromSlash(path)), false, root, nil, func() { m.startSourceControlMutation(m.gitLargeFiles("track", path)) })
	}
	if m.ws.AppDefaults().UI.SkipLFSTrackConfirmation {
		return apply()
	}
	return m.openPreferencePrompt(&preferencePrompt{preference: "skip_lfs_track_confirmation", approve: apply}, "Track file with Git LFS", "Track "+path+" with Git LFS?", "Git LFS changes .gitattributes. Stage and commit that file with the selected file. Existing commits do not change.", "Track file")
}
