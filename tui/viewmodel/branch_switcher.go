package viewmodel

import (
	tea "charm.land/bubbletea/v2"

	"crude/workspace/gitrepo"

	"crude/core/shellport"
	"crude/tui/screens/gitdiff"
	"crude/tui/screens/gitpanel"
	"crude/tui/screens/shellheader"
	"crude/tui/ui"
)

// openBranchSwitcher opens the header's branch dropdown: local branches,
// remote-tracking branches, and a fallback into the Git dock panel.
// Left-click on the header Git segment lands here; right-click keeps the
// shell region menu (dispatchMouseRightClick).
func (m *App) openBranchSwitcher() tea.Cmd {
	if m.git.panel == nil {
		return nil
	}
	snapshot := m.git.panel.Snapshot()
	title := firstNonempty(snapshot.Branch, "Branches")
	st := &ui.ContextMenuState{Title: ui.ActionIcon{Nerd: gitdiff.BranchIcon(true)}.Prefix(m.rootHost.Tokens().NerdFont(), title), SearchPlaceholder: "Find a branch"}
	st.Sections = m.branchSections(snapshot.Branches, snapshot.Branch, m.startGitCheckout)
	// Like the workspace switcher: the listed repositories switch in place.
	repositories := m.gitRepositorySwitchItems()
	if len(repositories) > 0 {
		st.SearchPlaceholder = "Find a branch or repository"
		st.Sections = append(st.Sections, ui.ContextMenuSection{SectionLabel: "Repositories", Searchable: true, Items: repositories})
		if port, ok := m.ws.(interface {
			shellport.GitRepositories
			shellport.GitBranchCatalog
		}); ok {
			owner, seq := m.workspaces.switchGen.Load(), m.git.repositoryGen
			catalog := m.git.repositoryCatalog.rows
			st.Sections = append(st.Sections, ui.ContextMenuSection{Items: []ui.ContextMenuItem{{Label: "Common branches…", Action: func() {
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
			}}}})
		}
	}
	st.Sections = append(st.Sections, ui.ContextMenuSection{
		SectionLabel: "Repository",
		Items: []ui.ContextMenuItem{
			{Label: "Refresh", Detail: "Ctrl+R", Action: func() {
				m.startSourceControlMutation(m.refreshSourceControl())
			}},
			{Label: "Open Git panel", Detail: "Ctrl+Alt+G", Action: func() {
				m.startSourceControlMutation(m.openGitPanel(gitpanel.ModeChanges))
			}},
			{Label: "All repositories", Detail: "Alt+R", Action: func() {
				m.startSourceControlMutation(m.openGitPanel(gitpanel.ModeRepositories))
			}},
			{Label: "Review all changes", Action: func() {
				m.startSourceControlMutation(m.openGitReview("", ""))
			}},
		},
	})
	if len(snapshot.Branches)+len(repositories) == 0 {
		// Nothing to switch: fall back to the panel instead of a dead menu.
		return m.openGitPanel(gitpanel.ModeChanges)
	}
	return m.openHeaderPopup(st)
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

// branchSections shares the header picker with read-only revision choices.
// A checkout excludes the current branch; a comparison accepts it.
func (m *App) branchSections(branches []gitrepo.BranchSummary, exclude string, choose func(gitrepo.BranchSummary)) []ui.ContextMenuSection {
	var local, remote []gitrepo.BranchSummary
	for _, branch := range branches {
		if branch.Remote {
			remote = append(remote, branch)
		} else {
			local = append(local, branch)
		}
	}
	var sections []ui.ContextMenuSection
	if len(local) > 0 {
		sections = append(sections, ui.ContextMenuSection{
			SectionLabel: "Local",
			Searchable:   true,
			Items:        m.branchMenuItems(local, exclude, choose),
		})
	}
	if len(remote) > 0 {
		sections = append(sections, ui.ContextMenuSection{
			SectionLabel: "Remote",
			Searchable:   true,
			Items:        m.branchMenuItems(remote, exclude, choose),
		})
	}
	return sections
}

// branchMenuItems renders one branch group, deduplicated and sorted. The
// current branch uses accent ink and is disabled so Enter never
// re-checkouts it.
func (m *App) branchMenuItems(branches []gitrepo.BranchSummary, current string, choose func(gitrepo.BranchSummary)) []ui.ContextMenuItem {
	seen := make(map[string]bool, len(branches))
	root := m.git.panel.Snapshot().RepositoryRoot
	owner, seq := m.workspaces.switchGen.Load(), m.git.repositoryGen
	items := make([]ui.ContextMenuItem, 0, len(branches))
	for _, branch := range m.git.branchFavorites.order(root, branches) {
		if branch.Name == "" || seen[branch.Name] {
			continue
		}
		seen[branch.Name] = true
		name := branch.Name
		disabled := name == current
		items = append(items, ui.ContextMenuItem{
			Label: name, Detail: m.git.branchFavorites.detail(root, branch, ""), Active: disabled, Disabled: disabled,
			Action: func() {
				if owner == m.workspaces.switchGen.Load() && seq == m.git.repositoryGen && root == m.git.panel.Snapshot().RepositoryRoot {
					choose(branch)
				}
			},
		})
	}
	return items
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
