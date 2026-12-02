package viewmodel

import (
	"context"
	"errors"
	"path/filepath"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/ui"
	"crude/workspace"
)

type gitRepositoriesMsg struct {
	owner, sequence uint64
	roots           []string
	err             error
}

type gitRepositorySelectedMsg struct {
	owner, sequence uint64
	root            string
	service         shellport.GitService
	snapshot        workspace.GitSnapshot
	err             error
	manual          bool
}

func (m *App) gitPanelService() shellport.GitService {
	if m.gitRepositoryService != nil {
		return m.gitRepositoryService
	}
	return m.ws.Git()
}

func (m *App) gitPanelOwnsChanges(changes []workspace.GitChange) bool {
	root := m.gitPanel.Snapshot().RepositoryRoot
	for _, change := range changes {
		path := filepath.FromSlash(change.Path)
		if root == "" || !filepath.IsLocal(path) || change.AbsolutePath != filepath.Join(root, path) || path == "." {
			if m.Feedback != nil {
				m.Feedback.NotifyError("Select the repository for this change and try again.")
			}
			return false
		}
	}
	return true
}

func (m *App) openGitRepositories() tea.Cmd {
	port, ok := m.ws.(shellport.GitRepositories)
	if !ok || m.gitPanel == nil {
		return nil
	}
	m.gitRepositoryGen++
	owner, sequence := m.workspaceSwitchGen.Load(), m.gitRepositoryGen
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, defaultSourceControlTimeout)
		defer cancel()
		roots, err := port.Repositories(ctx)
		return gitRepositoriesMsg{owner, sequence, roots, err}
	})
}

func (m *App) applyGitRepositories(msg gitRepositoriesMsg) {
	if msg.owner != m.workspaceSwitchGen.Load() || msg.sequence != m.gitRepositoryGen || m.gitPanel == nil {
		return
	}
	if msg.err != nil {
		m.gitPanel.SetError(msg.err)
		return
	}
	menu := m.gitRepositoriesMenu(msg)
	m.openContextMenuState(tea.Mouse{X: max(0, m.width/2-18), Y: max(m.shellTopRow(), m.height/2)}, menu)
	m.trackGitRepositoryInventory(menu, msg)
}

func (m *App) gitRepositoriesMenu(msg gitRepositoriesMsg) *ui.ContextMenuState {
	items := make([]ui.ContextMenuItem, 0, len(msg.roots)+1)
	for _, root := range msg.roots {
		label, err := filepath.Rel(m.ws.RootPath(), root)
		if err != nil || !filepath.IsLocal(label) {
			label = root
		}
		detail := ""
		if root == m.gitPanel.Snapshot().RepositoryRoot {
			detail = "Current repository"
		}
		items = append(items, ui.ContextMenuItem{Label: label, Detail: detail, Action: func() {
			m.runDetachedAsyncCmd(m.selectGitRepository(root))
		}})
	}
	if len(items) == 0 {
		items = append(items, ui.ContextMenuItem{Label: "No Git repositories found", Disabled: true})
	}
	items = append(items, ui.ContextMenuItem{Label: "Open repository path…", Action: func() {
		m.openGitRepositoryPath()
	}})
	items = append(items, m.gitRefMenuItems()...)
	items = append(items, m.gitWorktreeMenuItems()...)
	if len(msg.roots) > 1 {
		items = append(items, ui.ContextMenuItem{Label: "Fetch all repositories…", Action: func() { m.confirmGitFetchAll(msg) }})
		items = append(items, m.gitGroupMenuItems(msg)...)
	}
	if root := m.gitPanel.Snapshot().RepositoryRoot; root != "" {
		items = append(items, m.gitCommitWorkflowMenuItems(msg.owner, root)...)
		var selected []workspace.GitChange
		if change, ok := m.gitPanel.SelectedChange(); ok {
			selected = append(selected, change)
		}
		items = append(items, m.gitChangelistItems(selected)...)
		if _, ok := m.ws.(shellport.GitShelf); ok {
			items = append(items,
				ui.ContextMenuItem{Label: "Shelve changes…", Action: func() {
					if m.gitPushCurrent(msg.owner, root) {
						m.chooseGitShelfFiles()
					}
				}},
				ui.ContextMenuItem{Label: "Shelves…", Action: func() {
					if m.gitPushCurrent(msg.owner, root) {
						m.openGitShelves()
					}
				}},
			)
		}
		items = append(items, ui.ContextMenuItem{Label: "Manage remotes…", Action: func() {
			m.runDetachedAsyncCmd(m.openGitSyncRemotes("Manage"))
		}})
		items = append(items, ui.ContextMenuItem{Label: "Open Git console", Detail: root, Action: func() {
			if msg.sequence == m.gitRepositoryGen && m.gitPushCurrent(msg.owner, root) {
				m.runDetachedAsyncCmd(m.openGitConsole(root))
			}
		}})
	}
	items = append(items, ui.ContextMenuItem{Label: "Cancel"})
	return &ui.ContextMenuState{
		Title: "Git repositories", Sections: []ui.ContextMenuSection{{Items: items}},
	}
}

func (m *App) openGitRepositoryPath() {
	owner := m.workspaceSwitchGen.Load()
	m.openTextPrompt(ui.TextPromptGeneric, "Open repository", "Enter a path relative to the workspace.", "", func(value string) error {
		if owner != m.workspaceSwitchGen.Load() {
			return errors.New("the workspace changed. Open the repository again")
		}
		path := filepath.FromSlash(value)
		if !filepath.IsLocal(path) {
			return errors.New("enter a path inside the workspace")
		}
		if cmd := m.selectGitWorktree(filepath.Join(m.ws.RootPath(), path), true); cmd != nil {
			m.runDetachedAsyncCmd(cmd)
			return nil
		}
		return errors.New("cannot open a repository now. Wait for the current Git action and try again")
	})
}

func (m *App) syncGitChangelistFilter() {
	if m.gitPanel != nil {
		m.gitPanel.SetChangeFilter(m.filterGitChangelist)
	}
}

func (m *App) openGitConsole(root string) tea.Cmd {
	port, ok := m.ws.(shellport.GitRepositories)
	if !ok {
		return nil
	}
	return m.openTerminalAt(root, "Git: "+filepath.Base(root), func(ctx context.Context) error {
		ctx, cancel := context.WithTimeout(ctx, defaultSourceControlTimeout)
		defer cancel()
		service, err := port.ResolveGitRepository(root)
		if err != nil {
			return err
		}
		if service == nil {
			return workspace.ErrGitReviewStale
		}
		snapshot, err := service.Snapshot(ctx)
		if err != nil {
			return err
		}
		if snapshot.RepositoryRoot != root {
			return workspace.ErrGitReviewStale
		}
		return ctx.Err()
	})
}

func (m *App) selectGitRepository(root string) tea.Cmd {
	return m.selectGitWorktree(root, false)
}

func (m *App) selectGitWorktree(root string, manual bool) tea.Cmd {
	port, ok := m.ws.(shellport.GitRepositories)
	if !ok || m.gitPanel == nil || m.gitReadsInFlight != 0 || m.gitPanel.RemoteBusy() != "" {
		return nil
	}
	if _, ok := m.ws.(shellport.GitRepositorySafety); !ok {
		return nil
	}
	m.ws.EnsureGit()
	m.gitRepositoryGen++
	owner, sequence := m.workspaceSwitchGen.Load(), m.gitRepositoryGen
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, defaultSourceControlTimeout)
		defer cancel()
		msg := gitRepositorySelectedMsg{owner: owner, sequence: sequence, root: root, manual: manual}
		msg.service, msg.err = port.ResolveGitRepository(root)
		if msg.service == nil && msg.err == nil {
			msg.err = errors.New("Git repository is unavailable")
		}
		if msg.err == nil {
			msg.snapshot, msg.err = msg.service.Snapshot(ctx)
			if msg.err == nil && !manual && msg.snapshot.RepositoryRoot != "" && msg.snapshot.RepositoryRoot != root {
				msg.err = errors.New("this repository moved. Refresh the list and try again")
			}
		}
		return msg
	})
}

func (m *App) applyGitRepositorySelection(msg gitRepositorySelectedMsg) tea.Cmd {
	if msg.owner != m.workspaceSwitchGen.Load() || msg.sequence != m.gitRepositoryGen || m.gitPanel == nil {
		return nil
	}
	if m.gitReadsInFlight != 0 || m.gitPanel.RemoteBusy() != "" {
		m.notifyGitRepositoryBusy()
		return nil
	}
	if msg.err != nil {
		m.gitPanel.SetError(msg.err)
		return nil
	}
	if msg.snapshot.RepositoryRoot == "" {
		m.gitPanel.SetError(errors.New("no worktree found at this path"))
		return nil
	}
	msg.root = msg.snapshot.RepositoryRoot
	if m.gitPanel.Writing() || m.GitDiscardPending != nil || m.gitMerge != nil || (m.overlayHost != nil && m.overlayHost.IsOpen(gitMessageEditorOverlay)) {
		m.notifyGitRepositoryBusy()
		return nil
	}
	if msg.root != m.gitPanel.Snapshot().RepositoryRoot {
		if m.gitPanel.Message() != "" {
			m.gitPanel.SetError(errors.New("commit message is not empty. Save or clear it before switching repositories"))
			return nil
		}
		m.gitPanel.SetPrepared(nil)
		m.gitPanel.SetRemoteError("")
	}
	m.cancelGitChangesPreparation()
	m.cancelGitLogPreview()
	m.gitRepository, m.gitRepositoryService = msg.root, msg.service
	if msg.manual {
		m.gitRepositorySidebar.manualRoot = msg.root
	}
	m.presentGitSnapshot(msg.snapshot)
	m.projectGitRepositorySidebar()
	m.syncGitReviewWriteAccess()
	return m.prepareGitChangesIfVisible()
}

func (m *App) notifyGitRepositoryBusy() {
	if m.Feedback != nil {
		m.Feedback.NotifyError("Wait for the current Git action and try again.")
	}
}
