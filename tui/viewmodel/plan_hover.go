package viewmodel

import (
	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/planpopover"
	"crude/tui/screens/shellchat"
	"crude/tui/ui"
	"crude/tui/wm"
	"crude/types/activity"
)

// planHoverState binds a passive reading surface to the exact mounted chat,
// never the focused-agent alias. It borrows the plan owner's immutable snapshot.
type planHoverState struct {
	owner  *shellchat.Screen
	agent  string // explicit Details selection, independent of a mounted activity band
	plan   *activity.Plan
	body   *planpopover.Screen
	widget *ui.WindowFrameWidget
	anchor ui.Rect
	width  int
	height int
}

func (m *App) planActivityRect(screen *shellchat.Screen) ui.Rect {
	if screen == nil || m.rootHost == nil {
		return ui.Rect{}
	}
	r, ok := m.screenRectOf(screen.ID())
	if !ok || r.Empty() {
		return ui.Rect{}
	}
	local := screen.ActivityBounds()
	if local.Empty() {
		return ui.Rect{}
	}
	local.X += r.X
	local.Y += r.Y
	return local
}

func (m *App) clearPlanHover() {
	if m.overlayHost != nil {
		m.overlayHost.Close(ui.OverlayPlanHover)
	}
	m.plans.hover = nil
}

// routePlanHoverMotion runs after captured shell gestures, before ordinary
// popup routing. Moving from the status band into the adjacent popover keeps it
// open; leaving both closes it without changing the composer or selected pane.
func (m *App) routePlanHoverMotion(msg tea.MouseMotionMsg) bool {
	if m.windowManager == nil || m.overlayHost == nil || m.rootHost == nil {
		return false
	}
	if m.readerCoveredByMenu(ui.OverlayPlanHover) {
		return false
	}
	if h := m.plans.hover; h != nil && h.agent != "" {
		return false
	} // the window manager owns explicit readers
	if h := m.plans.hover; h != nil && h.widget.Host().HasPointerCapture() {
		if fw := m.overlayHost.Window(ui.OverlayPlanHover); fw != nil && m.windowManager.TopWindow() == fw {
			m.forwardEventToWindowContent(fw, msg)
			return true
		}
	}
	if msg.Button != tea.MouseNone {
		m.clearPlanHover()
		return false
	}
	if top := m.windowManager.TopWindow(); top != nil && top.ID != string(ui.OverlayPlanHover) {
		m.clearPlanHover()
		return false
	}
	if m.plans.hover != nil {
		m.syncPlanHover()
		if h := m.plans.hover; h != nil {
			if fw := m.overlayHost.Window(ui.OverlayPlanHover); fw != nil && fw.ContainsPoint(msg.X, msg.Y) {
				m.forwardEventToWindowContent(fw, msg)
				return true
			}
			if h.anchor.Contains(msg.X, msg.Y) {
				return false
			}
		}
		m.clearPlanHover()
	}
	if m.panes.layout == nil {
		return false
	}
	for _, group := range m.panes.layout.groups {
		if group.view == nil || group.chat.Empty() {
			continue
		}
		screen := group.view.chat
		anchor := m.planActivityRect(screen)
		if !anchor.Contains(msg.X, msg.Y) || screen.ActivityPlan() == nil {
			continue
		}
		m.openPlanReader(screen, "")
		break
	}
	return false
}

func (m *App) planReaderSource(owner *shellchat.Screen, agent string) (ui.Rect, *activity.Plan) {
	if agent != "" {
		if m.activeAgentTabID() != agent || !m.details.open {
			return ui.Rect{}, nil
		}
		return ui.Rect{X: 1, Y: m.height - m.chromeBottomRows(), W: m.width - 2, H: 1}, m.ws.AgentActivity(agent).Plan
	}
	return m.planActivityRect(owner), owner.ActivityPlan()
}

func (m *App) openPlanReader(owner *shellchat.Screen, agent string) {
	anchor, p := m.planReaderSource(owner, agent)
	if p == nil || len(p.Steps) == 0 || m.width < 12 || anchor.Y < 4 {
		return
	}
	body := planpopover.New(m.Theme, p)
	size := body.PreferredSize(min(m.width-2, anchor.W), min(anchor.Y, max(4, m.height*2/3)))
	size.H = min(anchor.Y, ui.PopoverHeight(size.H-2, m.rootHost.Tokens())) // the title has a row of its own
	if size.W < 10 || size.H < 3 {
		return
	}
	widget := ui.NewWindowFrameWidget(m.Theme, "plan-hover/frame", ui.FramePopover, "Plan", body, nil, false, size.W, size.H)
	widget.Focus(body.ID())
	fw := wm.NewFloatingWindow(string(ui.OverlayPlanHover), "", widget, size.W, size.H,
		wm.WithDecoration(true), wm.WithFocusable(true), wm.WithMovable(false),
		wm.WithResizable(false), wm.WithClosable(false), wm.WithModal(false))
	x, y := clampPopupPosition(anchor.X, anchor.Y-size.H, size.W, size.H, m.width, m.height)
	fw.SetPosition(x, y)
	policy := ui.PopoverPolicy(true)
	policy.Passive = agent == ""
	m.overlayHost.Open(ui.OverlayPlanHover, fw, policy, func() { m.plans.hover = nil })
	m.plans.hover = &planHoverState{owner: owner, agent: agent, plan: p, body: body, widget: widget, anchor: anchor, width: m.width, height: m.height}
}

// syncPlanHover refreshes only the already-open read-only projection. Hidden
// owners, plan completion, workspace switches and other overlays retire it.
func (m *App) syncPlanHover() {
	h := m.plans.hover
	if h == nil {
		return
	}
	anchor, p := m.planReaderSource(h.owner, h.agent)
	fw := m.overlayHost.Window(ui.OverlayPlanHover)
	if fw == nil || anchor.Empty() || p == nil || len(p.Steps) == 0 ||
		(m.windowManager.TopWindow() != fw && !m.readerCoveredByMenu(ui.OverlayPlanHover)) || m.width < 12 || anchor.Y < 4 {
		m.clearPlanHover()
		return
	}
	if activity.SameRevision(p, h.plan) && h.anchor == anchor && h.width == m.width && h.height == m.height {
		return
	}
	h.body.SetPlan(p)
	size := h.body.PreferredSize(min(m.width-2, anchor.W), min(anchor.Y, max(4, m.height*2/3)))
	if size.W < 10 || size.H < 3 {
		m.clearPlanHover()
		return
	}
	fw.SetSize(size.W, size.H)
	x, y := clampPopupPosition(anchor.X, anchor.Y-size.H, size.W, size.H, m.width, m.height)
	fw.SetPosition(x, y)
	h.widget.Host().MarkLayout()
	fw.MarkContentDirty()
	h.plan, h.anchor, h.width, h.height = p, anchor, m.width, m.height
}
