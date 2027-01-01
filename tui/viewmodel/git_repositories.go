package viewmodel

import (
	"context"
	"errors"
	"path/filepath"
	"strconv"
	"strings"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/screens/gitpanel"
	"crude/tui/ui"
)

type gitRepositoriesMsg struct {
	owner, sequence uint64
	roots           []string
}

type gitRepositorySelectedMsg struct {
	owner, sequence uint64
	root            string
	service         shellport.GitService
	snapshot        gitrepo.Snapshot
	err             error
	manual          bool
	// mode is the tab shown after the switch; empty keeps the current tab.
	mode         gitpanel.Mode
	changeKey    string
	editorAction *editorGitResolvedMsg
}

func (m *App) gitPanelService() shellport.GitService {
	if m.git.repositoryService != nil {
		return m.git.repositoryService
	}
	return m.ws.Git()
}

func (m *App) gitPanelOwnsChanges(changes []gitrepo.Change) bool {
	root := m.git.panel.Snapshot().RepositoryRoot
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
	roots := make([]string, 0, len(m.git.repositoryCatalog.rows))
	for _, row := range m.git.repositoryCatalog.rows {
		roots = append(roots, row.Root)
	}
	return m.gitActionsMenu(gitRepositoriesMsg{owner: m.workspaces.switchGen.Load(), sequence: m.git.repositoryGen, roots: roots})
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
	list := m.git.panel.RepositoryRows()
	rows := list.ActionRows(root)
	var menu *ui.ContextMenuState
	if len(rows) > 1 {
		var paths, names []string
		for _, r := range rows {
			paths = append(paths, r.ID)
			names = append(names, filepath.Base(r.ID))
		}
		count := strconv.Itoa(len(rows)) + " repositories"
		msg := gitRepositoriesMsg{owner: m.workspaces.switchGen.Load(), sequence: m.git.repositoryGen, roots: paths}
		menu = &ui.ContextMenuState{Title: count, Sections: []ui.ContextMenuSection{
			{Items: append([]ui.ContextMenuItem{{Label: "Fetch " + count + "…", Mark: m.menuMark(ui.RefreshIcon), Action: func() { m.confirmGitFetchAll(msg) }}}, m.gitCheckedRepositoryItems(msg)...)},
			{Items: []ui.ContextMenuItem{
				{Label: "Copy paths", Mark: m.menuMark(ui.CopyIcon), Action: func() { m.copyToClipboard(strings.Join(paths, "\n")) }},
				{Label: "Copy names", Mark: m.menuMark(ui.CopyIcon), Action: func() { m.copyToClipboard(strings.Join(names, "\n")) }},
			}},
		}}
	} else {
		menu = m.singleRepositoryMenu(root)
	}
	if menu != nil && len(rows) > 0 {
		menu.Sections = append(menu.Sections, m.selectionSection(list.SelectionItems(root)))
	}
	return menu
}
func (m *App) singleRepositoryMenu(root string) *ui.ContextMenuState {
	if root == "" || root == m.git.panel.Snapshot().RepositoryRoot {
		return m.repositoryActionMenu()
	}
	owner := m.workspaces.switchGen.Load()
	valid := func() bool { return owner == m.workspaces.switchGen.Load() && m.git.panel != nil }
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
	items := []ui.ContextMenuItem{{Label: "Reveal in tree", Mark: m.menuMark(ui.FolderIcon), Action: func() {
		if valid() && m.Win != nil {
			m.runDetachedAsyncCmd(m.beginUserTreeReveal(root, m.paneOwner(0, m.Win.ActiveGroup())))
		}
	}}}
	if !m.workspaceRootMatches(root) {
		items = append(items, ui.ContextMenuItem{Label: "Open as workspace", Mark: m.menuMark(ui.WorkspaceIcon), Action: func() {
			if valid() {
				m.runDetachedAsyncCmd(m.requestWorkspaceOpen(root, ""))
			}
		}})
	}
	items = append(items, m.placeItems(root, true)...)
	items = append(items,
		ui.ContextMenuItem{Label: "Open Git console", Action: func() {
			if valid() {
				m.runDetachedAsyncCmd(m.openGitConsole(root))
			}
		}},
	)
	return items
}

func (m *App) gitActionsMenu(msg gitRepositoriesMsg) *ui.ContextMenuState {
	var items, groups []ui.ContextMenuItem
	root := m.git.panel.Snapshot().RepositoryRoot
	group := func(label string, actions []ui.ContextMenuItem) {
		if len(actions) > 0 {
			groups = append(groups, ui.MenuGroup(label, actions...))
		}
	}
	setup := m.gitSetupMenuItems(msg)
	if root == "" {
		items = append(items, setup...)
	} else {
		group("Repository setup", setup)
	}
	group("Repository list", m.gitRepositoryMappingItems(root))
	if refs := m.gitRefMenuItems(); len(refs) > 0 {
		items = append(items, refs[0]) // Manage branches is a frequent repository action.
		group("Revisions, tags and stashes", refs[1:])
	}
	group("Worktrees and patches", m.gitWorktreeMenuItems())
	if target, ok := m.gitRefTargetNow(); ok {
		items = append(items, m.withMenuIcon(ui.HistoryIcon, ui.ContextMenuItem{Label: "What Git did…", Detail: "Undo or redo", Action: func() { m.runDetachedAsyncCmd(m.openGitRecovery(target, false, false)) }}))
		items = append(items, ui.ContextMenuItem{Label: "Resume regression search…", Action: func() { m.runDetachedAsyncCmd(m.resumeGitSearch(target)) }})
		items = append(items, ui.ContextMenuItem{Label: "Update submodules…", Action: func() { m.runDetachedAsyncCmd(m.reviewSubmodules(target, false)) }})
	}
	if len(msg.roots) > 1 {
		group("Multiple repositories", append([]ui.ContextMenuItem{
			{Label: "Fetch all repositories…", Action: func() { m.confirmGitFetchAll(msg) }},
		}, m.gitGroupMenuItems(msg)...))
	}
	if root != "" {
		group("Incoming and outgoing commits", m.gitTrackingLogItems(msg))
		group("Commit options", m.gitCommitWorkflowMenuItems(msg.owner, root))
		var selected []gitrepo.Change
		var changes []ui.ContextMenuItem
		if change, ok := m.git.panel.SelectedChange(); ok {
			selected = append(selected, change)
			if item, ok := m.gitIgnoreItem(change); ok {
				changes = append(changes, item)
			}
		}
		changes = append(changes, m.gitChangelistItems(selected)...)
		if _, ok := m.ws.(shellport.GitShelf); ok {
			changes = append(changes,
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
		group("Changes and shelves", changes)
		items = append(items, ui.ContextMenuItem{Label: "Push to…", Mark: m.menuMark(ui.PushIcon), Action: func() {
			if m.gitPushCurrent(msg.owner, root) {
				m.runDetachedAsyncCmd(m.openGitSyncRemotes("Push"))
			}
		}}, ui.ContextMenuItem{Label: "Pull from…", Mark: m.menuMark(ui.PullIcon), Action: func() {
			if m.gitPushCurrent(msg.owner, root) {
				m.runDetachedAsyncCmd(m.openGitSyncRemotes("Pull"))
			}
		}})
		remotes := []ui.ContextMenuItem{{Label: "Manage remotes…", Action: func() {
			if m.gitPushCurrent(msg.owner, root) {
				m.runDetachedAsyncCmd(m.openGitSyncRemotes("Manage"))
			}
		}}}
		valid := func() bool { return msg.sequence == m.git.repositoryGen && m.gitPushCurrent(msg.owner, root) }
		if service, ok := m.gitPanelService().(shellport.GitFullHistory); ok && m.git.panel.Snapshot().Shallow {
			remotes = append(remotes, ui.ContextMenuItem{Label: "Fetch full history", Action: func() {
				if valid() && m.git.panel.Snapshot().Shallow {
					m.runDetachedAsyncCmd(m.runGitRemote("Fetch full history", "Fetched full history", func(ctx context.Context, _ shellport.GitService) (gitrepo.SyncResult, error) {
						return gitrepo.SyncResult{}, service.FetchFullHistory(ctx)
					}))
				}
			}})
		}
		group("Remote settings", remotes)
		items = append(items, m.gitRepositoryLocationItems(root, valid)...)
	}
	name := m.gitGroupRootLabel(root)
	if m.workspaceRootMatches(root) {
		name = filepath.Base(root)
	}
	sections := []ui.ContextMenuSection{{SectionLabel: name, Items: items}}
	if len(groups) > 0 {
		sections = append(sections, ui.ContextMenuSection{Items: groups})
	}
	return &ui.ContextMenuState{Title: "Repository actions", SearchPlaceholder: "Find a Git action", Sections: sections}
}

func (m *App) openGitRepositoryPath() {
	owner := m.workspaces.switchGen.Load()
	m.openActionPrompt(ui.TextPromptGeneric, "Open", "Open repository", "Enter a path relative to the workspace.", "", func(value string) error {
		if owner != m.workspaces.switchGen.Load() {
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
	root := m.git.panel.RepositoryAt(mouse.Y - rect.Y)
	if root == "" {
		return nil
	}
	return m.gitRepositoryRowMenu(root)
}

func (m *App) syncGitChangelistFilter() {
	if m.git.panel != nil {
		m.git.panel.SetChangeFilter(m.filterGitChangelist)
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
			return gitrepo.ErrReviewStale
		}
		snapshot, err := service.Snapshot(ctx)
		if err != nil {
			return err
		}
		if snapshot.RepositoryRoot != root {
			return gitrepo.ErrReviewStale
		}
		return ctx.Err()
	})
}

func (m *App) selectGitWorktree(root string, manual bool) tea.Cmd {
	return m.selectGitWorktreeIn(root, manual, "")
}

func (m *App) selectGitWorktreeIn(root string, manual bool, mode gitpanel.Mode) tea.Cmd {
	return m.selectGitWorktreeTarget(root, manual, mode, "")
}

func (m *App) selectGitWorktreeTarget(root string, manual bool, mode gitpanel.Mode, changeKey string) tea.Cmd {
	port, ok := m.ws.(shellport.GitRepositories)
	if !ok || m.git.panel == nil || m.git.readsInFlight != 0 || m.git.panel.RemoteBusy() != "" {
		return nil
	}
	if _, ok := m.ws.(shellport.GitRepositorySafety); !ok {
		return nil
	}
	m.ws.EnsureGit()
	m.git.repositoryGen++
	owner, sequence := m.workspaces.switchGen.Load(), m.git.repositoryGen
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
	if msg.editorAction != nil && !m.editorGitCurrent(*msg.editorAction) {
		return nil
	}
	if msg.owner != m.workspaces.switchGen.Load() || msg.sequence != m.git.repositoryGen || m.git.panel == nil || msg.changeKey != "" && !m.showingGitAllChanges() {
		return nil
	}
	if m.git.readsInFlight != 0 || m.git.panel.RemoteBusy() != "" {
		m.notifyGitRepositoryBusy()
		return nil
	}
	if msg.err != nil {
		m.git.panel.SetErrorText(gitReason(msg.err))
		return nil
	}
	if msg.snapshot.RepositoryRoot == "" {
		m.git.panel.SetErrorText("This folder is not in a Git repository.")
		return nil
	}
	msg.root = msg.snapshot.RepositoryRoot
	if m.git.panel.Writing() || m.git.discardPending != nil || m.git.merge != nil || (m.overlayHost != nil && m.overlayHost.IsOpen(gitMessageEditorOverlay)) {
		m.notifyGitRepositoryBusy()
		return nil
	}
	if msg.root != m.git.panel.Snapshot().RepositoryRoot {
		m.git.panel.EndAmend() // the commit belongs to the other repository
		if m.git.panel.Message() != "" {
			m.git.panel.SetErrorText("Save or clear the commit message before you switch repositories.")
			return nil
		}
		m.git.panel.SetPrepared(nil)
		m.git.panel.SetRemoteError("")
	}
	m.git.cancelChangesPreparation()
	m.git.repository, m.git.repositoryService = msg.root, msg.service
	if msg.manual {
		m.git.repositoryCatalog.manualRoot = msg.root
	}
	m.presentGitSnapshot(msg.snapshot)
	m.projectGitRepositoryCatalog()
	m.git.syncReviewWriteAccess()
	if msg.editorAction != nil {
		return m.runEditorGitAction(*msg.editorAction)
	}
	if msg.changeKey != "" {
		return m.revealGitRepositoryChange(msg.changeKey)
	}
	if msg.mode == gitpanel.ModeChanges {
		m.git.panel.SetAllRepositoryChanges(false)
	}
	return m.showGitPanelMode(msg.mode)
}

func (m *App) notifyGitRepositoryBusy() {
	if m.Feedback != nil {
		m.Feedback.NotifyError("Wait for the current Git action and try again.")
	}
}
