package viewmodel

import (
	"slices"
	"strings"
	"time"

	"crude/workspace/projectstore"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/rendering"
	"crude/tui/screens/launcher"
	"crude/tui/ui"
)

const (
	sidebarItemWorkspacePrefix = "workspace:"
)

// Both workspace home and the rail consume this one asynchronously loaded
// catalog. Opening a session may unmount home, but cannot discard navigation.
func (m *App) applyWorkspaceListing(msg launcherWorkspacesMsg) {
	m.workspaces.listLoading, m.workspaces.listError = false, ""
	if m.workspaces.listCancel != nil {
		m.workspaces.listCancel()
		m.workspaces.listCancel = nil
	}
	if msg.Err != nil {
		m.workspaces.listError = launcher.LoadErrorText(msg.Err)
	} else {
		m.workspaces.infos = append([]projectstore.Info(nil), msg.Infos...)
		m.refreshWorkspaceSwitcher()
	}
	if m.launcher.screen != nil && msg.Screen == m.launcher.screen {
		m.launcher.screen.FinishLoad(msg.Cwd, msg.Infos, msg.Err)
		m.launcher.screen.SetWorkspaceActivity(m.workspaces.activity.counts)
	}
	if m.activity.view == activityWorkspaces {
		m.refreshActivityList()
	}
}

// workspaceRowsCache is keyed by the immutable catalog slice and presentation
// state. Activity installation invalidates it. The per-frame sidebar bind
// reuses rows instead of formatting every path, badge and tooltip again.
type workspaceRowsCache struct {
	first         *projectstore.Info
	size          int
	root, err     string
	loading, nerd bool
	phone         bool
	minute        int64 // of the times
	items         []ui.ListItem
}

func (m *App) workspaceRootMatches(path string) bool {
	current := m.ws.RootPath()
	if _, connected := m.ws.(shellport.Connection); connected {
		// Both are paths issued by the same host. The shell's case and
		// separator rules do not apply to a foreign project.
		return path != "" && current == path
	}
	return sameWorkspaceRoot(current, path)
}

func (m *App) workspaceSidebarItems() []ui.ListItem {
	state := &m.workspaces.activity
	nerd, phone, now := m.rootHost.Tokens().NerdFont(), m.phoneChrome(), time.Now()
	root := m.ws.RootPath()
	var first *projectstore.Info
	if len(m.workspaces.infos) != 0 {
		first = &m.workspaces.infos[0]
	}
	if rows := state.rows; rows.items != nil && rows.first == first && rows.size == len(m.workspaces.infos) &&
		rows.nerd == nerd && rows.phone == phone && rows.minute == now.Unix()/60 && rows.root == root && rows.err == m.workspaces.listError && rows.loading == m.workspaces.listLoading {
		return rows.items
	}
	names := map[string]int{}
	for _, info := range m.workspaces.infos {
		names[projectstore.DisplayName(info)]++
	}
	items := make([]ui.ListItem, 0, len(m.workspaces.infos)+1)
	for _, info := range m.workspaces.infos {
		if info.ProjectDir == "" {
			continue
		}
		current := m.workspaceRootMatches(info.ProjectDir)
		icon := ui.FolderIcon
		if current {
			icon = ui.OpenFolderIcon
		}
		info.Activity = state.counts[info.ID]
		facts := launcher.WorkspaceItem(info, now, nerd)
		used := ""
		if info.LastAccessed > 0 {
			used = usedAgo(time.Unix(0, info.LastAccessed), now)
		}
		if current {
			used = "Open here"
		}
		item := ui.ListItem{ID: sidebarItemWorkspacePrefix + info.ProjectDir, Icon: icon.ForFont(nerd), Label: facts.Label, Prose: true, Active: current,
			SearchText: info.ProjectDir, Trailing: launcher.WorkspaceBadges(info.Activity, nerd),
			Tooltip: chatTooltip(info.ShortPath(), append(launcher.WorkspaceFacts(info.Activity), used)...)}
		if names[facts.Label] > 1 {
			item.LabelSuffix = lastPathName(info.ProjectDir[:max(0, strings.LastIndexAny(info.ProjectDir, `/\\`))]) // the same name twice
		}
		if phone {
			// A finger has no tooltip: words say what the badges mean.
			// What works there says more than the end of its path, which the
			// menu of the row copies.
			item.Trailing = ui.RowBadges{}
			if item.Subtitle, item.Prose = facts.Detail, false; facts.Trailing[0] != "" {
				item.Subtitle, item.Prose = facts.Trailing[0], true
			}
		}
		items = append(items, item)
	}
	if m.workspaces.listError != "" {
		items = append(items, ui.ListItem{ID: "workspace.error", Label: "Could not refresh. " + m.workspaces.listError, Disabled: true})
	}
	state.rows = workspaceRowsCache{first: first, size: len(m.workspaces.infos), root: root, err: m.workspaces.listError,
		loading: m.workspaces.listLoading, nerd: nerd, phone: phone, minute: now.Unix() / 60, items: items}
	return items
}

func (m *App) workspaceSidebarPath(id string) (string, bool) {
	if m.activity.view != activityWorkspaces || !m.sidebarHostVisible() {
		return "", false
	}
	for _, info := range m.workspaces.infos {
		if id == sidebarItemWorkspacePrefix+info.ProjectDir {
			return info.ProjectDir, true
		}
	}
	return "", false
}

func (m *App) workspaceNavigationActions() ui.ContextMenuSection {
	owner, generation := m.ws, m.workspaces.switchGen.Load()
	valid := func() bool { return m.ws == owner && generation == m.workspaces.switchGen.Load() }
	return ui.ContextMenuSection{SectionLabel: "Workspaces", Items: []ui.ContextMenuItem{
		{Label: "New workspace", Mark: m.menuMark(ui.AddIcon), Action: func() {
			if valid() {
				m.openFolderPicker()
			}
		}},
		{Label: "Refresh recent workspaces", Mark: m.menuMark(ui.RefreshIcon), Action: func() {
			if valid() {
				m.refreshLauncherAsync(m.ws.RootPath())
			}
		}},
	}}
}

// openWorkspacePathSwitcher keeps the workspace header's existing dropdown
// and opens it with the filter focused.
func (m *App) openWorkspacePathSwitcher() tea.Cmd {
	st := &ui.ContextMenuState{Title: "Workspaces", SearchPlaceholder: "Search workspaces", Sections: []ui.ContextMenuSection{
		{SectionLabel: "Recent", Searchable: true, Items: m.workspaceSwitcherItems()},
		m.workspaceNavigationActions(),
	}}
	cmd := m.openMenuFor(m.headerActionRect("workspace-path"), st)
	m.workspaces.activity.switcher = st
	m.fitWorkspaceSwitcher()
	return cmd
}

func (m *App) workspaceSwitcherItems() []ui.ContextMenuItem {
	owner, generation := m.ws, m.workspaces.switchGen.Load()
	items := make([]ui.ContextMenuItem, 0, len(m.workspaces.infos))
	for _, info := range m.workspaces.infos {
		path := info.ProjectDir
		if path == "" {
			continue
		}
		current := m.workspaceRootMatches(path)
		detail := rendering.TruncateMiddleVisual(info.ShortPath(), 24, "…")
		items = append(items, ui.ContextMenuItem{Active: current,
			ID: path, Label: projectstore.DisplayName(info), Detail: detail, Disabled: current && !m.fileOnly(),
			SearchText: path, Trailing: launcher.WorkspaceBadges(m.workspaces.activity.counts[info.ID], m.rootHost.Tokens().NerdFont()),
			Action: func() {
				if m.ws == owner && m.workspaces.switchGen.Load() == generation {
					m.runDetachedAsyncCmd(m.launcherOpenFolder(path))
				}
			},
		})
	}
	if len(items) == 0 {
		items = append(items, ui.ContextMenuItem{Label: "No recent workspaces", Disabled: true})
	}
	return items
}

func (m *App) refreshWorkspaceSwitcher() bool {
	if !m.workspaceSwitcherVisible() {
		return false
	}
	st := m.workspaces.activity.switcher
	items := m.workspaceSwitcherItems()
	if slices.EqualFunc(st.Sections[0].Items, items, func(a, b ui.ContextMenuItem) bool {
		return a.ID == b.ID && a.Label == b.Label && a.Detail == b.Detail && a.Disabled == b.Disabled && a.Trailing == b.Trailing
	}) {
		return false
	}
	st.Sections[0].Items = items
	st.Build()
	fw := m.overlayHost.Window(ui.OverlayContextMenu)
	if frame, ok := fw.Content.(*ui.ComponentWidget); ok {
		ui.RefreshContextMenu(frame)
	}
	m.fitWorkspaceSwitcher()
	return true
}

// fitWorkspaceSwitcher uses the body between the header and footer. The
// searchable menu decides how much of that body it needs.
func (m *App) fitWorkspaceSwitcher() {
	if !m.workspaceSwitcherVisible() {
		return
	}
	fw := m.overlayHost.Window(ui.OverlayContextMenu)
	frame, ok := fw.Content.(*ui.ComponentWidget)
	if !ok {
		return
	}
	if m.placeMenuSheet(m.workspaces.activity.switcher, fw, frame) {
		return
	}
	anchor := m.headerActionRect("workspace-path")
	preferredWidth, _ := frame.Measure(m.width, m.height)
	y := max(m.shellTopRow()-1, anchor.Y+anchor.H)
	available := m.height - m.chromeBottomRows() - y
	w, h := m.contextMenuSize(preferredWidth, ui.SearchableContextMenuHeight(frame, available))
	if oldW, oldH := fw.Size(); w != oldW || h != oldH {
		fw.SetSize(w, h)
	}
	fw.SetPosition(m.windowPlace(anchor, w, h))
}

func (m *App) buildWorkspaceSidebarContextMenu(mouse tea.Mouse) *ui.ContextMenuState {
	if item, hit := m.activityItemAtMouse(mouse); hit {
		return m.sidebarItemMenu(item)
	}
	return m.sidebarCommands()
}

func (m *App) resetWorkspaceNavigation() {
	if m.workspaces.listCancel != nil {
		m.workspaces.listCancel()
		m.workspaces.listCancel = nil
	}
	m.workspaces.cancelActivity()
	s := &m.workspaces.activity
	s.switcher = nil
	m.bindWorkspaceCatalogOwner()
	m.installWorkspaceActivity(nil)
	if m.activity.view == activityWorkspaces {
		m.refreshActivityList()
	}
}

// A saved path can exist on two backends, complete with the same workspace ID.
// Preserve metadata during a same-backend switch, not across namespaces.
func (m *App) bindWorkspaceCatalogOwner() {
	s := &m.workspaces.activity
	if s.catalogOwner == m.ws {
		return
	}
	type namespaceProvider interface{ WorkspaceCatalogNamespace() string }
	prev, prevOK := s.catalogOwner.(namespaceProvider)
	next, nextOK := m.ws.(namespaceProvider)
	if s.catalogOwner != nil && (!prevOK || !nextOK || prev.WorkspaceCatalogNamespace() != next.WorkspaceCatalogNamespace()) {
		m.workspaces.infos = nil
		m.workspaces.listError = ""
		m.workspaces.listLoading = true
		s.rows = workspaceRowsCache{}
		if m.launcher.screen != nil {
			m.launcher.screen.SetData("", nil)
		}
	}
	s.catalogOwner = m.ws
}
