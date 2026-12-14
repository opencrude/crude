package viewmodel

import (
	"fmt"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/input"
	"crude/tui/rendering"
	"crude/tui/screens/imageviewer"
	"crude/tui/screens/markdownview"
	"crude/tui/screens/notebookview"
	"crude/tui/screens/sceneview"
	"crude/tui/screens/shellchat"
	"crude/tui/screens/shelleditor"
	"crude/tui/screens/shellinput"
	"crude/tui/screens/shelltabs"
	"crude/tui/surface"
	"crude/tui/ui"
	"crude/tui/window"
	"crude/workspace"
)

const mainPaneID ui.ComponentID = "main-panes"

// Window owns topology, membership and selection. This tree retains only the
// corresponding controls and geometry; changing focus never clones a resource.
type mainPaneLayout struct {
	ui.Base
	app            *App
	groups         map[window.GroupID]*mainPaneGroup
	views          map[window.TabID]*mainPaneView
	agentViews     map[string]*mainPaneView
	dividers       map[uint64]*ui.SplitDivider
	activeDividers []*ui.SplitDivider
	children       []ui.Component
	placements     map[window.GroupID]ui.Rect
	drop           *paneDrop
	drag           *paneDrag
	// dragAt is the pointer of the tab drag in screen cells, for its ghost.
	dragAt          [2]int
	windows         map[window.GroupID]*paneWindow
	compact         bool
	initialChatUsed bool
}

type panePart struct {
	component ui.Component
	rect      ui.Rect
}

type mainPaneGroup struct {
	ui.Base
	id                        window.GroupID
	tabs                      *shelltabs.Screen
	empty                     *emptyMainPane
	parts                     []panePart
	children                  []ui.Component
	body                      ui.Rect // screen coordinates, shared by drop preview and input policy
	screenX, screenY          int     // screen origin of the group's bounds
	chat, input, editor, deck ui.Rect
	view                      *mainPaneView
}

type mainPaneView struct {
	chat                         *shellchat.Screen
	input                        *shellinput.Screen
	editor                       *shelleditor.Screen
	diskBar                      *ui.NoticeBar
	planBar                      *ui.NoticeBar
	image                        *imageviewer.Screen
	imageState                   paneImageViewState
	markdown                     *markdownview.Screen // a Markdown file's editor tab
	notebook                     *notebookview.Screen // a Jupyter notebook's editor tab
	notebookSource               bool                 // the notebook tab shows its JSON text
	notebookRevision             uint64               // the editor revision the notebook shows
	scene                        *sceneview.Screen    // a 3D model tab
	modelResources               []string             // the files that a model tab's model refers to
	modelReload                  uint64               // the newest reload request of a model tab
	deck                         *deckMount
	reflowContentW, reflowInnerW int
	chatSource, chatGeneration   uint64
	chatFrame                    int
}

func (m *App) ensureMainPanes() *mainPaneLayout {
	if m.panes.layout == nil {
		m.panes.layout = &mainPaneLayout{
			Base: ui.NewBase(mainPaneID), app: m,
			groups:     make(map[window.GroupID]*mainPaneGroup),
			views:      make(map[window.TabID]*mainPaneView),
			agentViews: make(map[string]*mainPaneView),
			dividers:   make(map[uint64]*ui.SplitDivider),
			placements: make(map[window.GroupID]ui.Rect),
		}
	}
	return m.panes.layout
}

func (p *mainPaneLayout) group(id window.GroupID) *mainPaneGroup {
	if g := p.groups[id]; g != nil {
		return g
	}
	base := ui.ComponentID(fmt.Sprintf("main-panes/group-%d", id))
	tabs := shelltabs.NewWithID(p.app.Theme, ui.NewID(base, "tabs"))
	if len(p.groups) == 0 {
		tabs = p.app.panes.tabs
	}
	tabs.SetNewButton(true)
	tabs.SetDraggable(true)
	tabs.SetTooltipFunc(p.app.tabTooltip)
	tabs.SetIconFunc(p.app.tabIcon)
	tabs.SetStatusFunc(p.app.tabStatus)
	g := &mainPaneGroup{Base: ui.NewBase(base), id: id, tabs: tabs, empty: newEmptyMainPane(ui.NewID(base, "empty"), id)}
	p.groups[id] = g
	return g
}

func (p *mainPaneLayout) view(tab *window.Tab) *mainPaneView {
	if tab == nil {
		return nil
	}
	if v := p.views[tab.ID]; v != nil {
		return v
	}
	base := ui.ComponentID(fmt.Sprintf("main-panes/view-%d", tab.ID))
	v := &mainPaneView{}
	if p.app.isAgentTabTitle(tab.Title) {
		agentID := p.app.agentIDFromTabTitle(tab.Title)
		v = p.agentView(agentID)
	} else if p.app.isEditorTabTitle(tab.Title) {
		first := true
		for _, old := range p.views {
			if old.editor != nil {
				first = false
				break
			}
		}
		if first {
			v.editor = p.app.editor.screen
		} else {
			v.editor = shelleditor.NewWithID(p.app.Theme, ui.NewID(base, "editor"))
		}
		v.editor.Bind(p.app.editorForTab(tab.ID))
		p.syncDocumentPreview(tab, v, p.app.editorForTab(tab.ID), false)
	}
	p.views[tab.ID] = v
	return v
}

// agentView is retained by agent identity, so a tab and a window of the same
// agent share one chat, composer and deck.
func (p *mainPaneLayout) agentView(agentID string) *mainPaneView {
	if v := p.agentViews[agentID]; v != nil {
		return v
	}
	base := ui.ComponentID("main-panes/agent-" + agentID)
	v := &mainPaneView{}
	first := !p.initialChatUsed
	if first {
		p.initialChatUsed = true
		v.chat, v.input = p.app.chat.screen, p.app.composer.screen
	} else {
		v.chat = shellchat.NewWithID(p.app.Theme, ui.NewID(base, "chat"))
		v.input = shellinput.NewWithID(p.app.Theme, ui.NewID(base, "input"))
	}
	v.chat.SetClipboardCopy(p.app.clipboardCopyCommand)
	v.deck = newDeckMount(p.app)
	v.deck.Base = ui.NewBase(ui.NewID(base, "deck"))
	_, v.deck.projection = p.app.sessionProjectionForAgent(agentID)
	if node := p.app.ws.AgentMgr().Node(agentID); node != nil && node.State != nil && node.State.Completed {
		v.chat.ScrollModel().SetAutoScroll(false)
		v.chat.ScrollModel().ScrollTo(0)
	}
	p.agentViews[agentID] = v
	return v
}

// bindMainPaneFocus publishes aliases for existing keyboard/action consumers.
// No active session or editor is ever changed while preparing other panes.
func (m *App) bindMainPaneFocus() {
	if m.Win == nil {
		return
	}
	p := m.ensureMainPanes()
	g := p.group(m.Win.ActiveGroup())
	m.panes.tabs = g.tabs
	if v := p.view(m.Win.ActiveTab()); v != nil {
		if v.chat != nil {
			m.chat.screen, m.composer.screen = v.chat, v.input
		}
		if v.editor != nil {
			m.editor.screen = v.editor
		}
	}
}

// mainPaneBounds supplies the same docked geometry to layout and the image
// loader so compact panes do not keep hidden selections pinned.
func (m *App) mainPaneBounds() ui.Rect {
	frame := m.frameInsets()
	left := frame.Left + m.activityChromeWidth()
	if m.sidebarHostVisible() {
		left += m.sidebarPanelWidth() + 1
	}
	top := m.shellTopRow()
	return ui.Rect{
		X: left, Y: top, W: max(0, m.width-frame.Right-left),
		H: max(0, m.height-m.chromeBottomRows()-m.termDockHeightClamped()-top),
	}
}

func compactPaneLayout(root *window.PaneNode, r ui.Rect) bool {
	if root == nil || root.Split == nil {
		return false
	}
	w, h := paneMinimum(root)
	return r.W < w || r.H < h
}

func (p *mainPaneLayout) resolve(r ui.Rect) {
	p.SetBounds(r)
	clear(p.placements)
	clear(p.activeDividers)
	p.activeDividers = p.activeDividers[:0]
	root := p.app.Win.PaneRoot()
	p.compact = compactPaneLayout(root, r)
	if p.compact {
		p.placements[p.app.Win.ActiveGroup()] = ui.Rect{W: r.W, H: r.H}
		return
	}
	var walk func(*window.PaneNode, ui.Rect)
	walk = func(n *window.PaneNode, rect ui.Rect) {
		if n == nil {
			return
		}
		if n.Split == nil {
			p.placements[n.Group] = rect
			return
		}
		divider := p.dividers[n.ID]
		if divider == nil {
			divider = ui.NewSplitDivider(ui.ComponentID(fmt.Sprintf("main-panes/divider-%d", n.ID)), n.Split)
			p.dividers[n.ID] = divider
		}
		divider.SetTokens(p.app.rootHost.Tokens())
		setPaneSplitMinimums(n)
		a, b := divider.LayoutSplit(ui.LayoutContext{}, rect)
		p.activeDividers = append(p.activeDividers, divider)
		walk(n.First, a)
		walk(n.Second, b)
	}
	walk(root, ui.Rect{W: r.W, H: r.H})
}

// setPaneSplitMinimums keeps nested minimums identical in actual and prospective layouts.
func setPaneSplitMinimums(n *window.PaneNode) {
	fw, fh := paneMinimum(n.First)
	sw, sh := paneMinimum(n.Second)
	if n.Split.Dir() == ui.Vertical {
		n.Split.SetMinSizes(fh, sh)
	} else {
		n.Split.SetMinSizes(fw, sw)
	}
}

func paneGroupRect(n *window.PaneNode, group window.GroupID, r ui.Rect) ui.Rect {
	if n == nil {
		return ui.Rect{}
	}
	if n.Split == nil {
		if n.Group == group {
			return r
		}
		return ui.Rect{}
	}
	setPaneSplitMinimums(n)
	a, _, b := n.Split.ResolveRects(r)
	if found := paneGroupRect(n.First, group, a); !found.Empty() {
		return found
	}
	return paneGroupRect(n.Second, group, b)
}

func paneNodeRect(n *window.PaneNode, id uint64, r ui.Rect) ui.Rect {
	if n == nil {
		return ui.Rect{}
	}
	if n.ID == id {
		return r
	}
	if n.Split == nil {
		return ui.Rect{}
	}
	setPaneSplitMinimums(n)
	a, _, b := n.Split.ResolveRects(r)
	if found := paneNodeRect(n.First, id, a); !found.Empty() {
		return found
	}
	return paneNodeRect(n.Second, id, b)
}

func paneMinimum(n *window.PaneNode) (int, int) {
	if n == nil || n.Split == nil {
		return 24, 7
	}
	aw, ah := paneMinimum(n.First)
	bw, bh := paneMinimum(n.Second)
	if n.Split.Dir() == ui.Horizontal {
		return aw + bw + 1, max(ah, bh)
	}
	return max(aw, bw), ah + bh + 1
}

func (p *mainPaneLayout) configure() {
	m := p.app
	p.children = p.children[:0]
	for _, id := range m.Win.GroupIDs() {
		g := p.group(id)
		r, visible := p.placements[id]
		if !visible {
			continue
		}
		p.configureGroup(g, r, p.Bounds().X+r.X, p.Bounds().Y+r.Y)
		p.children = append(p.children, g)
	}
	for _, d := range p.activeDividers {
		p.children = append(p.children, d)
	}
	// A close must release retained rendering references, not retain documents
	// through an unreachable pane cache until the workspace next switches.
	for id, v := range p.views {
		if m.Win.IndexOf(id) < 0 {
			if v.markdown != nil {
				v.markdown.Close()
			}
			if v.scene != nil {
				v.scene.Close()
			}
			if v.notebook != nil {
				v.notebook.Close()
			}
			delete(p.views, id)
		}
	}
	for id := range p.groups {
		if !m.Win.HasGroup(id) {
			delete(p.groups, id)
		}
	}
	for id := range p.dividers {
		if !paneHasNode(m.Win.PaneRoot(), id) {
			delete(p.dividers, id)
		}
	}
}

// configureGroup binds one group's tab strip and active content. r is the
// group's parent-local bounds; (x, y) is its screen origin, which docked
// groups take from the split layout and window groups from their window.
func (p *mainPaneLayout) configureGroup(g *mainPaneGroup, r ui.Rect, x, y int) {
	m, id := p.app, g.id
	g.screenX, g.screenY = x, y
	g.SetBounds(r)
	g.parts, g.children = g.parts[:0], g.children[:0]
	g.chat, g.input, g.editor, g.deck = ui.Rect{}, ui.Rect{}, ui.Rect{}, ui.Rect{}
	tab := m.Win.GroupActiveTab(id)
	activeID := window.TabID(0)
	if tab != nil {
		activeID = tab.ID
	}
	g.tabs.SetProjectionFromTabs(m.Win.GroupTabs(id), activeID, id == m.Win.ActiveGroup() && m.focusTarget() == FocusTabBar)
	if m.rootHost.Hovered() != g.tabs.TabsControl().ID() {
		g.tabs.TabsControl().SyncHover(-1)
	}
	g.tabs.SetTokens(m.rootHost.Tokens())
	tabH := 0
	// A window's title row already names its tab; a strip appears only once
	// the window holds several tabs to choose between.
	stripVisible := m.tabBarVisible()
	if m.Win.IsFloating(id) {
		stripVisible = !m.isSettingsWindow(id) && m.Win.GroupTabCount(id) > 1 && m.Win.Layout() == window.TabHorizontal
	}
	if stripVisible {
		tabH = min(ui.StripHeight, r.H)
		g.add(g.tabs, ui.Rect{W: r.W, H: tabH})
	}
	body := ui.Rect{Y: tabH, W: r.W, H: max(0, r.H-tabH)}
	g.body = g.screen(body)
	g.view = p.view(tab)
	switch {
	case tab == nil && !m.Win.IsFloating(id) && m.mainAreaEmpty() && m.launcher.screen != nil:
		pad, inner := ui.ContentInset(body.W, m.Theme.Spacing.PadLR)
		if m.phoneChrome() {
			pad, inner = 0, body.W // a phone has no column to spare
		}
		if inner >= 20 && body.H >= 3 {
			g.add(m.launcher.screen, ui.Rect{X: pad, Y: body.Y, W: inner, H: body.H})
		}
	case tab == nil:
		g.empty.SetTokens(m.rootHost.Tokens())
		g.empty.compact = p.compact
		g.add(g.empty, body)
	case tab.Resource.Kind == window.ResourceSettings:
		if page := m.settings.tabs[tab.ID]; page != nil {
			page.SetTokens(m.rootHost.Tokens())
			windowed := m.isSettingsWindow(id)
			page.SetWindowNavigation(windowed && !ui.CompactWidth(body.W))
			if windowed {
				body = m.addSettingsWindowControls(g, body, page.Model().Page())
			}
			g.add(page, body)
		}
	case tab.Resource.Kind == window.ResourcePanel:
		if content := m.terminals.dock.Panel(tab.Resource.ID); content != nil && m.panes.placementOf(tab.Resource.ID) == placeTab {
			g.add(content, body)
		}
	case isImageTab(tab):
		if g.view != nil && g.view.image != nil {
			g.view.image.SetTokens(m.rootHost.Tokens())
			g.add(g.view.image, body)
		}
	case isModelTab(tab):
		if g.view != nil && g.view.scene != nil {
			g.view.scene.SetTokens(m.rootHost.Tokens())
			g.add(g.view.scene, body)
		}
	case m.isEditorTabTitle(tab.Title):
		ed := m.editorForTab(tab.ID)
		g.view.editor.Bind(ed)
		editorRect := body
		if bar := m.editorDiskBar(g.view, tab.ID, ed); bar != nil && body.H > 2 {
			bar.SetTokens(m.rootHost.Tokens())
			g.add(bar, ui.Rect{Y: body.Y, W: body.W, H: 1})
			editorRect.Y, editorRect.H = body.Y+1, body.H-1
		}
		if bar := m.planReviewChrome(g.view, tab.ID, ed, body.W); bar != nil && editorRect.H > 2 {
			bar.SetTokens(m.rootHost.Tokens())
			g.add(bar, ui.Rect{Y: editorRect.Y, W: body.W, H: 1})
			editorRect.Y, editorRect.H = editorRect.Y+1, editorRect.H-1
		}
		if g.view.notebook != nil && !g.view.notebookSource {
			m.configureNotebook(g, g.view.notebook, ed, editorRect)
			break
		}
		if g.view.markdown != nil {
			m.configureMarkdown(g, g.view.markdown, ed, editorRect)
			break
		}
		g.add(g.view.editor, editorRect)
		g.editor = g.screen(editorRect)
	case m.isAgentTabTitle(tab.Title):
		p.configureAgent(g, tab, body)
	case tab.Resource.Kind == window.ResourceGitReview:
		if view := m.git.reviews[tab.ID]; view != nil {
			g.add(view.screen, body)
		}
	case tab.Resource.Kind == window.ResourceLocalDiff:
		if view := m.comparison.localDiffs[tab.ID]; view != nil {
			g.add(view.screen, body)
		}
	}
}

func paneHasNode(n *window.PaneNode, id uint64) bool {
	return n != nil && (n.ID == id || paneHasNode(n.First, id) || paneHasNode(n.Second, id))
}

func paneHasGroup(n *window.PaneNode, id window.GroupID) bool {
	return n != nil && (n.Group == id || paneHasGroup(n.First, id) || paneHasGroup(n.Second, id))
}

func (p *mainPaneLayout) configureAgent(g *mainPaneGroup, tab *window.Tab, body ui.Rect) {
	m, v := p.app, g.view
	id := m.agentIDFromTabTitle(tab.Title)
	node := m.ws.AgentMgr().Node(id)
	if node == nil {
		return
	}
	sess, proj := m.sessionProjectionForAgent(id)
	v.deck.projection = proj
	model := m.paneComposer(sess)
	inputH, inputW, inset := 0, body.W, 0
	phone := m.phoneChrome() && id == m.activeAgentTabID()
	if (node.State == nil || !node.State.Completed) && model != nil && (sess == nil || p.ownsSessionComposer(g.id, sess)) {
		if phone {
			inset, inputW = ui.ContentInset(body.W, 1)
		}
		model.SetPhoneComposer(phone)
		inputH = min(model.ShellHeight(inputW), max(0, body.H/3))
	}
	deckH := 0
	// Session decks have one exact owner even when root and child are both
	// visible. Prefer the focused family member, otherwise its first pane.
	if proj != nil && proj.deck.IsOpen() && p.ownsSessionChrome(g.id, sess) {
		deckH = proj.deck.PreferredHeight(body.W, max(0, body.H-inputH-1))
	}
	chatH := max(0, body.H-inputH-deckH)
	chatRect := ui.Rect{Y: body.Y, W: body.W, H: chatH}
	g.chat = g.screen(chatRect)
	g.add(v.chat, chatRect)
	if deckH > 0 {
		r := ui.Rect{Y: body.Y + chatH, W: body.W, H: deckH}
		g.add(v.deck, r)
		g.deck = g.screen(r)
	}
	if inputH > 0 {
		model.SetSpinFrame(m.SpinFrame)
		v.input.Bind(model)
		var action, target string
		if phone && !m.termDockOwnsKeys() && !m.sessionDeckCapturesInput() {
			primary := m.compactPrimary()
			action, target = primary.Action, primary.TargetID
		}
		if v.input.SetPhoneAction(phone, action, target) {
			m.rootHost.MarkComponentPaint(v.input.ID())
		}
		steering, blocking, parked := m.composerRunMode(node)
		v.input.SetHint(workspace.AgentDisplayLabel(node), steering, blocking || parked && !node.IsOrchestrator())
		v.input.SetWidth(inputW)
		r := ui.Rect{X: inset, Y: body.Y + chatH + deckH, W: inputW, H: inputH}
		g.add(v.input, r)
		g.input = g.screen(r)
	}
}

func (p *mainPaneLayout) ownsSessionChrome(group window.GroupID, sess *workspace.Session) bool {
	if sess == nil {
		return false
	}
	m := p.app
	if active := m.Win.ActiveTab(); active != nil && m.isAgentTabTitle(active.Title) {
		owner, _ := m.sessionProjectionForAgent(m.agentIDFromTabTitle(active.Title))
		if owner == sess {
			return group == m.Win.ActiveGroup()
		}
	}
	for _, id := range m.Win.AllGroupIDs() {
		tab := m.Win.GroupActiveTab(id)
		if tab == nil || !m.isAgentTabTitle(tab.Title) {
			continue
		}
		owner, _ := m.sessionProjectionForAgent(m.agentIDFromTabTitle(tab.Title))
		if owner == sess {
			return group == id
		}
	}
	return false
}

func (p *mainPaneLayout) ownsSessionComposer(group window.GroupID, sess *workspace.Session) bool {
	m := p.app
	eligible := func(id window.GroupID) bool {
		tab := m.Win.GroupActiveTab(id)
		if tab == nil || !m.isAgentTabTitle(tab.Title) {
			return false
		}
		agent := m.agentIDFromTabTitle(tab.Title)
		node := m.ws.AgentMgr().Node(agent)
		if node == nil || node.State != nil && node.State.Completed {
			return false
		}
		owner, _ := m.sessionProjectionForAgent(agent)
		return owner == sess
	}
	if eligible(m.Win.ActiveGroup()) {
		return group == m.Win.ActiveGroup()
	}
	for _, id := range m.Win.AllGroupIDs() {
		if eligible(id) {
			return group == id
		}
	}
	return false
}

func (p *mainPaneLayout) configureMessages() {
	for _, id := range p.app.Win.AllGroupIDs() {
		if _, docked := p.placements[id]; !docked && p.windows[id] == nil {
			continue
		}
		g := p.groups[id]
		if g != nil && g.view != nil && g.view.chat != nil && !g.chat.Empty() {
			tab := p.app.Win.GroupActiveTab(id)
			if tab != nil {
				p.app.configurePaneChat(p.app.agentIDFromTabTitle(tab.Title), g.view, g.chat)
			}
		}
	}
}

func (p *mainPaneLayout) SetTokens(t *ui.TokenSet) {
	// Include unmounted retained tabs. Reopening a warm view must never revive
	// old colors, while geometry/scroll remain owned by that same view.
	for _, g := range p.groups {
		g.tabs.SetTheme(p.app.Theme)
		g.tabs.SetTokens(t)
		g.empty.SetTokens(t)
	}
	for _, v := range p.views {
		if v.chat != nil {
			v.chat.SetTheme(p.app.Theme)
			v.chat.SetTokens(t)
		}
		if v.input != nil {
			v.input.SetTheme(p.app.Theme)
			v.input.SetTokens(t)
		}
		if v.editor != nil {
			v.editor.SetTheme(p.app.Theme)
			v.editor.SetTokens(t)
		}
		if v.image != nil {
			v.image.SetTokens(t)
		}
		if v.scene != nil {
			v.scene.SetTokens(t)
		}
		if v.markdown != nil {
			v.markdown.SetTheme(p.app.Theme)
			v.markdown.SetTokens(t)
		}
		if v.notebook != nil {
			v.notebook.SetTheme(p.app.Theme)
			v.notebook.SetTokens(t)
		}
	}
	for _, v := range p.agentViews {
		v.chat.SetTheme(p.app.Theme)
		v.input.SetTheme(p.app.Theme)
	}
}

func (m *App) paneComposer(sess *workspace.Session) *input.Model {
	if sess == nil {
		return &m.composer.input
	}
	return m.draftModel(sess.SessionID)
}

func (g *mainPaneGroup) add(c ui.Component, r ui.Rect) {
	if c == nil || r.Empty() {
		return
	}
	g.parts = append(g.parts, panePart{c, r})
	g.children = append(g.children, c)
}

// screen converts a group-local rect to screen coordinates.
func (g *mainPaneGroup) screen(child ui.Rect) ui.Rect {
	child.X += g.screenX
	child.Y += g.screenY
	return child
}
func (p *mainPaneLayout) Children() []ui.Component { return p.children }
func (p *mainPaneLayout) Measure(_ ui.LayoutContext, c ui.Constraints) ui.Size {
	return c.ClampSize(ui.Size{W: c.MaxW, H: c.MaxH})
}
func (p *mainPaneLayout) Layout(ctx ui.LayoutContext, r ui.Rect) {
	p.SetBounds(r)
	for _, c := range p.children {
		c.Layout(ctx, c.Bounds())
	}
}
func (*mainPaneLayout) Paint(*surface.CellBuffer, int, int, ui.PaintContext) {}
func (*mainPaneLayout) Handle(ui.EventContext, ui.Event) ui.EventResult      { return ui.EventResult{} }
func (*mainPaneLayout) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleGroup, Label: "Main view panes"}
}
func (g *mainPaneGroup) Children() []ui.Component { return g.children }
func (g *mainPaneGroup) Measure(_ ui.LayoutContext, c ui.Constraints) ui.Size {
	return c.ClampSize(ui.Size{W: c.MaxW, H: c.MaxH})
}
func (g *mainPaneGroup) Layout(ctx ui.LayoutContext, r ui.Rect) {
	g.SetBounds(r)
	for _, part := range g.parts {
		part.component.Layout(ctx, part.rect)
	}
}
func (*mainPaneGroup) Paint(*surface.CellBuffer, int, int, ui.PaintContext) {}
func (*mainPaneGroup) Handle(ui.EventContext, ui.Event) ui.EventResult      { return ui.EventResult{} }
func (g *mainPaneGroup) HandleAction(_ ui.EventContext, a ui.Action) ui.EventResult {
	if a.ID == "tabs.new" || a.ID == "tabs.new-buffer" {
		a.Payload = g.id
	}
	return ui.EventResult{Handled: true, Action: &a}
}
func (*mainPaneGroup) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleGroup, Label: "Tab group"}
}

type emptyMainPane struct {
	ui.Base
	group     window.GroupID
	tokens    *ui.TokenSet
	selection int
	hover     int
	compact   bool
	buttons   [3]*ui.Button
}

func newEmptyMainPane(id ui.ComponentID, group window.GroupID) *emptyMainPane {
	e := &emptyMainPane{Base: ui.NewBase(id), group: group, hover: -1}
	e.buttons[0] = ui.NewButton(ui.NewID(id, "session"), "New Session", "pane.new-session")
	e.buttons[1] = ui.NewButton(ui.NewID(id, "file"), "Open File", "pane.open-file")
	e.buttons[2] = ui.NewButton(ui.NewID(id, "close"), "Close Pane", "pane.close")
	return e
}
func (e *emptyMainPane) SetTokens(t *ui.TokenSet) {
	e.tokens = t
	for _, b := range e.buttons {
		b.SetTokens(t)
		b.SetVariant(ui.VariantSecondary)
		b.SetSurfaceBackground(t.Color(ui.ColorBg))
	}
}
func (e *emptyMainPane) Measure(_ ui.LayoutContext, c ui.Constraints) ui.Size {
	return c.ClampSize(ui.Size{W: c.MaxW, H: c.MaxH})
}
func (e *emptyMainPane) Layout(ctx ui.LayoutContext, r ui.Rect) {
	e.SetBounds(r)
	y := 0
	if r.H > len(e.buttons) {
		y = 1 + max(0, (r.H-6)/2)
	}
	for i, b := range e.buttons {
		b.Layout(ctx, ui.Rect{X: max(0, (r.W-19)/2), Y: y + i, W: min(19, r.W), H: min(1, max(0, r.H-y-i))})
	}
}
func (e *emptyMainPane) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	r := e.Bounds()
	if r.Empty() || e.tokens == nil {
		return
	}
	bg := e.tokens.Color(ui.ColorBg)
	ui.FillRect(buf, ox, oy, r, cell.BlankCell(bg))
	title := "Empty pane"
	if e.compact {
		title = "Empty pane · compact layout"
	}
	title = rendering.TruncateVisual(title, r.W, "")
	y := e.buttons[0].Bounds().Y
	if y > 0 {
		buf.WriteString(ox+r.X+max(0, (r.W-rendering.VisibleWidth(title))/2), oy+r.Y+y-1, title, e.tokens.Color(ui.ColorMuted), bg, 0)
	}
	for i, b := range e.buttons {
		c := ctx
		c.Focused = ctx.Focused && i == e.selection
		c.Hovered = ctx.Hovered && e.hover == i
		b.Paint(buf, ox+r.X, oy+r.Y, c)
	}
	if r.H >= 8 {
		hint := rendering.TruncateVisual("N session · O file · Tab choose", r.W, "")
		buf.WriteString(ox+r.X+max(0, (r.W-rendering.VisibleWidth(hint))/2), oy+r.Y+y+len(e.buttons)+1, hint, e.tokens.Color(ui.ColorMuted), bg, 0)
	}
}
func (e *emptyMainPane) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if evt.Kind == ui.EventMouseMotion {
		e.hover = -1
		for i, b := range e.buttons {
			if b.Bounds().Contains(ctx.LocalX, ctx.LocalY) {
				e.hover = i
				break
			}
		}
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
	}
	if evt.Kind == ui.EventMouseClick && evt.MouseClick.Button == tea.MouseLeft {
		for i, b := range e.buttons {
			if b.Bounds().Contains(ctx.LocalX, ctx.LocalY) {
				e.selection = i
				return e.handleButton(ctx, evt)
			}
		}
	}
	if evt.Kind == ui.EventKey {
		switch evt.Key.String() {
		case "tab", "down", "right":
			e.selection = (e.selection + 1) % len(e.buttons)
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
		case "shift+tab", "up", "left":
			e.selection = (e.selection + len(e.buttons) - 1) % len(e.buttons)
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
		case "n":
			e.selection = 0
			return ui.EventResult{Handled: true, Action: &ui.Action{ID: "pane.new-session", Payload: e.group}}
		case "o":
			e.selection = 1
			return ui.EventResult{Handled: true, Action: &ui.Action{ID: "pane.open-file", Payload: e.group}}
		case "enter", "space":
		default:
			return ui.EventResult{}
		}
		return e.handleButton(ctx, evt)
	}
	return ui.EventResult{}
}
func (e *emptyMainPane) handleButton(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	res := e.buttons[e.selection].Handle(ctx, evt)
	if res.Action != nil {
		res.Action.Payload = e.group
	}
	return res
}
func (*emptyMainPane) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleGroup, Label: "Empty pane: New Session, Open File, or Close Pane"}
}
