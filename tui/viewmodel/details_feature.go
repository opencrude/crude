package viewmodel

import (
	"context"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/agentrail"
	"crude/tui/screens/details"
	"crude/tui/screens/shellheader"
	"crude/tui/ui"
	"crude/tui/wm"
)

const (
	detailsDefault                = 36
	detailsMin                    = 28
	detailsMax                    = 64
	detailsMainMin                = 60
	detailsDivider ui.ComponentID = "details/divider"
	detailsCommand                = "view.details"
	detailsOverlay ui.OverlayID   = "details/drawer"
)

// The panel owns its view for one window, not the workspace's open resources.
type detailsFeature struct {
	open       bool
	width      int
	mount      *detailsMount
	drawer     *wm.FloatingWindow
	previous   ui.ComponentID
	dock, deck bool
	first      bool
	facts      detailsFacts
	chat       detailsChat
	file       detailsFile
	pick       *detailsPick
	other      detailsOther
	review     detailsReviewState
	nerd       bool
	next       time.Time
	cancel     context.CancelFunc
	read       uint64
	requested  bool
	history    int64
	measured   time.Time
	saved      detailsSavedChats
}

func (d *detailsFeature) columns() int {
	if d.width == 0 {
		return detailsDefault
	}
	return min(detailsMax, max(detailsMin, d.width))
}

func (d *detailsFeature) cancelRead() {
	if d.cancel != nil {
		d.cancel()
		d.cancel = nil
	}
	d.read++
	d.requested = false
}

// detailsSpace is the only width taken from the main panes and their dock.
func (m *App) detailsSpace(left int) int {
	if !m.details.open || m.phoneChrome() || m.width < agentRailShell {
		return 0
	}
	room := m.width - m.frameInsets().Right - m.frameGap() - left
	need := m.details.columns() + 1
	if room-need < detailsMainMin {
		return 0
	}
	return need
}

type detailsForm uint8

const (
	detailsDock detailsForm = iota
	detailsDrawer
	detailsPage
)

// The island and the full page are shell slots. On narrow desktops the same
// screen moves to its own window, above the panes and the dock divider.
type detailsMount struct {
	ui.Base
	screen      *details.Screen
	divider     *ui.SplitDivider
	form        detailsForm
	right, left int
}

func newDetailsMount(t *ui.TokenSet) *detailsMount {
	return &detailsMount{
		Base: ui.NewBase("details/mount"), screen: details.New(t),
		divider: ui.NewSplitDivider(detailsDivider, ui.NewSplitModel(ui.Horizontal)),
	}
}

func (d *detailsMount) Children() []ui.Component {
	if d.form == detailsDock {
		return []ui.Component{d.divider, d.screen}
	}
	return []ui.Component{d.screen}
}

func (d *detailsMount) Layout(ctx ui.LayoutContext, r ui.Rect) {
	d.SetBounds(r)
	area := ui.Rect{W: r.W, H: r.H}
	if d.form == detailsDock {
		d.divider.Model().SetMinSizes(max(d.left+detailsMainMin, d.right-detailsMax-1), 0)
		d.divider.Model().SetMaxFirst(d.right - detailsMin - 1)
		d.divider.SetCurrentFirst(r.X)
		d.divider.Layout(ctx, ui.Rect{W: 1, H: r.H})
		area.X++
		area.W--
	}
	d.screen.Layout(ctx, area)
}

func (m *App) hideDetailsDrawer() {
	if m.details.drawer != nil {
		m.overlayHost.Close(detailsOverlay)
	}
}

func (m *App) placeDetailsDrawer(r ui.Rect) {
	d := &m.details
	if d.drawer == nil {
		widget := ui.NewWindowFrameWidget(m.Theme, "details/frame", ui.FramePopover, "", d.mount.screen, nil, false, r.W, r.H)
		widget.Frame().SetFlush(true)
		widget.Host().MarkLayout()
		widget.Focus(details.ListID)
		fw := wm.NewFloatingWindow(string(detailsOverlay), "", widget, r.W, r.H,
			wm.WithMovable(false), wm.WithResizable(false), wm.WithClosable(false), wm.WithMinSize(1, 1))
		fw.SetPosition(r.X, r.Y)
		d.drawer = fw
		policy := ui.OverlayPolicy{Passive: true, Focusable: true, Outside: ui.OutsideKeepAndRoute}
		m.overlayHost.Open(detailsOverlay, fw, policy, func() { d.drawer = nil })
		if !d.first && m.detailsFocused() && m.focusedPopup() == nil {
			m.windowManager.FocusWindow(fw.ID)
		}
	}
	if w, h := d.drawer.Size(); w != r.W || h != r.H {
		d.drawer.SetSize(r.W, r.H)
	}
	d.drawer.SetPosition(r.X, r.Y)
	if d.first && (m.focusedPopup() == nil || m.focusedPopup() == d.drawer) {
		m.windowManager.FocusWindow(d.drawer.ID)
		windowContentHost(d.drawer).Focus(details.ListID)
		d.mount.screen.SelectFirst()
		d.drawer.MarkContentDirty()
		d.first = false
	}
}

// detailsRect is the same screen in the shell or in the drawer window.
func (m *App) detailsRect() (ui.Rect, bool) {
	if fw := m.details.drawer; fw != nil {
		r, ok := windowContentHost(fw).ScreenRect(details.ScreenID)
		x, y := fw.Position()
		r.X += x
		r.Y += y
		return r, ok
	}
	return m.rootHost.ScreenRect(details.ScreenID)
}

func (m *App) configureDetails() {
	d := &m.details
	if !d.open {
		m.shell.setSlot(shellDetailsSlot, false, ui.Rect{})
		return
	}
	tokens := m.rootHost.Tokens()
	if d.mount == nil {
		d.mount = newDetailsMount(tokens)
	}
	slot := d.mount
	frame := m.frameInsets()
	right := m.width - frame.Right - m.frameGap()
	left := m.sidebarHitWidth()
	r := ui.Rect{Y: m.shellTopRow(), H: max(0, m.height-m.chromeBottomRows()-m.shellTopRow())}
	switch space := m.detailsSpace(left); {
	case m.phoneChrome():
		if !m.detailsFocused() {
			m.focusDetails()
		}
		slot.form = detailsPage
		for _, id := range []shellSlotID{shellSidebarSlot, shellMainPanesSlot, shellTermDockSlot} {
			m.shell.setSlot(id, false, ui.Rect{})
		}
		r.X = m.activityChromeWidth()
		r.W = max(0, m.width-r.X)
	case space > 0:
		slot.form = detailsDock
		r.X, r.W = right-space, space
	default:
		slot.form = detailsDrawer
		r.W = min(d.columns(), max(0, right-frame.Left))
		r.X = right - r.W
	}
	slot.right, slot.left = right, left
	slot.screen.SetAppearance(tokens, slot.form == detailsDrawer)
	slot.divider.SetTokens(tokens)
	if slot.form != detailsDrawer || r.Empty() {
		m.hideDetailsDrawer()
	}
	if slot.form == detailsDrawer {
		m.shell.setSlot(shellDetailsSlot, false, ui.Rect{})
		if !r.Empty() {
			m.placeDetailsDrawer(r)
		}
	} else {
		if m.shell.details != slot {
			m.shell.SetScreen(shellDetailsSlot, slot)
		}
		m.shell.setSlot(shellDetailsSlot, !r.Empty(), r)
	}
	if d.next.IsZero() || d.nerd != tokens.NerdFont() || m.detailsSubjectChanged() {
		m.refreshDetails(time.Now())
	}
}

func (m *App) detailsHeader(right []shellheader.Segment) []shellheader.Segment {
	if m.width <= 60 || m.width >= agentRailShell || m.phoneChrome() {
		return right
	}
	role := ui.ColorMuted
	if m.details.open {
		role = ui.ColorAccent
	}
	return append(right, shellheader.Segment{
		Text: ui.DetailsIcon.ForFont(m.rootHost.Tokens().NerdFont()), Tooltip: agentrail.DetailsLabel(m.details.open),
		Action: agentrail.ActionDetails, Role: role, Priority: -2,
	})
}

func (m *App) detailsFocused() bool {
	return m.details.open && m.FocusStack != nil && m.FocusStack.Top() == FocusDetails
}

func (m *App) focusDetails() {
	d := &m.details
	d.previous = m.rootHost.Focused()
	d.dock = m.termDockOwnsKeys()
	d.deck = m.sessionDeckFocused()
	m.setTermDockFocused(false)
	m.setSessionDeckFocused(false)
	m.FocusStack.Push(FocusDetails)
	d.first = true
}

func (m *App) leaveDetails() {
	if !m.detailsFocused() {
		return
	}
	d := &m.details
	m.FocusStack.Pop()
	m.setTermDockFocused(d.dock)
	m.setSessionDeckFocused(d.deck)
	if d.previous != ui.RootID {
		m.rootHost.Focus(d.previous)
	}
	d.previous = ui.RootID
	d.first = false
	m.syncRootFocus()
	m.forceFrame()
}

func (m *App) closeDetails() {
	m.leaveDetails()
	d := &m.details
	m.hideDetailsDrawer()
	d.cancelRead()
	d.open = false
	d.next = time.Time{}
	d.mount = nil
	d.chat = detailsChat{}
	d.file = detailsFile{}
	d.pick = nil
	d.other = detailsOther{}
	d.review = detailsReviewState{}
	m.shell.SetScreen(shellDetailsSlot, nil)
	m.rootHost.MarkLayout()
	m.forceFrame()
}

func (m *App) toggleDetails(keyboard bool) tea.Cmd {
	d := &m.details
	if d.open && (!keyboard || m.detailsFocused() || d.drawer != nil && d.drawer.Focused()) {
		m.closeDetails()
		return nil
	}
	d.open = true
	if keyboard || m.phoneChrome() {
		m.focusDetails()
	}
	m.rootHost.MarkLayout()
	m.forceFrame()
	if d.pick != nil || m.activeAgentTabID() != "" || m.currentDetailsFile().valid() || m.currentDetailsOther() != (detailsOther{}) {
		return nil
	}
	return m.readDetailsHistory()
}

func (d *detailsFeature) restore(m *App, open bool, width int) {
	m.hideDetailsDrawer()
	d.cancelRead()
	if m.shell != nil && d.mount != nil {
		m.shell.SetScreen(shellDetailsSlot, nil)
	}
	if m.detailsFocused() {
		m.leaveDetails()
	}
	*d = detailsFeature{open: open, width: width, read: d.read}
	if m.rootHost != nil {
		m.rootHost.MarkLayout()
	}
}

func (m *App) detailsAt(x, y int) bool {
	if !m.details.open || m.details.mount == nil || m.shell == nil {
		return false
	}
	slot := m.shell.slots[shellDetailsSlot]
	return slot.active && slot.rect.Contains(x, y)
}

func (m *App) detailsMouseMenu(mouse tea.Mouse) tea.Cmd {
	if r, ok := m.detailsRect(); ok && r.Contains(mouse.X, mouse.Y) {
		if row, ok := m.details.mount.screen.RowAt(mouse.Y - r.Y); ok {
			return m.openContextMenuState(mouse, m.detailsMenu(row.ID))
		}
	}
	return nil
}

func (m *App) detailsKey(key tea.KeyPressMsg) (tea.Cmd, bool) {
	d := &m.details
	if fw := m.focusedPopup(); !d.open || d.mount == nil || fw != nil && fw != d.drawer {
		return nil, false
	}
	if key.Code == tea.KeyEsc && d.mount.form != detailsDock {
		m.closeDetails()
		return nil, true
	}
	if d.drawer != nil {
		if d.drawer.Focused() {
			return m.forwardEventToWindowContent(d.drawer, key), true
		}
		return nil, false
	}
	if !m.detailsFocused() {
		return nil, false
	}
	if key.Code == tea.KeyEsc {
		m.leaveDetails()
		return nil, true
	}
	m.syncRootFocus()
	result := m.rootHost.Handle(key)
	return tea.Batch(result.Cmd, m.handleHostAction(result.Action)), true
}
