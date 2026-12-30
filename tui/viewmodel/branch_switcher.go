package viewmodel

import (
	"slices"
	"strconv"

	tea "charm.land/bubbletea/v2"

	"crude/workspace/gitrepo"

	"crude/core/shellport"
	"crude/tui/screens/gitpanel"
	"crude/tui/screens/shellheader"
	"crude/tui/ui"
)

// openBranchSwitcher opens the header's branch menu: what people do with the
// branch every day, then the branches that they used last, all others, and the
// repositories. A row switches at once, and its submenu has the rest.
// Left-click on the header Git segment lands here; right-click keeps the
// shell region menu (dispatchMouseRightClick).
func (m *App) openBranchSwitcher() tea.Cmd {
	if m.git.panel == nil {
		return nil
	}
	snapshot := m.git.panel.Snapshot()
	repositories := m.gitRepositorySwitchItems()
	if len(snapshot.Branches)+len(repositories) == 0 {
		// Nothing to switch: fall back to the panel instead of a dead menu.
		return m.openGitPanel(gitpanel.ModeChanges)
	}
	title := firstNonempty(snapshot.Branch, "Branches")
	st := &ui.ContextMenuState{Title: ui.BranchIcon.Prefix(m.rootHost.Tokens().NerdFont(), title), SearchPlaceholder: "Find a branch or action"}
	add := func(label string, searchable bool, items []ui.ContextMenuItem) {
		if len(items) > 0 {
			st.Sections = append(st.Sections, ui.ContextMenuSection{SectionLabel: label, Searchable: searchable, Items: items})
		}
	}
	target, refs := m.gitRefTargetNow()
	if snapshot.RepositoryRoot != "" {
		add("", true, m.gitDailyItems(snapshot))
	}
	if refs {
		add("", true, []ui.ContextMenuItem{
			m.withMenuIcon(ui.AddIcon, ui.ContextMenuItem{Label: "New branch…", Action: func() { m.openGitNewBranch(target, snapshot.Head, snapshot.Branch) }}),
			{Label: "Check out tag or revision…", Action: func() { m.promptRevisionCheckout(target) }},
		})
	}
	st.Sections = append(st.Sections, m.branchSections(snapshot.Branches, true, func(branch gitrepo.BranchSummary) ui.ContextMenuItem { return m.branchSwitchRow(snapshot, branch) })...)
	// Like the workspace switcher: the listed repositories switch in place.
	add("Repositories", true, repositories)
	var more []ui.ContextMenuItem
	if refs {
		more = m.gitRestoreBranchItems(target)
	}
	if len(repositories) > 0 {
		st.SearchPlaceholder = "Find a branch, repository or action"
		if item, ok := m.gitCommonBranchesItem(); ok {
			more = append(more, item)
		}
		more = append(more, ui.ContextMenuItem{Label: "All repositories", Detail: "Alt+R", Action: func() {
			m.startSourceControlMutation(m.openGitPanel(gitpanel.ModeRepositories))
		}})
	}
	add("", false, append(more,
		ui.ContextMenuItem{Label: "Review all changes", Action: func() { m.startSourceControlMutation(m.openGitReview("", "")) }},
		ui.ContextMenuItem{Label: "Open Git panel", Detail: "Ctrl+Alt+G", Action: func() { m.startSourceControlMutation(m.openGitPanel(gitpanel.ModeChanges)) }},
	))
	return m.openHeaderPopup(st)
}

// gitDailyItems bring in the work of others, record your own and hand it on.
func (m *App) gitDailyItems(snapshot gitrepo.Snapshot) []ui.ContextMenuItem {
	sync := func(id string) func() {
		return func() {
			if cmd, ok := m.handleGitSyncAction(ui.Action{ID: id}); ok {
				m.runDetachedAsyncCmd(cmd)
			}
		}
	}
	count := func(arrow string, n int) string {
		if n == 0 {
			return ""
		}
		return arrow + strconv.Itoa(n)
	}
	files := ""
	if n := len(gitChangePaths(snapshot.Changes)); n > 0 {
		files = gitCountNoun(n, "file")
	}
	pull := ui.ContextMenuItem{Label: "Pull", Detail: count("↓", snapshot.Behind), Action: sync(gitpanel.ActionPull)}
	if snapshot.Upstream == "" {
		pull.Detail, pull.Disabled = "No upstream", true
	}
	return []ui.ContextMenuItem{
		m.withMenuIcon(ui.PullIcon, pull),
		m.withMenuIcon(ui.FetchIcon, ui.ContextMenuItem{Label: "Fetch", Action: sync(gitpanel.ActionFetch)}),
		m.withMenuIcon(ui.CommitIcon, ui.ContextMenuItem{Label: "Commit…", Detail: files, Action: func() {
			m.runDetachedAsyncCmd(m.openGitPanel(gitpanel.ModeChanges))
			m.focusGitPanelControl(gitpanel.MessageID)
		}}),
		m.withMenuIcon(ui.PushIcon, ui.ContextMenuItem{Label: "Push…", Detail: count("↑", snapshot.Ahead), Action: sync(gitpanel.ActionPush)}),
	}
}

func (m *App) gitCommonBranchesItem() (ui.ContextMenuItem, bool) {
	port, ok := m.ws.(interface {
		shellport.GitRepositories
		shellport.GitBranchCatalog
	})
	if !ok {
		return ui.ContextMenuItem{}, false
	}
	owner, seq := m.workspaces.switchGen.Load(), m.git.repositoryGen
	catalog := m.git.repositoryCatalog.rows
	return ui.ContextMenuItem{Label: "Common branches…", Action: func() {
		if owner != m.workspaces.switchGen.Load() || seq != m.git.repositoryGen {
			return
		}
		m.git.groupGen++
		target := gitGroupTarget{owner: owner, generation: m.git.groupGen, repositoryGen: seq, kind: gitGroupCheckout, port: port}
		rows := make([]gitGroupRow, 0, len(catalog))
		for _, repo := range catalog {
			rows = append(rows, gitGroupRow{root: repo.Root, label: m.gitGroupRootLabel(repo.Root)})
		}
		m.readGitCommonBranches(port, target, rows)
	}}, true
}

// gitRepositorySwitchItems lists the known repositories, the open one first
// and marked current, for the header popup. It is empty for one repository.
func (m *App) gitRepositorySwitchItems() []ui.ContextMenuItem {
	rows := m.git.repositoryCatalog.rows
	if len(rows) < 2 {
		return nil
	}
	owner, current := m.workspaces.switchGen.Load(), m.git.panel.Snapshot().RepositoryRoot
	items := make([]ui.ContextMenuItem, 0, len(rows))
	for _, row := range rows {
		detail := row.Branch
		item := ui.ContextMenuItem{ID: row.Root, Label: m.gitGroupRootLabel(row.Root), Detail: detail, Active: row.Root == current, SearchText: row.Path + " " + row.Branch, Disabled: row.Root == current, Action: func() {
			if owner != m.workspaces.switchGen.Load() {
				return
			}
			if cmd := m.selectGitWorktreeIn(row.Root, false, ""); cmd != nil {
				m.runDetachedAsyncCmd(cmd)
				return
			}
			m.notifyGitRepositoryBusy()
		}}
		if row.Root == current {
			items = append([]ui.ContextMenuItem{item}, items...)
			continue
		}
		items = append(items, item)
	}
	return items
}

// branchSections groups the branches of a menu: with recent, the ones that
// were checked out last first, then the local and the remote ones. Each branch
// is in one group. row makes the item of a branch.
func (m *App) branchSections(branches []gitrepo.BranchSummary, recent bool, row func(gitrepo.BranchSummary) ui.ContextMenuItem) []ui.ContextMenuSection {
	var last, local, remote []gitrepo.BranchSummary
	seen := make(map[string]bool, len(branches))
	for _, branch := range m.git.branchFavorites.order(m.git.panel.Snapshot().RepositoryRoot, branches) {
		if branch.Name == "" || seen[branch.Name] {
			continue
		}
		seen[branch.Name] = true
		switch {
		case recent && branch.Recent > 0:
			last = append(last, branch)
		case branch.Remote:
			remote = append(remote, branch)
		default:
			local = append(local, branch)
		}
	}
	slices.SortFunc(last, func(a, b gitrepo.BranchSummary) int { return a.Recent - b.Recent })
	var sections []ui.ContextMenuSection
	for _, group := range []struct {
		label    string
		branches []gitrepo.BranchSummary
	}{{"Recent", last}, {"Local", local}, {"Remote", remote}} {
		if len(group.branches) == 0 {
			continue
		}
		items := make([]ui.ContextMenuItem, len(group.branches))
		for i, branch := range group.branches {
			items[i] = row(branch)
		}
		sections = append(sections, ui.ContextMenuSection{SectionLabel: group.label, Searchable: true, Items: items})
	}
	return sections
}

// branchRow is a branch in a menu. choose runs only while the menu's
// repository is still open.
func (m *App) branchRow(branch gitrepo.BranchSummary, choose func(gitrepo.BranchSummary)) ui.ContextMenuItem {
	root := m.git.panel.Snapshot().RepositoryRoot
	owner, seq := m.workspaces.switchGen.Load(), m.git.repositoryGen
	icon := ui.BranchIcon
	if m.git.branchFavorites.has(root, branch) {
		icon = ui.StarIcon
	}
	row := m.withMenuIcon(icon, ui.ContextMenuItem{Label: branch.Name, Action: func() {
		if owner == m.workspaces.switchGen.Load() && seq == m.git.repositoryGen && root == m.git.panel.Snapshot().RepositoryRoot {
			choose(branch)
		}
	}})
	if icon == ui.StarIcon {
		row.MarkTone = ui.ColorWarning
	}
	return row
}

// branchSwitchRow switches to a branch, and its submenu has everything else.
// The current branch, in accent ink, has only the submenu.
func (m *App) branchSwitchRow(snapshot gitrepo.Snapshot, branch gitrepo.BranchSummary) ui.ContextMenuItem {
	row := m.branchRow(branch, m.startGitCheckout)
	row.Submenu = &ui.ContextMenuState{Title: branch.Name, Prepare: func(st *ui.ContextMenuState) { st.Sections = m.gitBranchActions(snapshot, branch) }}
	if branch.Current {
		row.Active, row.Action = true, nil
	}
	return row
}

// openHeaderPopup anchors a header identity dropdown under the header: the
// header slot spans the full content width at the frame top, so the menu opens
// at (frameLeft, frameTop+2), directly below the two-row header chrome.
// openContextMenuState clamps the popup inside the shell frame.
func (m *App) openHeaderPopup(st *ui.ContextMenuState) tea.Cmd {
	x, y := m.headerPopupAnchor()
	return m.openContextMenuState(tea.Mouse{X: x, Y: y}, st)
}

func (m *App) headerPopupAnchor() (x, y int) {
	y = 2
	if m.rootHost != nil {
		if rect, ok := m.rootHost.ScreenRect(shellheader.ScreenID); ok && !rect.Empty() {
			x, y = rect.X, rect.Y+rect.H
		}
	}
	return x, y
}
