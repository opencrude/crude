// Package workspacehub hosts the pages of the movable Workspace panel.
package workspacehub

import (
	"strconv"
	"strings"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
)

// Tab is one page of the hub.
type Tab string

// The hub's pages.
const (
	TabNotices  Tab = "notices"
	TabJobs     Tab = "jobs"
	TabTools    Tab = "tools"
	TabBoard    Tab = "board"
	TabMemory   Tab = "memory"
	TabOverview Tab = "overview"
	TabAgents   Tab = "agents"
	TabHistory  Tab = "history"
	TabStorage  Tab = "storage"
)

// Tabs lists the pages in strip order.
var Tabs = []Tab{TabNotices, TabJobs, TabTools, TabOverview, TabAgents, TabBoard, TabMemory, TabHistory, TabStorage}

// DefaultTab is the page shown when the footer or another unqualified entry
// point opens the Workspace panel.
const DefaultTab Tab = TabNotices

// Component IDs of the hub and its tab strip.
const (
	HubID   ui.ComponentID = "workspace-hub"
	StripID ui.ComponentID = "workspace-hub/tabs"
)

// ActionTab reports the shown page so its owner can refresh it.
const ActionTab = "workspacehub.tab"

// ActionUnsaved opens the workspace's unsaved documents.
const ActionUnsaved = "workspacehub.unsaved"

// Hub owns the tab strip and mounts only the selected page.
type Hub struct {
	ui.Base
	tokens          *ui.TokenSet
	strip           *ui.Tabs
	unsaved         *ui.ActionLink
	unsavedCount    int
	unread          int
	running         int
	active          Tab
	pages           map[Tab]ui.Component
	dockHeaderInset int
	focus           func(ui.ComponentID) bool
	focused         func() ui.ComponentID
}

// PhonePage is a page that opens a detail in its place on a phone. The
// detail takes the whole panel, without the tabs. The app bar has its title,
// which is empty while the page shows its first level, and Back, which is Esc.
type PhonePage interface{ PhoneTitle() string }

// PhoneTitle names the detail that the shown page has open on a phone.
func (h *Hub) PhoneTitle() string {
	if page, ok := h.pages[h.active].(PhonePage); ok {
		return page.PhoneTitle()
	}
	return ""
}

// New builds the hub with its pages; it opens on Notices.
func New(tokens *ui.TokenSet, pages map[Tab]ui.Component) *Hub {
	h := &Hub{Base: ui.NewBase(HubID), tokens: tokens, active: DefaultTab, pages: pages}
	h.strip = ui.NewTabs(StripID, tokens)
	h.strip.SetChrome(ui.TabsShell)
	h.strip.SetRuleFullBleed(true)
	h.unsaved = ui.NewActionLink("workspace-hub/unsaved", "", ActionUnsaved)
	h.unsaved.SetInline(true)
	h.unsaved.SetVariant(ui.VariantSecondary)
	h.unsaved.SetTokens(tokens)
	h.syncStrip()
	return h
}

func (h *Hub) syncStrip() {
	labels := map[Tab][2]string{
		TabNotices:  {"Notices", "Notices"},
		TabJobs:     {"Jobs", "Jobs"},
		TabTools:    {"Tools", "Tools"},
		TabBoard:    {"Board", "Board"},
		TabMemory:   {"Memory", "Memory"},
		TabOverview: {"Overview", "Overview"},
		TabAgents:   {"Agents", "Agents"},
		TabHistory:  {"Local History", "History"},
		TabStorage:  {"Storage", "Storage"},
	}
	if h.unread > 0 {
		count := strconv.Itoa(h.unread)
		labels[TabNotices] = [2]string{"Notices " + count, "Notices " + count}
	}
	if h.running > 0 {
		count := strconv.Itoa(h.running)
		labels[TabJobs] = [2]string{"Jobs " + count, "Jobs " + count}
	}
	items := make([]ui.TabItem, 0, len(Tabs))
	for _, tab := range Tabs {
		items = append(items, ui.TabItem{ID: string(tab), Label: labels[tab][0], CompactLabel: labels[tab][1]})
	}
	h.strip.SetItems(items, string(h.active))
}

// SetCounts updates unread notices and running jobs without switching pages.
func (h *Hub) SetCounts(unread, running int) {
	if unread != h.unread || running != h.running {
		h.unread, h.running = unread, running
		h.syncStrip()
	}
}

// SetUnsavedCount reports whether the header needs a new layout.
func (h *Hub) SetUnsavedCount(count int) bool {
	if count == h.unsavedCount {
		return false
	}
	h.unsavedCount = count
	if count == 0 && h.focused != nil && h.focused() == h.unsaved.ID() && h.focus != nil {
		h.focus(StripID)
	}
	return true
}

// SetTokens applies a theme to the strip and every page.
func (h *Hub) SetTokens(tokens *ui.TokenSet) {
	if tokens == nil {
		return
	}
	h.tokens = tokens
	h.strip.SetTokens(tokens)
	h.unsaved.SetTokens(tokens)
	for _, page := range h.pages {
		if themed, ok := page.(interface{ SetTokens(*ui.TokenSet) }); ok {
			themed.SetTokens(tokens)
		}
	}
}

// SetFocusHandler installs the host's focus request and focus query.
func (h *Hub) SetFocusHandler(focus func(ui.ComponentID) bool, focused func() ui.ComponentID) {
	h.focus, h.focused = focus, focused
}

// SetDockHeaderInset leaves room for the dock's own header buttons.
func (h *Hub) SetDockHeaderInset(width int) { h.dockHeaderInset = max(0, width) }

// Active is the shown page.
func (h *Hub) Active() Tab { return h.active }

// SetActive shows tab.
func (h *Hub) SetActive(tab Tab) {
	if _, ok := h.pages[tab]; ok {
		h.active = tab
		h.syncStrip()
	}
}

// Page returns the component of tab.
func (h *Hub) Page(tab Tab) ui.Component { return h.pages[tab] }

// PreferredFocus is the shown page's own preferred control.
func (h *Hub) PreferredFocus() ui.ComponentID {
	page := h.pages[h.active]
	if page == nil {
		return StripID
	}
	if preferred, ok := page.(interface{ PreferredFocus() ui.ComponentID }); ok {
		return preferred.PreferredFocus()
	}
	return page.ID()
}

// OwnsFocus reports whether id is the hub, its strip or a control
// of the shown page.
func (h *Hub) OwnsFocus(id ui.ComponentID) bool {
	if id == HubID || strings.HasPrefix(string(id), string(HubID)+"/") {
		return true
	}
	page := h.pages[h.active]
	if page == nil {
		return false
	}
	if owner, ok := page.(interface{ OwnsFocus(ui.ComponentID) bool }); ok {
		return owner.OwnsFocus(id)
	}
	return within(id, page.ID())
}

func within(id, root ui.ComponentID) bool {
	return id == root || strings.HasPrefix(string(id), string(root)+"/")
}

// Children are the header and the shown page.
func (h *Hub) Children() []ui.Component {
	var children []ui.Component
	if !h.strip.Bounds().Empty() || h.Bounds().Empty() {
		children = append(children, h.strip)
	}
	if !h.unsaved.Bounds().Empty() {
		children = append(children, h.unsaved)
	}
	if page := h.pages[h.active]; page != nil {
		children = append(children, page)
	}
	return children
}

// Measure fills the space the dock gives it.
func (h *Hub) Measure(_ ui.LayoutContext, constraints ui.Constraints) ui.Size {
	return constraints.ClampSize(ui.Size{W: constraints.MaxW, H: constraints.MaxH})
}

// Layout reserves the dock buttons, then gives the page the remaining rows.
func (h *Hub) Layout(ctx ui.LayoutContext, bounds ui.Rect) {
	h.SetBounds(bounds)
	width, height := bounds.W, bounds.H
	top := min(ui.StripHeight, height)
	stripW := max(0, width-h.dockHeaderInset)
	var link ui.Rect
	if h.unsavedCount > 0 && height > 0 {
		count := "(" + strconv.Itoa(h.unsavedCount) + ")"
		label, short := "Unsaved documents "+count, "Unsaved "+count
		// A narrow panel keeps more than one tab beside the link.
		beside := !ctx.Phone() && stripW >= 16+2+rendering.VisibleWidth(short) && stripW < 56+rendering.VisibleWidth(label)
		if beside || rendering.VisibleWidth(label) > width {
			label = short
		}
		h.unsaved.SetLabel(label)
		w := rendering.VisibleWidth(label)
		// Leave a whole tab and its scroll arrows beside the link. On a
		// phone the link gets its own row so neither target is clipped.
		if ctx.Phone() && height > top+2 {
			link = ui.Rect{Y: top + 1, W: min(w, width), H: 1}
			top += 2
		} else if stripW >= 16+2+w {
			link = ui.Rect{X: stripW - w - 1, W: w, H: 1}
			stripW = link.X - 2
		} else if height > top {
			link = ui.Rect{Y: top, W: min(w, width), H: 1}
			top++
		}
	}
	strip := ui.Rect{W: stripW, H: min(ui.StripHeight, height)}
	if ctx.Phone() && height > top {
		top++ // a page does not touch the tabs' rule
		if h.PhoneTitle() != "" {
			strip, link, top = ui.Rect{}, ui.Rect{}, 0
		}
	}
	h.unsaved.Layout(ctx, link)
	h.strip.SetRuleBleed(ctx.DockRule(width))
	h.strip.Layout(ctx, strip)
	for tab, page := range h.pages {
		if tab != h.active && !page.Bounds().Empty() {
			page.Layout(ctx, ui.Rect{})
		}
	}
	if page := h.pages[h.active]; page != nil {
		page.Layout(ctx, ui.Rect{Y: top, W: width, H: max(0, height-top)})
	}
}

// Paint fills the hub's background; children paint themselves.
func (h *Hub) Paint(buf *surface.CellBuffer, originX, originY int, _ ui.PaintContext) {
	ui.FillRect(buf, originX, originY, h.Bounds(), cell.BlankCell(h.tokens.Color(ui.ColorBg)))
}

// focusOrder cycles through the strip and the current page.
func (h *Hub) focusOrder() []ui.ComponentID {
	var order []ui.ComponentID
	if !h.strip.Bounds().Empty() {
		order = append(order, StripID)
	}
	if !h.unsaved.Bounds().Empty() {
		order = append(order, h.unsaved.ID())
	}
	if page, ok := h.pages[h.active].(interface{ FocusOrder() []ui.ComponentID }); ok {
		order = append(order, page.FocusOrder()...)
	} else {
		order = append(order, h.PreferredFocus())
	}
	return order
}

// Handle moves keyboard focus through the strip and the page with
// Tab when the focused control does not use the key itself.
func (h *Hub) Handle(_ ui.EventContext, evt ui.Event) ui.EventResult {
	if !evt.IsKey() || h.focus == nil || h.focused == nil {
		return ui.EventResult{}
	}
	switch evt.Key.String() {
	case "tab", "shift+tab":
		order := h.focusOrder()
		step := 1
		if evt.Key.String() == "shift+tab" {
			step = -1
		}
		current, focused := -1, h.focused()
		for index, id := range order {
			if focused == id {
				current = index
				break
			}
			if within(focused, id) {
				current = index
			}
		}
		if current < 0 && step < 0 {
			current = 0
		}
		h.focus(order[(current+step+len(order))%len(order)])
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	}
	return ui.EventResult{}
}

// HandleAction switches pages from the strip and reports the shown page.
func (h *Hub) HandleAction(_ ui.EventContext, action ui.Action) ui.EventResult {
	switch action.ID {
	case "tabs.activate":
		if id, ok := action.Payload.(string); ok {
			h.SetActive(Tab(id))
		}
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: ActionTab, Payload: h.active}, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
	case "tabs.enter":
		// Visit the trailing header link, if present, before the page.
		if h.focus != nil {
			target := h.PreferredFocus()
			if order := h.focusOrder(); len(order) > 1 {
				target = order[1]
			}
			h.focus(target)
		}
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	}
	return ui.EventResult{Action: &action}
}

// Semantics names the surface.
func (h *Hub) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleGroup, Label: "Workspace"}
}

var _ ui.Parent = (*Hub)(nil)
var _ ui.ActionHandler = (*Hub)(nil)
