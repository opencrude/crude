package viewmodel

import (
	"context"
	"errors"
	"path/filepath"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/screens/gitpanel"
	"crude/tui/ui"
	"crude/workspace"
)

type gitRepositoriesMsg struct {
	owner, sequence uint64
	roots           []string
}

type gitRepositorySelectedMsg struct {
	owner, sequence uint64
	root            string
	service         shellport.GitService
	snapshot        workspace.GitSnapshot
	err             error
	manual          bool
	// mode is the tab shown after the switch; empty keeps the current tab.
	mode      gitpanel.Mode
	changeKey string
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

func (m *App) repositoryActionMenu() *ui.ContextMenuState {
	roots := make([]string, 0, len(m.gitRepositoryCatalog.rows))
	for _, row := range m.gitRepositoryCatalog.rows {
		roots = append(roots, row.Root)
	}
	return m.gitActionsMenu(gitRepositoriesMsg{owner: m.workspaceSwitchGen.Load(), sequence: m.gitRepositoryGen, roots: roots})
}

func (m *App) openGitRepositories() tea.Cmd {
	return m.openGitRepositoryActions(m.gitPanel.Snapshot().RepositoryRoot)
}

// openGitRepositoryActions opens the actions for one listed worktree under
// the Repository actions button.
func (m *App) openGitRepositoryActions(root string) tea.Cmd {
	anchor, _ := m.screenRectOf(gitpanel.RepositoryActionsID)
	return m.openMenuFor(anchor, m.gitRepositoryRowMenu(root))
}

// gitRepositoryRowMenu offers the full Git actions for the open repository.
// Another row can only be opened, located or copied: an action never runs
// in a repository the panel does not show.
func (m *App) gitRepositoryRowMenu(root string) *ui.ContextMenuState {
	if root == "" || root == m.gitPanel.Snapshot().RepositoryRoot {
		return m.repositoryActionMenu()
	}
	owner := m.workspaceSwitchGen.Load()
	valid := func() bool { return owner == m.workspaceSwitchGen.Load() && m.gitPanel != nil }
	open := func(mode gitpanel.Mode) func() {
		return func() {
			if valid() {
				m.runDetachedAsyncCmd(m.selectGitRepositoryRow(root, mode))
			}
		}
	}
	items := []ui.ContextMenuItem{
		{Label: "Open", Detail: "Enter", Action: open(gitpanel.ModeChanges)},
		{Label: "Open history", Action: open(gitpanel.ModeHistory)},
		{Label: "Open branches", Action: open(gitpanel.ModeBranches)},
	}
	items = append(items, m.gitRepositoryMappingItems(root)...)
	items = append(items, m.gitRepositoryLocationItems(root, valid)...)
	return ui.QuickMenu(m.gitGroupRootLabel(root), items...)
}

// gitRepositoryLocationItems act on the folder, not on Git: they never
// change which repository the panel shows.
func (m *App) gitRepositoryLocationItems(root string, valid func() bool) []ui.ContextMenuItem {
	items := []ui.ContextMenuItem{{Label: "Reveal in tree", Action: func() {
		if valid() && m.Win != nil {
			m.runDetachedAsyncCmd(m.beginUserTreeReveal(root, m.paneOwner(0, m.Win.ActiveGroup())))
		}
	}}}
	if !m.workspaceRootMatches(root) {
		items = append(items, ui.ContextMenuItem{Label: "Open as workspace", Action: func() {
			if valid() {
				m.runDetachedAsyncCmd(m.requestWorkspaceOpen(root, ""))
			}
		}})
	}
	items = append(items,
		ui.ContextMenuItem{Label: "Copy path", Action: func() { m.copyToClipboard(root) }},
		ui.ContextMenuItem{Label: "Open Git console", Action: func() {
			if valid() {
				m.runDetachedAsyncCmd(m.openGitConsole(root))
			}
		}},
	)
	return items
}

func (m *App) gitActionsMenu(msg gitRepositoriesMsg) *ui.ContextMenuState {
	items := m.gitSetupMenuItems(msg)
	items = append(items, m.gitRepositoryMappingItems(m.gitPanel.Snapshot().RepositoryRoot)...)
	items = append(items, m.gitRefMenuItems()...)
	items = append(items, m.gitWorktreeMenuItems()...)
	if len(msg.roots) > 1 {
		items = append(items, ui.ContextMenuItem{Label: "Fetch all repositories…", Action: func() { m.confirmGitFetchAll(msg) }})
		items = append(items, m.gitGroupMenuItems(msg)...)
	}
	if root := m.gitPanel.Snapshot().RepositoryRoot; root != "" {
		items = append(items, m.gitTrackingLogItems(msg)...)
		items = append(items, m.gitCommitWorkflowMenuItems(msg.owner, root)...)
		var selected []workspace.GitChange
		if change, ok := m.gitPanel.SelectedChange(); ok {
			selected = append(selected, change)
			if item, ok := m.gitIgnoreItem(change); ok {
				items = append(items, item)
			}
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
		items = append(items, ui.ContextMenuItem{Label: "Review push…", Action: func() {
			if m.gitPushCurrent(msg.owner, root) {
				m.runDetachedAsyncCmd(m.openGitSyncRemotes("Push"))
			}
		}}, ui.ContextMenuItem{Label: "Pull with options…", Action: func() {
			if m.gitPushCurrent(msg.owner, root) {
				m.runDetachedAsyncCmd(m.openGitSyncRemotes("Pull"))
			}
		}})
		items = append(items, ui.ContextMenuItem{Label: "Manage remotes…", Action: func() {
			m.runDetachedAsyncCmd(m.openGitSyncRemotes("Manage"))
		}})
		valid := func() bool { return msg.sequence == m.gitRepositoryGen && m.gitPushCurrent(msg.owner, root) }
		if service, ok := m.gitPanelService().(shellport.GitFullHistory); ok && m.gitPanel.Snapshot().Shallow {
			items = append(items, ui.ContextMenuItem{Label: "Fetch Full History", Action: func() {
				if valid() && m.gitPanel.Snapshot().Shallow {
					m.runDetachedAsyncCmd(m.runGitRemote("Fetch full history", "Fetched full history", func(ctx context.Context, _ shellport.GitService) (workspace.GitSyncResult, error) {
						return workspace.GitSyncResult{}, service.FetchFullHistory(ctx)
					}))
				}
			}})
		}
		items = append(items, m.gitRepositoryLocationItems(root, valid)...)
	}
	return &ui.ContextMenuState{Title: "Repository actions", SearchPlaceholder: "Find a Git action", Sections: []ui.ContextMenuSection{{SectionLabel: m.gitPanel.Snapshot().RepositoryRoot, Searchable: true, Items: items}, {Items: []ui.ContextMenuItem{{Label: "Cancel"}}}}}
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

// A context click on another row cannot act on the currently selected worktree.
func (m *App) gitRepositoryMenuAt(mouse tea.Mouse) *ui.ContextMenuState {
	if !m.gitPanelOpen() {
		return nil
	}
	rect, ok := m.screenRectOf(gitpanel.RepositoryListID)
	if !ok || !rect.Contains(mouse.X, mouse.Y) {
		return nil
	}
	root := m.gitPanel.RepositoryAt(mouse.Y - rect.Y)
	if root == "" {
		return nil
	}
	return m.gitRepositoryRowMenu(root)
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
	return m.selectGitWorktreeIn(root, manual, "")
}

func (m *App) selectGitWorktreeIn(root string, manual bool, mode gitpanel.Mode) tea.Cmd {
	return m.selectGitWorktreeTarget(root, manual, mode, "")
}

func (m *App) selectGitWorktreeTarget(root string, manual bool, mode gitpanel.Mode, changeKey string) tea.Cmd {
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
		msg := gitRepositorySelectedMsg{owner: owner, sequence: sequence, root: root, manual: manual, mode: mode, changeKey: changeKey}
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
	if msg.owner != m.workspaceSwitchGen.Load() || msg.sequence != m.gitRepositoryGen || m.gitPanel == nil || msg.changeKey != "" && !m.showingGitAllChanges() {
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
		m.gitRepositoryCatalog.manualRoot = msg.root
	}
	m.presentGitSnapshot(msg.snapshot)
	m.projectGitRepositoryCatalog()
	m.syncGitReviewWriteAccess()
	if msg.changeKey != "" {
		return m.revealGitRepositoryChange(msg.changeKey)
	}
	if msg.mode == gitpanel.ModeChanges {
		m.gitPanel.SetAllRepositoryChanges(false)
	}
	return tea.Batch(m.prepareGitChangesIfVisible(), m.showGitPanelMode(msg.mode))
}

func (m *App) notifyGitRepositoryBusy() {
	if m.Feedback != nil {
		m.Feedback.NotifyError("Wait for the current Git action and try again.")
	}
}
