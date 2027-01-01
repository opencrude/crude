package viewmodel

import (
	"fmt"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/input"
	"crude/tui/rendering"
	"crude/tui/screens/imageviewer"
	"crude/tui/screens/largeview"
	"crude/tui/screens/markdownview"
	"crude/tui/screens/notebookview"
	"crude/tui/screens/pdfview"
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
	dock      int // the margin of a workspace surface (LayoutContext.DockInset)
}

type mainPaneGroup struct {
	ui.Base
	id                        window.GroupID
	tabs                      *shelltabs.Screen
	empty                     *emptyMainPane
	restore                   *paneAgentPicker
	parts                     []panePart
	children                  []ui.Component
	body                      ui.Rect // screen coordinates, shared by drop preview and input policy
	screenX, screenY          int     // screen origin of the group's bounds
	chat, input, editor, deck ui.Rect
	find                      ui.Rect // the rows of the Find strip, in screen coordinates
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
	pdf                          *pdfview.Screen      // a PDF tab
	large                        *largeview.Screen    // a text file too large for the editor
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
	top := m.shellTopRow() + m.phoneFindRows()
	return ui.Rect{
		X: left, Y: top, W: max(0, m.width-frame.Right-m.frameGap()-left-m.detailsSpace(left)),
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
			if v.pdf != nil {
				v.pdf.Close()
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
	g.find = ui.Rect{}
	if rows := m.findStripRows(id, body.W); rows > 0 {
		g.find = g.screen(ui.Rect{Y: body.Y, W: body.W, H: rows})
		if rows < body.H { // a very short pane shows the strip over its document
			body.Y, body.H = body.Y+rows, body.H-rows
		}
	}
	g.body = g.screen(body)
	g.view = p.view(tab)
	if tab != nil || m.mainAreaEmpty() {
		g.restore = nil
	}
	switch {
	case g.restore != nil:
		m.configurePaneRestore(g, body)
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
		g.empty.picture = m.emptyPanePicture(body)
		g.empty.SetShortcuts(m.menuShortcut("pane.new-session"), m.menuShortcut("pane.open-file"), m.menuShortcut("file.close"))
		g.add(g.empty, body)
	case tab.Resource.Kind == window.ResourceSettings:
		if page := m.settings.tabs[tab.ID]; page != nil {
			page.SetTokens(m.settingsTokens(id))
			windowed := m.isSettingsWindow(id)
			page.SetWindowNavigation(windowed, !ui.CompactWidth(body.W))
			if windowed {
				body = m.addSettingsWindowControls(g, body, page.Model().Page())
			}
			g.add(page, body)
		}
	case tab.Resource.Kind == window.ResourcePanel:
		if content := m.terminals.dock.Panel(tab.Resource.ID); content != nil && m.panes.placementOf(tab.Resource.ID) == placeTab {
			// The surface has the margins that the bottom panel gives it.
			pad, inner := ui.ContentInset(body.W, m.Theme.Spacing.PadLR)
			body.X, body.W = body.X+pad, inner
			g.add(content, body)
			if n := len(g.parts); n > 0 {
				g.parts[n-1].dock = pad
			}
		}
	case isImageTab(tab):
		if g.view != nil && g.view.image != nil {
			g.view.image.SetTokens(m.rootHost.Tokens())
			g.add(g.view.image, body)
		}
	case isLargeTab(tab):
		if g.view != nil && g.view.large != nil {
			m.configureLarge(g, g.view.large, tab.Resource.ID, body)
		}
	case isModelTab(tab):
		if g.view != nil && g.view.scene != nil {
			g.view.scene.SetTabTitle(tab.DisplayTitle)
			g.view.scene.SetTokens(m.rootHost.Tokens())
			g.add(g.view.scene, body)
		}
	case isPDFTab(tab):
		if g.view != nil && g.view.pdf != nil {
			g.view.pdf.SetTokens(m.rootHost.Tokens())
			g.add(g.view.pdf, body)
		}
	case m.isEditorTabTitle(tab.Title):
		ed := m.editorForTab(tab.ID)
		g.view.editor.Bind(ed)
		editorRect := body
		addBar := func(bar *ui.NoticeBar) {
			if bar == nil || editorRect.H < 2 {
				return
			}
			bar.SetTokens(m.rootHost.Tokens())
			h := bar.Measure(ui.LayoutContext{}, ui.Constraints{MaxW: body.W, MaxH: editorRect.H - 1}).H
			g.add(bar, ui.Rect{Y: editorRect.Y, W: body.W, H: h})
			editorRect.Y, editorRect.H = editorRect.Y+h, editorRect.H-h
		}
		addBar(m.editorDiskBar(g.view, tab.ID, ed))
		addBar(m.planReviewChrome(g.view, tab.ID, ed, body.W))
		if g.view.notebook != nil && !g.view.notebookSource {
			m.configureNotebook(g, g.view.notebook, ed, editorRect)
			break
		}
		if g.view.markdown != nil {
			m.configureMarkdown(g, g.view.markdown, ed, editorRect)
			break
		}
		if m.phoneChrome() && editorRect.H > phoneShortGrid {
			editorRect.Y, editorRect.H = editorRect.Y+1, editorRect.H-1 // the first line does not touch the app bar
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
	m.addGuestNote(g, tab)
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
	inputH, inputW := 0, body.W
	line := m.voiceLine(id)
	showDeck := proj != nil && proj.deck.IsOpen() && p.ownsSessionChrome(g.id, sess)
	active := id == m.activeAgentTabID()
	phone := m.phoneChrome() && active
	// A keyboard over a sideways phone can leave three rows or fewer. The
	// person types or speaks then, so the composer gets them, as one line. It is
	// one line too where half of the rows, its most, cannot hold the field.
	strip := phone && body.H > 0 && (body.H <= phoneStripRows || body.H/2 < phoneFieldRows)
	field := phone && !strip
	var action, target string
	if active && (phone || !m.compactShell() || m.voiceConversation(id)) && !m.termDockOwnsKeys() && !m.sessionDeckCapturesInput() {
		primary := m.compactPrimary()
		if field || primary.Action == "phone.send" || isVoiceButton(primary.Action) {
			action, target = primary.Action, primary.TargetID
		}
		if strip && line.Active && (body.H < phoneStripRows || model != nil && model.HasDraftText()) {
			action, target = voiceFooterAction, m.voiceTarget() // one place: End, and Enter sends
		}
	}
	if (node.State == nil || !node.State.Completed) && model != nil && (sess == nil || p.ownsSessionComposer(g.id, sess)) {
		model.SetPhoneComposer(field)
		model.SetBare(strip && body.H == 1)
		model.SetInlineSend(strip || !m.compactShell())
		// A pane above a tall bottom panel keeps the rule and one line of text.
		limit := body.H / 3
		if body.H > 2 {
			limit = max(limit, 2)
		}
		if strip {
			limit = body.H
		} else if phone {
			// The phone field has four rows of chrome; it grows to six
			// lines of text, up to half the screen, then scrolls.
			limit = body.H / 2
		}
		if model.SlashActive() && !showDeck {
			// Let short panes show adjacent commands without crowding a session deck.
			limit = body.H / 2
		}
		inputH = min(model.ShellHeight(inputW), max(0, limit))
		if rows := shellinput.VoiceRows(field, line, model.ShellHeight(inputW)); rows > inputH && !model.HasDraftText() {
			inputH = max(inputH, min(rows, limit))
		}
	}
	deckH := 0
	// Session decks have one exact owner even when root and child are both
	// visible. Prefer the focused family member, otherwise its first pane.
	if showDeck {
		proj.deck.SetPhone(phone)
		if panel := proj.deck.Active(); panel != nil && panel.PhonePage && (phone || proj.deckFocused && ui.CompactWidth(body.W)) {
			// A focused settings page takes the narrow pane. Keep the same
			// composer and transcript owners for Back, Cancel and resize.
			inputH, deckH = 0, body.H
		} else {
			limit := max(0, body.H-inputH-1)
			if panel != nil && panel.ID == sessionBackgroundJobsPanelID {
				minimum := 3 // top rule, heading and one whole command
				if proj.deck.Count() > 1 {
					minimum += ui.StripHeight
				}
				limit = min(body.H-inputH-shellchat.ActivityHeight, max(minimum, body.H/2))
				if limit < minimum {
					limit = 0
				}
			}
			deckH = proj.deck.PreferredHeight(body.W, limit)
			if want := proj.deck.PreferredHeight(body.W, body.H); m.phoneSideways() && want > deckH {
				// A phone on its side is too short for a request and the
				// message field: the question must show before its answer.
				inputH, deckH = 0, want
			}
		}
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
		if v.input.SetComposerAction(field, action, target) {
			m.rootHost.MarkComponentPaint(v.input.ID())
		}
		if v.input.SetAttach(field && m.viewer.hosted != nil && m.viewer.hosted.CanPickFiles()) {
			m.rootHost.MarkLayout()
		}
		steering, blocking, parked := m.composerRunMode(node)
		v.input.SetFinger(m.phoneChrome())
		v.input.SetHint(workspace.AgentDisplayLabel(node), steering, blocking || parked && !node.IsOrchestrator(), m.menuShortcut("file.attach"))
		if v.input.SetVoice(line) {
			m.rootHost.MarkComponentPaint(v.input.ID())
		}
		v.input.SetWidth(inputW)
		r := ui.Rect{Y: body.Y + chatH + deckH, W: inputW, H: inputH}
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
		if v.pdf != nil {
			v.pdf.SetTokens(t)
		}
		if v.markdown != nil {
			v.markdown.SetTheme(p.app.Theme)
			v.markdown.SetTokens(t)
		}
		if v.notebook != nil {
			v.notebook.SetTheme(p.app.Theme)
			v.notebook.SetTokens(t)
		}
		if v.large != nil {
			v.large.SetTheme(p.app.Theme)
			v.large.SetTokens(t)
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
	g.parts = append(g.parts, panePart{component: c, rect: r})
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
		partCtx := ctx
		partCtx.DockInset = max(ctx.DockInset, part.dock)
		part.component.Layout(partCtx, part.rect)
	}
}
func (*mainPaneGroup) Paint(*surface.CellBuffer, int, int, ui.PaintContext) {}
func (*mainPaneGroup) Handle(ui.EventContext, ui.Event) ui.EventResult      { return ui.EventResult{} }
func (g *mainPaneGroup) HandleAction(_ ui.EventContext, a ui.Action) ui.EventResult {
	if g.restore != nil {
		if result := g.restore.handleAction(g.id, a); result.Handled {
			return result
		}
	}
	if a.ID == shelltabs.ActionNew || a.ID == shelltabs.ActionNewMenu || a.ID == "tabs.new-buffer" {
		a.Payload = g.id
	}
	return ui.EventResult{Handled: true, Action: &a}
}
func (*mainPaneGroup) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleGroup, Label: "Tab group"}
}

type emptyPaneAction struct {
	action, label, detail, shortcut string
	key                             string
}

// emptyMainPane is a pane the user split off but has not given a tab yet.
// It offers the same starting points as the tab rail's Agents section while
// keeping the pane readable in narrow and short splits.
type emptyMainPane struct {
	ui.Base
	picture      *ui.Picture
	placement    tea.ImagePlacement
	group        window.GroupID
	tokens       *ui.TokenSet
	selection    int
	hover        int
	actions      []emptyPaneAction
	actionRects  []ui.Rect
	titleRect    ui.Rect
	subtitleRect ui.Rect
	footerRect   ui.Rect
	actionH      int
	showSubtitle bool
	showFooter   bool
}

func newEmptyMainPane(id ui.ComponentID, group window.GroupID) *emptyMainPane {
	e := &emptyMainPane{Base: ui.NewBase(id), group: group, hover: -1, actions: []emptyPaneAction{
		{action: "pane.new-session", label: "New chat", detail: "Start a conversation.", key: "n"},
		{action: "pane.open-file", label: "Open file", detail: "Choose a workspace file.", key: "o"},
		{action: "pane.restore-agent", label: "Open a chat", detail: "Resume a conversation.", key: "r"},
		{action: "pane.close", label: "Close pane", detail: "Remove this split pane.", key: "c"},
	}}
	e.actionRects = make([]ui.Rect, len(e.actions))
	return e
}

// SetShortcuts publishes the actual key hints for the pane's actions.
func (e *emptyMainPane) SetShortcuts(newAgent, openFile, closePane string) {
	if len(e.actions) != 4 {
		return
	}
	e.actions[0].shortcut = newAgent
	e.actions[1].shortcut = openFile
	e.actions[2].shortcut = "R"
	e.actions[3].shortcut = closePane
}

func (e *emptyMainPane) SetTokens(t *ui.TokenSet) { e.tokens = t }

func (e *emptyMainPane) Measure(_ ui.LayoutContext, c ui.Constraints) ui.Size {
	return c.ClampSize(ui.Size{W: c.MaxW, H: c.MaxH})
}

func (e *emptyMainPane) Layout(_ ui.LayoutContext, r ui.Rect) {
	e.SetBounds(r)
	for i := range e.actionRects {
		e.actionRects[i] = ui.Rect{}
	}
	e.titleRect, e.subtitleRect, e.footerRect = ui.Rect{}, ui.Rect{}, ui.Rect{}
	if r.W <= 0 || r.H <= 0 {
		return
	}
	rows := len(e.actions)
	w := min(max(24, r.W-4), 54)
	if r.W < 28 {
		w = max(1, r.W-2)
	}
	x := max(0, (r.W-w)/2)
	e.actionH = 1
	if r.W >= 34 && r.H >= rows*2+7 {
		e.actionH = 2
	}
	e.showSubtitle = r.H >= 1+1+1+rows*e.actionH && w >= len("Open a chat or a file here.")
	e.showFooter = r.H >= 1+1+1+rows*e.actionH+2 && w >= len("Right-click for split or layout.")
	contentH := 1 + rows*e.actionH + 1
	if e.showSubtitle {
		contentH++
	}
	if e.showFooter {
		contentH += 2
	}
	y := max(0, (r.H-contentH)/2)
	if r.H > rows {
		e.titleRect = ui.Rect{X: x, Y: y, W: w, H: 1}
		y++
	}
	if e.showSubtitle {
		e.subtitleRect = ui.Rect{X: x, Y: y, W: w, H: 1}
		y++
	}
	if contentH <= r.H {
		y++ // breathing room between the heading and the actions
	}
	for i := range e.actions {
		if y >= r.H {
			break
		}
		h := min(e.actionH, r.H-y)
		e.actionRects[i] = ui.Rect{X: x, Y: y, W: w, H: h}
		y += h
	}
	if e.showFooter && y < r.H {
		y++ // quiet gap above the footer hint
		if y < r.H {
			e.footerRect = ui.Rect{X: x, Y: y, W: w, H: 1}
		}
	}
}

func (e *emptyMainPane) AppendImagePlacements(out []tea.ImagePlacement) []tea.ImagePlacement {
	if e.placement.Image != nil {
		out = append(out, e.placement)
	}
	return out
}

func (e *emptyMainPane) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	e.placement = tea.ImagePlacement{}
	r := e.Bounds()
	if r.Empty() || e.tokens == nil {
		return
	}
	bg := e.tokens.Color(ui.ColorBg)
	ui.FillRect(buf, ox, oy, r, cell.BlankCell(bg))
	// Use only existing headroom. Neither late replies nor a change of
	// graphics support should move a button under the pointer.
	if p := e.picture; ctx.Images.Native(p) && p.Cols <= r.W && p.Rows < e.titleRect.Y {
		x, y := (r.W-p.Cols)/2, e.titleRect.Y-p.Rows-1
		for row := range p.Rows {
			p.PaintRow(buf, ox+r.X+x, oy+r.Y+y+row, row, p.Cols, true, bg)
		}
		e.placement = ctx.Images.Placement(p)
	}
	centered := func(rect ui.Rect, text string, ink cell.Color, attr cell.Attrs) {
		if rect.Empty() || rect.Y >= r.H || r.W <= 0 {
			return
		}
		text = rendering.TruncateVisual(text, rect.W, "…")
		x := rect.X + max(0, (rect.W-rendering.VisibleWidth(text))/2)
		buf.WriteString(ox+r.X+x, oy+r.Y+rect.Y, text, ink, bg, attr)
	}
	centered(e.titleRect, "This pane is empty", e.tokens.Color(ui.ColorFg), cell.AttrBold)
	centered(e.subtitleRect, "Open a chat or a file here.", e.tokens.Color(ui.ColorMuted), 0)
	for i, action := range e.actions {
		ar := e.actionRects[i]
		if ar.Empty() || ar.Y >= r.H {
			continue
		}
		selected := ctx.Focused && i == e.selection
		hovered := ctx.Hovered && i == e.hover && !selected
		rowBG := bg
		if selected || hovered {
			rowBG = e.tokens.Color(ui.ColorHover)
			if selected {
				rowBG = e.tokens.Color(ui.ColorSelection)
			}
			ui.FillRect(buf, ox+r.X, oy+r.Y, ar, cell.BlankCell(rowBG))
		}
		labelColor, attr := e.tokens.Color(ui.ColorFg), cell.Attrs(0)
		if selected {
			attr = cell.AttrBold
		}
		labelX := ox + r.X + ar.X + 1
		avail := max(1, ar.W-2)
		shortcut := action.shortcut
		shortcutW := rendering.VisibleWidth(shortcut)
		labelW := avail
		if shortcutW > 0 && avail > shortcutW+2 {
			labelW = avail - shortcutW - 1
		}
		buf.WriteString(labelX, oy+r.Y+ar.Y, rendering.TruncateVisual(action.label, labelW, "…"), labelColor, rowBG, attr)
		if shortcutW > 0 && avail > shortcutW+2 {
			buf.WriteString(ox+r.X+ar.X+ar.W-1-shortcutW, oy+r.Y+ar.Y, shortcut, e.tokens.Color(ui.ColorMuted), rowBG, 0)
		}
		if ar.H >= 2 {
			buf.WriteString(labelX, oy+r.Y+ar.Y+1, rendering.TruncateVisual(action.detail, avail, "…"), e.tokens.Color(ui.ColorMuted), rowBG, 0)
		}
	}
	centered(e.footerRect, "Right-click for split or layout.", e.tokens.Color(ui.ColorMuted), 0)
}

func (e *emptyMainPane) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if evt.Kind == ui.EventMouseMotion {
		e.hover = -1
		for i, ar := range e.actionRects {
			if !ar.Empty() && ar.Contains(ctx.LocalX, ctx.LocalY) {
				e.hover = i
				break
			}
		}
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
	}
	if evt.Kind == ui.EventMouseClick && evt.MouseClick.Button == tea.MouseLeft {
		for i, ar := range e.actionRects {
			if !ar.Empty() && ar.Contains(ctx.LocalX, ctx.LocalY) {
				e.selection = i
				return e.actionResult(i, true)
			}
		}
		return ui.EventResult{}
	}
	if evt.Kind == ui.EventKey {
		switch evt.Key.String() {
		case "tab", "down", "right":
			e.selection = (e.selection + 1) % len(e.actions)
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
		case "shift+tab", "up", "left":
			e.selection = (e.selection + len(e.actions) - 1) % len(e.actions)
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
		case "enter", "space":
			return e.actionResult(e.selection, false)
		}
		for i, action := range e.actions {
			if action.key != "" && evt.Key.String() == action.key {
				e.selection = i
				return e.actionResult(i, false)
			}
		}
	}
	return ui.EventResult{}
}

func (e *emptyMainPane) actionResult(i int, click bool) ui.EventResult {
	if i < 0 || i >= len(e.actions) {
		return ui.EventResult{}
	}
	res := ui.EventResult{Handled: true, Action: &ui.Action{ID: e.actions[i].action, Payload: e.group}}
	if click {
		res.Invalidate = ui.InvalidateFocus | ui.InvalidatePaint
	}
	return res
}

func (*emptyMainPane) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleGroup, Label: "Empty pane: New chat, Open file, Open a chat, or Close pane"}
}
