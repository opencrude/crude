package viewmodel

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	filepickerscreen "crude/tui/screens/filepicker"
	"crude/tui/screens/panelchrome"
	"crude/tui/screens/shelltabs"
	"crude/tui/ui"
	"crude/tui/window"
	"crude/workspace/pathbrowse"
)

// paneDrop is a proposed destination in the main area. Its source is either
// a dragged tab or, when path is set, a file dragged from the file tree.
type paneDrop struct {
	tab       window.TabID
	path      string
	group     window.GroupID
	node      uint64
	beforeTab window.TabID
	edge      string
	rect      ui.Rect
	scope     string
}

// The press owns the source; the last motion owns the proposed destination.
// Release may confirm that exact proposal, never retarget a changed layout.
type paneDrag struct {
	owner    paneMenuOwner
	window   bool
	topology []uint64
	bounds   ui.Rect
}

func paneTopology(n *window.PaneNode) []uint64 {
	var ids []uint64
	var visit func(*window.PaneNode)
	visit = func(n *window.PaneNode) {
		if n == nil {
			return
		}
		ids = append(ids, n.ID, uint64(n.Group))
		visit(n.First)
		visit(n.Second)
	}
	visit(n)
	return ids
}

func (d *paneDrag) valid(m *App, tab window.TabID) bool {
	return d != nil && d.owner.tab == tab && d.owner.valid(m) &&
		d.bounds == m.panes.layout.Bounds() && slices.Equal(d.topology, paneTopology(m.Win.PaneRoot()))
}

func (m *App) cancelMainPaneDrag() {
	if p := m.panes.layout; p != nil {
		p.drop, p.drag = nil, nil
		for _, g := range p.groups {
			g.tabs.TabsControl().CancelPointerCapture()
		}
		for _, pw := range p.windows {
			pw.frame.Host().CancelPointerCapture()
		}
	}
	if m.rootHost != nil {
		m.rootHost.CancelPointerCapture()
	}
}

// A menu belongs to the clicked tab's original group, not whatever is active
// when it is used. Moving/closing that tab or switching workspace invalidates it.
type paneMenuOwner struct {
	win        *window.Window
	group      window.GroupID
	tab        window.TabID
	generation uint64
}

func (m *App) paneOwner(tab window.TabID, group window.GroupID) paneMenuOwner {
	return paneMenuOwner{m.Win, group, tab, m.workspaces.switchGen.Load()}
}

func (o paneMenuOwner) valid(m *App) bool {
	return m.Win == o.win && m.workspaces.switchGen.Load() == o.generation && m.Win.HasGroup(o.group) &&
		(o.tab == 0 || m.Win.GroupOf(o.tab) == o.group)
}

func (o paneMenuOwner) action(m *App, action func()) func() {
	return func() {
		if o.valid(m) {
			action()
		}
	}
}

type paneFilePickerOwner struct {
	group      window.GroupID
	generation uint64
}

func (m *App) emptyPaneActive() bool {
	return m.Win != nil && m.Win.ActiveTab() == nil && !m.mainAreaEmpty()
}

func (p *panesFeature) dragActive() bool {
	if p.layout == nil {
		return false
	}
	for _, g := range p.layout.groups {
		if g.tabs.TabsControl().Dragging() {
			return true
		}
	}
	return false
}

func (m *App) closeEmptyPane(group window.GroupID) {
	focused := m.Win.ActiveGroup() == group
	if !m.Win.RemoveEmptyGroup(group) {
		return
	}
	if focused {
		m.focusMainGroup(m.Win.ActiveGroup())
		return
	}
	m.forceFrame()
}

func (m *App) paneMenuFile(group window.GroupID) string {
	if tab := m.Win.GroupActiveTab(group); tab != nil && namedFileTab(*tab) {
		return tab.Resource.ID
	}
	return ""
}

// openMainPaneMenu keeps compacted groups reachable by mouse as well as keys.
func (m *App) openMainPaneMenu() tea.Cmd {
	menu := &ui.ContextMenuState{Title: "Panes", Sections: []ui.ContextMenuSection{{}}}
	for i, group := range m.Win.GroupIDs() {
		label := fmt.Sprintf("Pane %d · Empty", i+1)
		if tab := m.Win.GroupActiveTab(group); tab != nil {
			title := tab.DisplayTitle
			if title == "" {
				title = tab.Title
			}
			label = fmt.Sprintf("Pane %d · %s", i+1, title)
		}
		id := group
		menu.Sections[0].Items = append(menu.Sections[0].Items, ui.ContextMenuItem{Label: label, FilePath: m.paneMenuFile(group), Action: m.paneOwner(0, id).action(m, func() { m.focusMainGroup(id) })})
	}
	return m.openMenuFor(m.headerActionRect("panes"), menu)
}

func (p *panesFeature) paneAt(x, y int) *mainPaneGroup {
	layout := p.layout
	if layout == nil {
		return nil
	}
	for id, r := range layout.placements {
		r.X += layout.Bounds().X
		r.Y += layout.Bounds().Y
		if r.Contains(x, y) {
			return layout.groups[id]
		}
	}
	return nil
}

// Context targeting comes from the mounted strip under both coordinates, never
// the active strip alias (which may belong to another docked or floating pane).
func (m *App) paneRailAt(x, y int) (window.GroupID, int) {
	if m.panes.layout == nil {
		return 0, -1
	}
	ids := m.Win.GroupIDs()
	if m.windowManager != nil {
		if fw := m.windowManager.WindowAt(x, y); fw != nil {
			group, ok := paneGroupFromOverlay(ui.OverlayID(fw.ID))
			if !ok {
				return 0, -1
			}
			ids = []window.GroupID{group}
		}
	}
	for _, id := range ids {
		g := m.panes.layout.groups[id]
		if g == nil {
			continue
		}
		r, ok := m.screenRectOf(g.tabs.ID())
		if !ok || !r.Contains(x, y) {
			continue
		}
		i, _ := g.tabs.HitTest(x - r.X)
		tabs := m.Win.GroupTabs(id)
		if i >= 0 && i < len(tabs) {
			return id, m.Win.IndexOf(tabs[i].ID)
		}
		return id, -1
	}
	return 0, -1
}

type paneCloseScope int

const (
	paneCloseOthers paneCloseScope = iota
	paneCloseLeft
	paneCloseRight
	paneCloseSaved
	paneCloseAll
)

// A batch owns one pane and a snapshot of the affected tabs in visual order.
// The anchor can itself close; the group's identity remains the fence.
type paneTabClose struct {
	owner        paneMenuOwner
	next         []window.TabID
	waiting      *EditorView
	waitingLarge window.TabID
}

func (m *App) closePaneTabs(owner paneMenuOwner, scope paneCloseScope) {
	if !owner.valid(m) || m.panes.tabClose != nil || m.editor.dirtyPromptPath != "" {
		return
	}
	var ids []window.TabID
	before := true
	for _, tab := range m.Win.GroupTabs(owner.group) {
		clicked := tab.ID == owner.tab
		if clicked {
			before = false
		}
		if !tab.Closable {
			continue
		}
		include := false
		switch scope {
		case paneCloseOthers:
			include = !clicked
		case paneCloseLeft:
			include = before
		case paneCloseRight:
			include = !before && !clicked
		case paneCloseSaved:
			ed := m.editorForTab(tab.ID)
			large := m.panes.largeView(tab.ID)
			include = isViewerTab(&tab) || large != nil && !large.Dirty() || ed != nil && ed.FilePath() != "" && !ed.Modified()
		case paneCloseAll:
			include = true
		}
		if include {
			ids = append(ids, tab.ID)
		}
	}
	if len(ids) == 0 {
		return
	}
	owner.tab = 0
	m.panes.tabClose = &paneTabClose{owner: owner, next: ids}
	m.continuePendingTabClose()
}

// Continue only after the owned view has closed. A save/discard can defer the
// close, and an unrelated editor receipt must not run the rest of the batch.
func (m *App) continuePendingTabClose() {
	batch := m.panes.tabClose
	if batch == nil {
		return
	}
	if batch.waitingLarge != 0 || batch.waiting != nil && batch.waiting.Editor.IsOpen() {
		return
	}
	batch.waiting = nil
	if !batch.owner.valid(m) {
		m.panes.abortTabClose()
		return
	}
	for len(batch.next) != 0 {
		id := batch.next[0]
		batch.next = batch.next[1:]
		index := m.Win.IndexOf(id)
		tab, ok := m.Win.TabAt(index)
		if !ok || tab.Group != batch.owner.group || !tab.Closable || tab.Pinned && m.Win.TabCount() > 1 {
			continue
		}
		m.runDetachedAsyncCmd(m.closeMainTab(index, true))
		if m.panes.largeView(id) != nil {
			batch.waitingLarge = id
			return
		}
		if view := m.editorView(id); view != nil && m.Win.TabByID(id) != nil {
			// A file can be awaiting a dirty decision or its writer.
			batch.waiting = view
			return
		}
	}
	m.panes.abortTabClose()
}

func (p *panesFeature) abortTabClose() {
	p.tabClose = nil
}

// activatePaneAt is input policy, called after floating/modal ownership checks.
// Rebind before hit dispatch so a click never edits another pane's composer.
func (m *App) activatePaneAt(x, y int) {
	g := m.panes.paneAt(x, y)
	if g == nil || g.id == m.Win.ActiveGroup() {
		return
	}
	m.focusMainGroup(g.id)
	m.configureShell()
	m.rootHost.MarkLayout()
	m.rootHost.Layout()
}

func (m *App) focusMainGroup(id window.GroupID) {
	if !m.Win.FocusGroup(id) {
		return
	}
	m.unfocus()
	m.handleTabSwitch()
	m.forceFrame()
}

func (m *App) splitMainGroup(dir ui.Direction, before bool, tab window.TabID) window.GroupID {
	scopes := m.Win.PaneScopes(m.Win.ActiveGroup())
	if len(scopes) != 0 {
		return m.splitMainPane(scopes[0].ID, dir, before, tab)
	}
	return 0
}

// splitEditor splits the focused pane. A file is shown again in the new pane
// at the same caret and scroll (one document, two views), as in established
// editors; any other tab leaves the new pane empty.
func (m *App) splitEditor(dir ui.Direction, before bool) {
	imagePath := ""
	if active := m.Win.ActiveTab(); isViewerTab(active) {
		imagePath = active.Resource.ID
	}
	view := m.editorView(m.EditorState.ActiveTab)
	if active := m.Win.ActiveTab(); active == nil || view == nil || active.ID != view.Tab {
		view = nil
	}
	target := m.splitMainGroup(dir, before, 0)
	if target != 0 && imagePath != "" {
		m.editor.commands = append(m.editor.commands, m.openPaneFiles([]string{imagePath}, target))
		return
	}
	if target != 0 && view != nil {
		m.showDocument(view.Path, target, true)
		m.focusMainGroup(target)
	}
}

// openBeside shows a file tab's document in the pane on that side, adding a
// split when there is none. The source tab stays where it is.
func (m *App) openBeside(tab window.TabID, dir ui.Direction, before bool) {
	view := m.editorView(tab)
	selected := m.Win.TabByID(tab)
	imagePath := ""
	if isViewerTab(selected) {
		imagePath = selected.Resource.ID
	}
	if view == nil && imagePath == "" {
		return
	}
	target := m.Win.Neighbor(m.Win.GroupOf(tab), dir, before)
	if target == 0 {
		m.Win.SwitchTo(m.Win.IndexOf(tab))
		target = m.splitMainGroup(dir, before, 0)
	}
	if target != 0 && imagePath != "" {
		m.editor.commands = append(m.editor.commands, m.openPaneFiles([]string{imagePath}, target))
	} else if target != 0 && m.showDocument(view.Path, target, true) != nil {
		m.focusMainGroup(target)
	}
}

// moveBeside moves a tab into the pane on that side, adding a split when
// there is none. A file already shown there keeps that view and closes this
// one, so a pane never holds the same file twice.
func (m *App) moveBeside(tab window.TabID, dir ui.Direction, before bool) {
	source := m.Win.GroupOf(tab)
	target := m.Win.Neighbor(source, dir, before)
	if target == 0 {
		m.Win.SwitchTo(m.Win.IndexOf(tab))
		m.splitMainGroup(dir, before, tab)
		return
	}
	// A file the target already shows keeps that view (Window absorbs the
	// moved one; releaseAbsorbedViews closes it).
	if m.Win.MoveTabToGroup(tab, target, 0) {
		m.focusMainGroup(target)
		m.syncPaneWindows()
	}
}

// splitWithAgent opens an agent beside the focused tab: the agent the user
// worked with last, else a new session in the new pane.
func (m *App) splitWithAgent(dir ui.Direction, before bool) tea.Cmd {
	agentID := m.lastAgentID()
	target := m.splitMainGroup(dir, before, 0)
	if target == 0 {
		return nil
	}
	if agentID == "" {
		return m.launcherNewSession()
	}
	m.restoreAgent(agentID)
	if tab := m.Win.TabByTitle(m.agentTabTitle(agentID)); tab != nil {
		if m.Win.GroupOf(tab.ID) != target && m.Win.MoveTabToGroup(tab.ID, target, 0) {
			m.focusMainGroup(target)
			m.syncPaneWindows()
		}
	}
	return nil
}

// splitWithFile opens a file beside the focused tab: the file the user edited
// last, else the file picker for the new pane.
func (m *App) splitWithFile(dir ui.Direction, before bool) {
	path := m.lastEditorPath()
	target := m.splitMainGroup(dir, before, 0)
	if target == 0 {
		return
	}
	if path == "" || m.showDocument(path, target, true) == nil {
		m.openPaneFilePicker(target)
		return
	}
	m.focusMainGroup(target)
}

// lastAgentID is the visible or minimized agent the user focused most
// recently, or the first agent tab.
func (m *App) lastAgentID() string {
	if id := m.panes.lastAgent; id != "" && m.ws.AgentMgr().Node(id) != nil {
		return id
	}
	for _, tab := range m.Win.Tabs() {
		if m.isAgentTabTitle(tab.Title) {
			return m.agentIDFromTabTitle(tab.Title)
		}
	}
	return ""
}

// lastEditorPath is the open file the user focused most recently.
func (m *App) lastEditorPath() string {
	if path := m.panes.lastEditorPath; path != "" && m.EditorState.Tabs[path] != nil {
		return path
	}
	for _, tab := range m.Win.Tabs() {
		if v := m.editorView(tab.ID); v != nil {
			return v.Path
		}
	}
	return ""
}

func (m *App) splitMainPane(node uint64, dir ui.Direction, before bool, tab window.TabID) window.GroupID {
	p := window.TabPlacement{Tab: tab, Node: node, Split: true, Direction: dir, Before: before}
	if tab != 0 {
		target := m.placeTabSplit(p)
		if target == 0 && m.splitFits(p) == errPaneRoom {
			m.Feedback.NotifyInfo("There is not enough room for another pane. Make the terminal larger or merge a pane.")
		}
		return target
	}
	root, target := m.Win.PreviewSplitPane(node, dir, before)
	if target == 0 {
		return 0
	}
	if !paneFits(root, m.ensureMainPanes().Bounds()) {
		m.Feedback.NotifyInfo("There is not enough room for another pane. Make the terminal larger or merge a pane.")
		return 0
	}
	if target = m.Win.SplitPane(node, dir, before); target != 0 {
		m.focusMainGroup(target)
		m.syncPaneWindows()
	}
	return target
}

// errPaneRoom says that a split would make a pane smaller than its minimum.
var errPaneRoom = errors.New("not enough room for another pane")

// splitFits checks a split tab placement on a detached copy of the layout.
func (m *App) splitFits(p window.TabPlacement) error {
	root, target := m.Win.PreviewTabPlacement(p)
	if target == 0 {
		return errors.New("the tab cannot move there")
	}
	if !paneFits(root, m.ensureMainPanes().Bounds()) {
		return errPaneRoom
	}
	return nil
}

// placeTabSplit is the one owner of moving a tab into a new split: the same
// preview, minimum sizes and focus as a dragged tab. It reports nothing; the
// caller decides what a refusal means.
func (m *App) placeTabSplit(p window.TabPlacement) window.GroupID {
	if m.splitFits(p) != nil {
		return 0
	}
	target := m.Win.PlaceTab(p)
	if target != 0 {
		m.focusMainGroup(target)
		m.syncPaneWindows()
	}
	return target
}

func paneFits(root *window.PaneNode, bounds ui.Rect) bool {
	w, h := paneMinimum(root)
	return w <= bounds.W && h <= bounds.H
}

func (m *App) cycleMainGroup(delta int, move bool) {
	ids := m.Win.GroupIDs()
	if len(ids) < 2 {
		return
	}
	for i, id := range ids {
		if id != m.Win.ActiveGroup() {
			continue
		}
		target := ids[(i+delta+len(ids))%len(ids)]
		if move {
			if tab := m.Win.ActiveTab(); tab != nil {
				m.Win.MoveTabToGroup(tab.ID, target, 0)
			}
		}
		m.focusMainGroup(target)
		return
	}
}

func (m *App) handleMainPaneCommand(id string) (tea.Cmd, bool) {
	if id == "nav.back" || id == "nav.forward" {
		// A diff document keeps Alt+Left/Right for its previous/next file.
		if m.focusedPopup() != nil || m.focusedDiffDocument() {
			return nil, false
		}
		return m.navigateHistory(id == "nav.back"), true
	}
	if !strings.HasPrefix(id, "pane.") {
		return nil, false
	}
	// Pane commands do not bypass a modal window or the terminal's keys.
	if m.focusedPopup() != nil {
		return nil, true
	}
	switch id {
	case "pane.split-left", "pane.split-right", "pane.split-up", "pane.split-down":
		m.splitEditor(paneEdge(strings.TrimPrefix(id, "pane.split-")))
	case "pane.move-left", "pane.move-right", "pane.move-up", "pane.move-down",
		"pane.open-left", "pane.open-right", "pane.open-up", "pane.open-down":
		active := m.Win.ActiveTab()
		if active == nil {
			return nil, true
		}
		dir, before := paneEdge(strings.TrimPrefix(strings.TrimPrefix(id, "pane.move-"), "pane.open-"))
		if strings.HasPrefix(id, "pane.open-") {
			m.openBeside(active.ID, dir, before)
		} else {
			m.moveBeside(active.ID, dir, before)
		}
	case "pane.split-agent-right", "pane.split-agent-down":
		return m.splitWithAgent(paneEdge(strings.TrimPrefix(id, "pane.split-agent-"))), true
	case "pane.split-file-right", "pane.split-file-down":
		m.splitWithFile(paneEdge(strings.TrimPrefix(id, "pane.split-file-")))
	case "pane.arrange", "pane.split-layout":
		tab := window.TabID(0)
		if id == "pane.arrange" {
			if active := m.Win.ActiveTab(); active != nil {
				tab = active.ID
			} else {
				return nil, true
			}
		}
		m.openPaneScopeMenu(m.paneOwner(tab, m.Win.ActiveGroup()), id == "pane.arrange")
	case "pane.next":
		m.cycleMainGroup(1, false)
	case "pane.previous":
		m.cycleMainGroup(-1, false)
	case "pane.move-next":
		m.cycleMainGroup(1, true)
	case "pane.move-previous":
		m.cycleMainGroup(-1, true)
	case "pane.tab-left", "pane.tab-right":
		tabs := m.Win.GroupTabs(m.Win.ActiveGroup())
		if active := m.Win.ActiveTab(); active != nil {
			for i, tab := range tabs {
				if tab.ID != active.ID {
					continue
				}
				next := i - 1
				if id == "pane.tab-right" {
					next = i + 1
				}
				if next >= 0 && next < len(tabs) {
					m.Win.MoveTab(m.Win.IndexOf(tab.ID), m.Win.IndexOf(tabs[next].ID))
				}
				break
			}
			m.releaseTabBarFocus()
		}
	case "pane.merge-all":
		m.Win.MergeAllGroups()
		m.focusMainGroup(m.Win.ActiveGroup())
	case "pane.close":
		m.closeEmptyPane(m.Win.ActiveGroup())
	case "pane.new-session":
		return m.launcherNewSession(), true
	case "pane.open-file":
		m.openPaneFilePicker(m.Win.ActiveGroup())
	case "pane.restore-agent":
		m.openRestoreAgentForGroup(m.Win.ActiveGroup())
	case "pane.grow", "pane.shrink":
		delta := 3
		if id == "pane.shrink" {
			delta = -3
		}
		m.resizeMainGroup(delta)
	default:
		return nil, false
	}
	return nil, true
}

func (m *App) resizeMainGroup(delta int) {
	id := m.Win.ActiveGroup()
	var visit func(*window.PaneNode) bool
	visit = func(n *window.PaneNode) bool {
		if n == nil || n.Split == nil {
			return false
		}
		if visit(n.First) || visit(n.Second) {
			return true
		}
		if n.First.Group != id && n.Second.Group != id {
			return false
		}
		p := m.ensureMainPanes()
		if d := p.dividers[n.ID]; d != nil && !p.compact {
			if n.Second.Group == id {
				delta = -delta
			}
			d.Nudge(delta)
		}
		return true
	}
	visit(m.Win.PaneRoot())
	m.forceFrame()
}

func (m *App) openPaneFilePicker(group window.GroupID) {
	m.focusMainGroup(group)
	root := m.ws.RootPath()
	if tab := m.Win.ActiveTab(); tab != nil && tab.Group == group && tab.Resource.Kind == window.ResourceDocument && pathbrowse.LiteralPath(tab.Resource.ID) != "" {
		root, _ = pathbrowse.SplitHostPath(tab.Resource.ID)
	}
	m.openPicker(root, filepickerscreen.ModeOpenFile)
	m.panes.filePicker = &paneFilePickerOwner{group: group, generation: m.workspaces.switchGen.Load()}
}

// viewerToolsMenu is the menu of a viewer's hidden tools, run for the pane
// that shows the viewer. It returns the More button the menu belongs to.
func (m *App) viewerToolsMenu(strip *panelchrome.ViewerStrip) (ui.ComponentID, *ui.ContextMenuState) {
	tab := m.Win.ActiveTab()
	id, menu := strip.Menu(m.mainHost(), func(result ui.EventResult) {
		m.menus.command = tea.Batch(result.Cmd, m.handleHostAction(result.Action))
		m.forceFrame()
	})
	if menu == nil || tab == nil {
		return ui.RootID, nil
	}
	owner := m.paneOwner(tab.ID, m.Win.ActiveGroup())
	for _, section := range menu.Sections {
		for i := range section.Items {
			item := &section.Items[i]
			item.Action = owner.action(m, item.Action)
		}
	}
	if m.touchViewer() {
		dropMenuKeys(menu)
	}
	return id, menu
}

// openViewerTools opens a viewer's hidden tools beside the rail's More
// button. A phone opens them from its app bar (openPhoneFileTools).
func (m *App) openViewerTools(strip *panelchrome.ViewerStrip) tea.Cmd {
	id, menu := m.viewerToolsMenu(strip)
	if menu == nil {
		return nil
	}
	anchor, ok := m.screenRectOf(id)
	if !ok || anchor.Empty() {
		return nil
	}
	return m.openContextMenuPlaced(menu, func(w, h int) (int, int) {
		return m.clampShellPopupPosition(anchor.X+anchor.W+1, anchor.Y+anchor.H-h, w, h)
	})
}

func (m *App) handleMainPaneAction(a *ui.Action) (tea.Cmd, bool) {
	if a == nil {
		return nil, false
	}
	switch a.ID {
	case panelchrome.MoreTools:
		strip, ok := a.Payload.(*panelchrome.ViewerStrip)
		if !ok || strip == nil {
			return nil, true
		}
		return m.openViewerTools(strip), true
	case "pane.restore-choice":
		choice, _ := a.Payload.(paneRestoreChoice)
		return m.applyPaneRestoreChoice(choice), true
	case "nav.back", "nav.forward":
		return m.handleMainPaneCommand(a.ID)
	case "pane.close":
		if group, ok := a.Payload.(window.GroupID); ok {
			m.closeEmptyPane(group)
		}
		return nil, true
	case shelltabs.ActionNew, shelltabs.ActionNewMenu, "tabs.new-buffer", "pane.new-session", "pane.open-file", "pane.restore-agent":
		group, ok := a.Payload.(window.GroupID)
		if !ok {
			group = m.Win.ActiveGroup()
		}
		if !paneHasGroup(m.Win.PaneRoot(), group) && !m.Win.IsFloating(group) {
			return nil, true
		}
		m.focusMainGroup(group)
		if a.ID == shelltabs.ActionNewMenu {
			anchor := ui.Rect{}
			if g := m.ensureMainPanes().groups[group]; g != nil {
				anchor, _ = m.screenRectOf(ui.NewID(g.tabs.ID(), "menu"))
			}
			return m.openMenuFor(anchor, m.newTabMenu(group)), true
		}
		if a.ID == "tabs.new-buffer" {
			return m.createPaneUntitled(group), true
		}
		if a.ID == "pane.open-file" {
			m.openPaneFilePicker(group)
			return nil, true
		}
		if a.ID == "pane.restore-agent" {
			m.openRestoreAgentForGroup(group)
			return nil, true
		}
		return m.launcherNewSession(), true
	case "tabs.activate", "tabs.close", "tabs.enter":
		if a.ID == "tabs.activate" {
			if key, ok := a.Payload.(string); ok {
				id, err := strconv.ParseUint(key, 10, 64)
				group := m.Win.GroupOf(window.TabID(id))
				p := m.ensureMainPanes()
				if g := p.groups[group]; err == nil && g != nil && g.tabs.TabsControl().ActivatedByPointer() {
					p.drag = &paneDrag{owner: m.paneOwner(window.TabID(id), group), topology: paneTopology(m.Win.PaneRoot()), bounds: p.Bounds()}
					p.drop = nil
				}
			}
		}
		return m.handleTabBarHostResult(ui.EventResult{Action: a}), true
	case "tabs.reorder":
		reorder, ok := a.Payload.(ui.TabReorder)
		if !ok {
			return nil, true
		}
		id, err := strconv.ParseUint(reorder.ID, 10, 64)
		if err != nil {
			return nil, true
		}
		p := m.ensureMainPanes()
		valid := p.drag.valid(m, window.TabID(id))
		p.drop, p.drag = nil, nil
		if !valid {
			return nil, true
		}
		var before uint64
		if reorder.BeforeID != "" {
			if before, err = strconv.ParseUint(reorder.BeforeID, 10, 64); err != nil {
				return nil, true
			}
		}
		group := m.Win.GroupOf(window.TabID(id))
		if target := m.Win.PlaceTab(window.TabPlacement{Tab: window.TabID(id), Group: group, BeforeTab: window.TabID(before)}); target != 0 {
			m.focusMainGroup(target)
		}
		return nil, true
	case "tabs.drag", "tabs.drop":
		gesture, ok := a.Payload.(ui.TabDrag)
		if !ok {
			return nil, true
		}
		id, err := strconv.ParseUint(gesture.ID, 10, 64)
		if err != nil {
			return nil, true
		}
		p := m.ensureMainPanes()
		if !p.drag.valid(m, window.TabID(id)) {
			m.cancelMainPaneDrag()
			return nil, true
		}
		if a.ID == "tabs.drag" {
			// Over its own strip the tab reorders in place; pane placement
			// starts only once the pointer leaves the strip.
			p.drop = nil
			p.dragAt = [2]int{gesture.X, gesture.Y}
			p.drag.window = !gesture.InStrip && m.windowDropAt(gesture.X, gesture.Y)
			if !gesture.InStrip && !p.drag.window {
				p.drop = m.mainPaneDrop(window.TabID(id), gesture.X, gesture.Y)
			}
			return nil, true
		}
		drop, detach := p.drop, p.drag.window
		p.drop, p.drag = nil, nil
		if detach && m.windowDropAt(gesture.X, gesture.Y) {
			return m.detachToWindow(window.TabID(id), ""), true
		}
		if drop == nil {
			return nil, true
		}
		confirmed := m.mainPaneDrop(window.TabID(id), gesture.X, gesture.Y)
		if confirmed == nil || confirmed.placement() != drop.placement() || confirmed.rect != drop.rect {
			return nil, true
		}
		if target := m.Win.PlaceTab(drop.placement()); target != 0 {
			m.focusMainGroup(target)
		}
		return nil, true
	}
	return nil, false
}

// tabsAnimating reports a tab strip that is dragging or sliding tabs.
func (p *mainPaneLayout) tabsAnimating() bool {
	if p == nil {
		return false
	}
	for _, g := range p.groups {
		if g.tabs.TabsControl().NeedsAnimation() {
			return true
		}
	}
	return false
}

// tabsPulsing reports a pulsing status glyph in any strip.
func (p *mainPaneLayout) tabsPulsing() bool {
	if p == nil {
		return false
	}
	for _, g := range p.groups {
		if g.tabs.TabsControl().Pulsing() {
			return true
		}
	}
	return false
}

// repaintAnimatingTabs damages only the strips whose tabs are in motion or
// whose status glyph pulses. A pulse changes the strip's own cells only, so
// it repaints the strip alone, not the pane region around it.
func (m *App) repaintAnimatingTabs() {
	p := m.panes.layout
	if p == nil {
		return
	}
	for id, g := range p.groups {
		control := g.tabs.TabsControl()
		moving, pulsing := control.NeedsAnimation(), control.Pulsing()
		if !moving && !pulsing {
			continue
		}
		if pw := p.windows[id]; pw != nil {
			pw.frame.MarkContentDirty()
		} else if m.rootHost != nil && moving {
			m.rootHost.MarkComponentPaint(control.ID())
		} else if m.rootHost != nil {
			m.rootHost.MarkSubtreePaint(control.ID())
		}
	}
}

// dockedPaneAt is the docked pane under a drag pointer; floating windows on
// top of it take no drops.
func (m *App) dockedPaneAt(x, y int) *mainPaneGroup {
	if m.windowManager != nil {
		for _, w := range m.windowManager.Windows() {
			if w.Visible() && w.ContainsPoint(x, y) {
				return nil
			}
		}
	}
	return m.panes.paneAt(x, y)
}

// paneEdgeZone is the split side for a drop at a pane-local point: the outer
// quarters split, the middle does not. Tab and file drops share this rule.
func paneEdgeZone(r ui.Rect, xl, yl int) string {
	switch {
	case xl < r.W/4:
		return "left"
	case xl >= r.W-r.W/4:
		return "right"
	case yl < max(ui.StripHeight+1, r.H/4):
		return "top"
	case yl >= r.H-r.H/4:
		return "bottom"
	}
	return ""
}

func (m *App) mainPaneDrop(tab window.TabID, x, y int) *paneDrop {
	if m.Win.IndexOf(tab) < 0 {
		return nil
	}
	g := m.dockedPaneAt(x, y)
	if g == nil {
		return nil
	}
	r := g.screen(ui.Rect{W: g.Bounds().W, H: g.Bounds().H})
	d := &paneDrop{tab: tab, group: g.id, rect: g.body}
	// A strip always inserts/reorders, including its outermost columns.
	if y < g.body.Y {
		i, _ := g.tabs.HitTest(x - r.X)
		tabs := m.Win.GroupTabs(g.id)
		if i >= 0 && i < len(tabs) {
			d.beforeTab = tabs[i].ID
		}
		return m.resolvePaneDrop(d)
	}
	// A one-cell rim selects a containing layout; the broader interior edge
	// zones retain ordinary leaf splits. Outermost first makes the complete
	// layout reachable even where several ancestor edges coincide.
	if !m.panes.layout.compact {
		scopes := m.Win.PaneScopes(g.id)
		for i := len(scopes) - 1; i > 0; i-- {
			n := scopes[i]
			scopeRect := paneNodeRect(m.Win.PaneRoot(), n.ID, m.panes.layout.Bounds())
			edge := ""
			switch {
			case x == scopeRect.X:
				edge = "left"
			case x == scopeRect.X+scopeRect.W-1:
				edge = "right"
			case y == scopeRect.Y+ui.StripHeight:
				edge = "top"
			case y == scopeRect.Y+scopeRect.H-1:
				edge = "bottom"
			}
			if edge != "" {
				d.node, d.edge, d.scope = n.ID, edge, m.paneScopeLabel(n, g.id)
				return m.resolvePaneDrop(d)
			}
		}
	}
	// Edges split, middle merges. Preview uses the exact half-cell rounding
	// of SplitModel, including the reserved divider, before committing anything.
	d.edge = paneEdgeZone(r, x-r.X, y-r.Y)
	return m.resolvePaneDrop(d)
}

// fileDropAt proposes where a file dragged from the tree opens: over a tab
// strip or the middle of a pane it opens in that pane; over an edge zone it
// opens in a new split on that side, previewed with the exact split geometry.
// A pane too small to split opens the file in itself from every zone.
func (m *App) fileDropAt(path string, x, y int) *paneDrop {
	g := m.dockedPaneAt(x, y)
	if g == nil {
		return nil
	}
	here := &paneDrop{path: path, group: g.id, rect: g.body}
	r := g.screen(ui.Rect{W: g.Bounds().W, H: g.Bounds().H})
	scopes := m.Win.PaneScopes(g.id)
	if y < g.body.Y || len(scopes) == 0 {
		return here
	}
	edge := paneEdgeZone(r, x-r.X, y-r.Y)
	if edge == "" {
		return here
	}
	dir, before := paneEdge(edge)
	root, target := m.Win.PreviewSplitPane(scopes[0].ID, dir, before)
	bounds := m.panes.layout.Bounds()
	if w, h := paneMinimum(root); target == 0 || w > bounds.W || h > bounds.H {
		return here
	}
	rect := paneGroupRect(root, target, bounds)
	if rect.Empty() {
		return here
	}
	return &paneDrop{path: path, group: g.id, node: scopes[0].ID, edge: edge, rect: rect}
}

// openFileDrop opens a file at a confirmed fileDropAt destination.
func (m *App) openFileDrop(d *paneDrop, files []string) tea.Cmd {
	group := d.group
	if d.edge != "" {
		dir, before := paneEdge(d.edge)
		if group = m.Win.SplitPane(d.node, dir, before); group == 0 {
			return nil
		}
	}
	m.focusMainGroup(group)
	if len(files) > 1 {
		return m.openTreeTabs(files, group)
	}
	cmd, err := m.openFileFromTree(files[0])
	if err != nil {
		m.Feedback.NotifyFailure("Could not open "+filepath.Base(d.path), err)
	}
	return cmd
}

func (d *paneDrop) placement() window.TabPlacement {
	dir, before := paneEdge(d.edge)
	return window.TabPlacement{Tab: d.tab, Group: d.group, Node: d.node, BeforeTab: d.beforeTab, Split: d.edge != "", Direction: dir, Before: before}
}

func paneEdge(edge string) (ui.Direction, bool) {
	dir := ui.Horizontal
	if edge == "top" || edge == "up" || edge == "bottom" || edge == "down" {
		dir = ui.Vertical
	}
	return dir, edge == "left" || edge == "top" || edge == "up"
}

func (m *App) resolvePaneDrop(d *paneDrop) *paneDrop {
	root, target := m.Win.PreviewTabPlacement(d.placement())
	if target == 0 {
		return nil
	}
	bounds := m.panes.layout.Bounds()
	w, h := paneMinimum(root)
	if w > bounds.W || h > bounds.H {
		return nil
	}
	d.rect = paneGroupRect(root, target, bounds)
	if d.rect.Empty() {
		return nil
	}
	return d
}

// paneDropLive reports whether the gesture that proposed the drop is still
// in progress, so a cancelled or finished drag never leaves a preview behind.
func (m *App) paneDropLive(d *paneDrop) bool {
	p := m.panes.layout
	if d.path != "" {
		state, ok := m.tree.screen.DragState()
		return ok && state.Source == d.path && !state.InTree
	}
	for _, g := range p.groups {
		if g.tabs.TabsControl().Dragging() {
			return true
		}
	}
	return false
}

// paintPaneDropPreview tints the area a drop would fill and outlines it. The
// drag ghost at the pointer states what the drop does.
func (m *App) paintPaneDropPreview() {
	p := m.panes.layout
	if p == nil || p.drop == nil || m.mainSurf == nil {
		return
	}
	if p.drop.path == "" && !p.drag.valid(m, p.drop.tab) {
		// The layout changed under the drag: end it rather than retarget.
		m.cancelMainPaneDrag()
		return
	}
	if !m.paneDropLive(p.drop) {
		p.drop = nil
		return
	}
	r := p.drop.rect
	if r.Empty() {
		return
	}
	t := m.rootHost.Tokens()
	bg, edge := t.Color(ui.ColorHover), t.Color(ui.ColorAccent)
	buf := m.mainSurf.Buffer()
	ui.FillRect(buf, 0, 0, r, cell.BlankCell(bg))
	right, bottom := r.X+r.W-1, r.Y+r.H-1
	for x := r.X; x <= right; x++ {
		buf.Set(x, r.Y, cell.NewCell('─', edge, bg, 0))
		buf.Set(x, bottom, cell.NewCell('─', edge, bg, 0))
	}
	for y := r.Y; y <= bottom; y++ {
		buf.Set(r.X, y, cell.NewCell('│', edge, bg, 0))
		buf.Set(right, y, cell.NewCell('│', edge, bg, 0))
	}
	if r.W > 1 && r.H > 1 {
		buf.Set(r.X, r.Y, cell.NewCell('╭', edge, bg, 0))
		buf.Set(right, r.Y, cell.NewCell('╮', edge, bg, 0))
		buf.Set(r.X, bottom, cell.NewCell('╰', edge, bg, 0))
		buf.Set(right, bottom, cell.NewCell('╯', edge, bg, 0))
	}
}

// menuShortcut is the key a menu row shows: the action's own binding from the
// one shortcut registry, or nothing. A menu row never describes itself.
func (m *App) menuShortcut(ids ...ui.ActionID) string {
	if m.actionRegistry == nil {
		return ""
	}
	var keys []string
	for _, id := range ids {
		if key := ui.FormatShortcut(m.actionRegistry.HintFor(id)); key != "" {
			keys = append(keys, key)
		}
	}
	return strings.Join(keys, " · ")
}

// paneMenuSections keeps common placements direct. Less common split and
// move destinations use groups instead of taking up the tab's first screen.
func (m *App) paneMenuSections(tab window.TabID) []ui.ContextMenuSection {
	return m.panePlacementSections(m.paneOwner(tab, m.Win.GroupOf(tab)))
}

// Both the empty pane and the tab rail use these placement commands. Only
// actions which move or duplicate a resource require a named tab.
func (m *App) panePlacementSections(owner paneMenuOwner) []ui.ContextMenuSection {
	group, tab := owner.group, owner.tab
	target := m.Win.TabByID(tab)
	if !owner.valid(m) || target == nil && m.Win.IsFloating(group) {
		return nil
	}
	if m.Win.IsFloating(group) {
		items := []ui.ContextMenuItem{{Label: "Move to main area", Action: owner.action(m, func() {
			m.moveTabToMainTabs(tab)
		})}}
		if target.Resource.Kind == window.ResourceSettings {
			items = append(items, ui.ContextMenuItem{Label: "Move to bottom panel", Mark: m.menuMark(ui.PanelIcon), Action: owner.action(m, func() { m.dockSettingsTab(tab) })})
		}
		// Several windows can be open at once: a window holding more than one
		// tab can give any of them its own window.
		if m.Win.GroupTabCount(group) > 1 {
			items = append(items, ui.ContextMenuItem{Label: "Open in new window", Mark: m.menuMark(ui.WindowIcon), Action: owner.action(m, func() {
				m.openTabInWindow(tab)
			})})
		}
		return []ui.ContextMenuSection{{SectionLabel: "Window", Items: items}}
	}
	row := func(label, id string) ui.ContextMenuItem {
		return ui.ContextMenuItem{Label: label, Detail: m.menuShortcut(ui.ActionID(id)), Action: owner.action(m, func() {
			if target != nil {
				m.Win.SwitchTo(m.Win.IndexOf(tab))
				m.handleTabSwitch()
			} else {
				if m.Win.GroupActiveTab(group) != nil {
					return
				}
				m.focusMainGroup(group)
			}
			cmd, _ := m.handleMainPaneCommand(id)
			m.runDetachedAsyncCmd(cmd)
		})}
	}
	file := target != nil && (m.editorView(tab) != nil || isViewerTab(target))
	sides := []struct{ edge, phrase string }{{"right", "to the right"}, {"down", "below"}, {"left", "to the left"}, {"up", "above"}}
	split := []ui.ContextMenuItem{}
	for _, side := range sides {
		split = append(split, row("Split "+side.edge, "pane.split-"+side.edge))
	}
	split[0].Mark = m.menuMark(ui.SplitIcon)
	if target == nil {
		layout := append(split[2:], row("Split containing layout", "pane.split-layout"))
		if len(m.Win.GroupIDs()) > 1 {
			layout = append(layout, row("Merge all panes", "pane.merge-all"))
		}
		items := []ui.ContextMenuItem{{Label: "Close pane", Mark: m.menuMark(ui.CloseIcon), Detail: m.menuShortcut("file.close"), Disabled: len(m.Win.GroupIDs()) < 2,
			Action: owner.action(m, func() { m.closeEmptyPane(group) })}, split[0], split[1], ui.MenuGroup("Layout", layout...)}
		return []ui.ContextMenuSection{{SectionLabel: "Pane", Items: items}}
	}
	if file {
		split = append(split, row("Split right with agent", "pane.split-agent-right"))
	} else {
		split = append(split, row("Split right with file", "pane.split-file-right"))
	}
	split = append(split, row("Split containing layout", "pane.split-layout"))
	move := []ui.ContextMenuItem{}
	panes := false
	for _, side := range sides {
		dir, before := paneEdge(side.edge)
		if m.Win.Neighbor(group, dir, before) == 0 {
			move = append(move, row("Move to new pane "+side.phrase, "pane.move-"+side.edge))
			continue
		}
		panes = true
		if file {
			split = append(split, row("Open in pane "+side.phrase, "pane.open-"+side.edge))
		}
		move = append(move, row("Move to pane "+side.phrase, "pane.move-"+side.edge))
	}
	if panes {
		move = append(move, row("Move to next pane", "pane.move-next"), row("Move to previous pane", "pane.move-previous"))
	}
	items := append([]ui.ContextMenuItem{}, split[:2]...)
	items = append(items, row("Move beside a pane", "pane.arrange"))
	if target.Resource.Kind == window.ResourceSettings {
		items = append(items, ui.ContextMenuItem{Label: "Move to bottom panel", Mark: m.menuMark(ui.PanelIcon), Action: owner.action(m, func() { m.dockSettingsTab(tab) })})
	}
	if _, terminal := terminalIDFromPanel(target.Resource.ID); !terminal || target.Resource.Kind != window.ResourcePanel {
		items = append(items, ui.ContextMenuItem{Label: "Open in window", Mark: m.menuMark(ui.WindowIcon), Detail: m.menuShortcut("tab.window"), Action: owner.action(m, func() {
			if target.Resource.Kind == window.ResourcePanel {
				m.openPanelAsWindow(target.Resource.ID)
			} else {
				m.openTabInWindow(tab)
			}
		})})
	}
	layout := split[2:]
	if panes {
		layout = append(layout, row("Merge all panes", "pane.merge-all"))
	}
	items = append(items, ui.MenuGroup("Layout", layout...), ui.MenuGroup("Move to pane", move...))
	return []ui.ContextMenuSection{{SectionLabel: "Pane", Items: items}}
}

func (m *App) paneScopeLabel(n *window.PaneNode, owner window.GroupID) string {
	ids := m.Win.GroupIDs()
	first, last, count := 0, 0, 0
	for i, id := range ids {
		if paneHasGroup(n, id) {
			if count == 0 {
				first = i + 1
			}
			last, count = i+1, count+1
		}
	}
	if n.Split == nil {
		if n.Group == owner {
			return "This pane"
		}
		label := fmt.Sprintf("Pane %d", first)
		if tab := m.Win.GroupActiveTab(n.Group); tab != nil {
			title := tab.DisplayTitle
			if title == "" {
				title = tab.Title
			}
			label += " · " + rendering.TruncateVisual(title, 24, "…")
		}
		return label
	}
	if n.ID == m.Win.PaneRoot().ID {
		return fmt.Sprintf("Entire layout · %d panes", count)
	}
	return fmt.Sprintf("Containing layout · panes %d–%d", first, last)
}

// Native follow-up menus expose exact topology scopes instead of guessing a
// parent from an axis. Arrange can target any subtree, not only the source path.
func (m *App) openPaneScopeMenu(owner paneMenuOwner, move bool) {
	if !owner.valid(m) {
		return
	}
	menu := &ui.ContextMenuState{Title: "Layout scope", Sections: []ui.ContextMenuSection{{SectionLabel: "Layout scope"}}}
	var nodes []*window.PaneNode
	if move {
		var visit func(*window.PaneNode)
		visit = func(n *window.PaneNode) {
			nodes = append(nodes, n)
			if n.Split != nil {
				visit(n.First)
				visit(n.Second)
			}
		}
		visit(m.Win.PaneRoot())
	} else {
		nodes = m.Win.PaneScopes(owner.group)
	}
	for _, n := range nodes {
		node, label := n.ID, m.paneScopeLabel(n, owner.group)
		var file string
		if n.Split == nil && n.Group != owner.group {
			file = m.paneMenuFile(n.Group)
		}
		menu.Sections[0].Items = append(menu.Sections[0].Items, ui.ContextMenuItem{Label: label, FilePath: file, Action: owner.action(m, func() {
			if m.Win.Pane(node) != nil {
				m.openPaneEdgeMenu(owner, node, label, move)
			}
		})})
	}
	m.openMenuFor(ui.Rect{}, menu)
}

func (m *App) openPaneEdgeMenu(owner paneMenuOwner, node uint64, label string, move bool) {
	menu := &ui.ContextMenuState{Title: label, Sections: []ui.ContextMenuSection{{SectionLabel: label}}}
	if n := m.Win.Pane(node); move && n != nil && n.Split == nil {
		group := n.Group
		menu.Sections[0].Items = append(menu.Sections[0].Items, ui.ContextMenuItem{Label: "Move into this pane", Action: owner.action(m, func() {
			if m.Win.Pane(node) != nil && m.Win.MoveTabToGroup(owner.tab, group, 0) {
				m.focusMainGroup(group)
				m.syncPaneWindows()
			}
		})})
	}
	for _, edge := range []struct{ label, edge string }{{"left", "left"}, {"right", "right"}, {"up", "top"}, {"down", "bottom"}} {
		dir, before := paneEdge(edge.edge)
		tab := window.TabID(0)
		verb := "Split "
		if move {
			tab, verb = owner.tab, "Move tab "
		}
		menu.Sections[0].Items = append(menu.Sections[0].Items, ui.ContextMenuItem{Label: verb + edge.label, Action: owner.action(m, func() {
			if m.Win.Pane(node) != nil {
				m.splitMainPane(node, dir, before, tab)
			}
		})})
	}
	m.openMenuFor(ui.Rect{}, menu)
}

func (m *App) mainPaneSummary() string {
	ids := m.Win.GroupIDs()
	if len(ids) < 2 {
		return ""
	}
	for i, id := range ids {
		if id == m.Win.ActiveGroup() {
			label := fmt.Sprintf("Pane %d/%d", i+1, len(ids))
			if m.panes.layout != nil && m.panes.layout.compact {
				label += " · compact"
			}
			return label
		}
	}
	return ""
}
