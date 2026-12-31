// Package shelltabs provides the native persistent main application tab bar.
package shelltabs

import (
	"fmt"
	"strconv"
	"time"

	tea "charm.land/bubbletea/v2"
	"crude/tui/cell"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/tui/window"
)

const (
	ScreenID ui.ComponentID = "shelltabs"
	TabsID   ui.ComponentID = "shelltabs/tabs"
)

// RailInset is the empty column the main tab bar leaves between the navigation
// rail's border and its first tab label. Only the label row takes it: the
// baseline keeps spanning the whole content column from the rail, so the rule
// stays put and nothing is left floating to its left. Only this bar takes it;
// the dock, deck, and mode strips sit inside their own chrome and would read as
// misaligned with it.
const RailInset = 1

const (
	// ActionNew starts an agent in a new tab.
	ActionNew = "tabs.new"
	// ActionNewMenu lists what else a new tab can hold.
	ActionNewMenu = "tabs.new-menu"
)

// newWidth and menuWidth are the targets of + and of the arrow beside it, which
// opens the other things that a tab can hold. They stand at the end of the bar
// in line with the buttons of the other panels. There they never move and are
// never beside the × of a tab.
const (
	newWidth  = 3
	menuWidth = 3
	menuShell = 40
)

// Screen hosts the main tab strip. The strip owns its own baseline row and
// fills the whole content column handed to it, so the first label, the active
// underline, and the baseline all start on the same rail column.
type Screen struct {
	ui.Base
	th         *theme.Theme
	tokens     *ui.TokenSet
	tabs       *ui.Tabs
	width      int
	newButton  *ui.IconButton
	menuButton *ui.IconButton
	newEnabled bool
	barFocused bool
	emptyClick time.Time
	emptyX     int
	icon       func(window.Tab) (string, cell.Color)
	status     func(window.Tab) ui.TabStatus
}

// New creates a shell tab bar screen.
func New(th *theme.Theme) *Screen {
	return NewWithID(th, ScreenID)
}

// NewWithID creates an independently mounted main tab strip.
func NewWithID(th *theme.Theme, id ui.ComponentID) *Screen {
	if th == nil {
		th = theme.DefaultDark()
	}
	tokens := ui.NewTokenSet(th)
	t := ui.NewTabs(ui.NewID(id, "tabs"), tokens)
	t.SetChrome(ui.TabsShell)
	b := ui.NewTabButton(ui.NewID(id, "new"), "New agent", ActionNew, tokens)
	menu := ui.NewIconButton(ui.NewID(id, "menu"), ui.DropdownChevron(tokens), "New tab with", ActionNewMenu, tokens)
	return &Screen{
		Base:      ui.NewBase(id),
		th:        th,
		tokens:    tokens,
		tabs:      t,
		newButton: b, menuButton: menu,
	}
}

// SetTokens updates runtime theme tokens.
func (s *Screen) SetTokens(tokens *ui.TokenSet) {
	s.tokens = tokens
	s.tabs.SetTokens(tokens)
	s.newButton.SetTokens(tokens)
	s.menuButton.SetTokens(tokens)
	s.menuButton.SetGlyph(ui.DropdownChevron(tokens))
}

// SetTheme replaces the theme used for spacing and colors.
func (s *Screen) SetTheme(th *theme.Theme) {
	if th == nil {
		return
	}
	s.th = th
	s.SetTokens(ui.NewTokenSet(th))
	s.tabs.SetChrome(ui.TabsShell)
}

// TabsControl returns the underlying Tabs component.
func (s *Screen) TabsControl() *ui.Tabs { return s.tabs }

// SetDraggable opts this main strip into shared drag/drop gesture actions.
func (s *Screen) SetDraggable(v bool) { s.tabs.SetDraggable(v) }

// SetTooltipFunc supplies the hover text of a window tab. The strip asks only
// for the hovered tab, when the shell shows its tooltip.
func (s *Screen) SetTooltipFunc(fn func(window.TabID) string) {
	if fn == nil {
		s.tabs.SetTooltipFunc(nil)
		return
	}
	s.tabs.SetTooltipFunc(func(id string) string {
		value, err := strconv.ParseUint(id, 10, 64)
		if err != nil {
			return ""
		}
		return fn(window.TabID(value))
	})
}

// SetIconFunc supplies the icon of a window tab. One owner resolves it for
// every strip, so a file shows the same icon in each pane and window.
func (s *Screen) SetIconFunc(fn func(window.Tab) (string, cell.Color)) { s.icon = fn }

// SetStatusFunc supplies live status for tabs that represent running work.
func (s *Screen) SetStatusFunc(fn func(window.Tab) ui.TabStatus) { s.status = fn }

func (s *Screen) projectTab(tab window.Tab) ui.TabItem {
	label := tab.DisplayTitle
	if label == "" {
		label = tab.Title
	}
	item := ui.TabItem{ID: TabIDString(tab.ID), Label: label, Detail: tab.LabelDetail, Closable: tab.Closable, Attention: tabAttention(tab)}
	if s.icon != nil {
		item.Icon, item.IconColor = s.icon(tab)
	}
	if s.status != nil {
		item.Status = s.status(tab)
	}
	return item
}

// SetNewButton opts into the retained trailing New session control.
func (s *Screen) SetNewButton(v bool) { s.newEnabled = v }

// NewButtonBounds returns screen-local geometry, empty when not enabled.
func (s *Screen) NewButtonBounds() ui.Rect {
	if !s.newEnabled {
		return ui.Rect{}
	}
	return s.newButton.Bounds()
}

// NewMenuBounds returns the arrow beside +, relative to the bar.
func (s *Screen) NewMenuBounds() ui.Rect {
	if !s.newEnabled {
		return ui.Rect{}
	}
	return s.menuButton.Bounds()
}

// SetProjection updates tab items for the next paint.
func (s *Screen) SetProjection(items []ui.TabItem, activeID string, hoverIndex int, barFocused bool) {
	s.barFocused = barFocused
	s.tabs.SetItems(items, activeID)
	s.tabs.SyncHover(hoverIndex)
	s.tabs.SetBarFocused(barFocused)
}

// SetProjectionFromTabs projects a main-view group's independently selected tabs.
func (s *Screen) SetProjectionFromTabs(tabs []window.Tab, active window.TabID, focused bool) {
	items := make([]ui.TabItem, len(tabs))
	for i, tab := range tabs {
		items[i] = s.projectTab(tab)
	}
	s.SetProjection(items, TabIDString(active), s.tabs.HoverIndex(), focused)
}

// SetProjectionFromWindow builds projections from window tab state.
func (s *Screen) SetProjectionFromWindow(w *window.Window, hoverIndex int, barFocused bool) {
	if w == nil || !w.IsOpen() || w.TabCount() == 0 {
		s.SetProjection(nil, "", -1, false)
		return
	}
	tabs := w.Tabs()
	items := make([]ui.TabItem, len(tabs))
	activeID := ""
	for i, tab := range tabs {
		items[i] = s.projectTab(tab)
		if i == w.ActiveIndex() {
			activeID = items[i].ID
		}
	}
	s.SetProjection(items, activeID, hoverIndex, barFocused)
}

// TabIDString is the stable Tabs control ID for a window tab.
func TabIDString(id window.TabID) string {
	return fmt.Sprintf("%d", uint64(id))
}

func tabAttention(tab window.Tab) bool {
	switch tab.State {
	case window.TabError, window.TabModified, window.TabLoading:
		return true
	default:
		return false
	}
}

func (s *Screen) Children() []ui.Component {
	if s.newEnabled {
		return []ui.Component{s.tabs, s.newButton, s.menuButton}
	}
	return []ui.Component{s.tabs}
}

func (s *Screen) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	h := ui.StripHeight
	if cs.MaxH > 0 && cs.MaxH < h {
		h = cs.MaxH
	}
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: h})
}

func (s *Screen) Layout(_ ui.LayoutContext, r ui.Rect) {
	s.SetBounds(r)
	s.width = max(0, r.W)
	// The strip spans the whole content column so its baseline runs from the
	// navigation rail to the right edge; only the labels take RailInset, which
	// gives the first tab breathing room without moving the rule.
	s.tabs.SetLabelInset(RailInset)
	buttonW, menuW := 0, 0
	if s.newEnabled {
		buttonW = min(s.width, newWidth)
		if s.width >= menuShell {
			menuW = menuWidth // a narrow bar needs the columns for its tabs
		}
	}
	buttonX := s.width - buttonW - menuW
	tabW := buttonX
	if s.newEnabled {
		tabW = max(0, tabW-1) // the × of a last tab never touches +
	}
	s.tabs.SetRuleFullBleed(s.newEnabled)
	s.tabs.SetRuleBleed(0, s.width)
	s.tabs.Layout(ui.LayoutContext{}, ui.Rect{
		X: 0,
		Y: 0,
		W: tabW,
		H: min(ui.StripHeight, max(0, r.H)),
	})
	if s.newEnabled {
		// The empty bar after the last tab takes a double-click of its own.
		bounds := s.tabs.Bounds()
		bounds.W = min(tabW, s.tabs.LabelRowEnd())
		s.tabs.Layout(ui.LayoutContext{}, bounds)
	}
	// Match the tabs' label band. The second row belongs exclusively to the
	// strip baseline; filling it makes the action hang below the other tabs.
	s.newButton.Layout(ui.LayoutContext{}, ui.Rect{X: buttonX, W: buttonW, H: min(1, max(0, r.H))})
	s.menuButton.Layout(ui.LayoutContext{}, ui.Rect{X: buttonX + buttonW, W: menuW, H: min(1, max(0, r.H))})
}

func (s *Screen) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if s.newEnabled && s.barFocused && evt.Kind == ui.EventKey && (evt.Key.String() == "+" || evt.Key.String() == "n") {
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: ActionNew}}
	}
	if s.newEnabled && evt.Kind == ui.EventMouseClick && evt.MouseClick.Button == tea.MouseLeft &&
		ctx.LocalY == 0 && ctx.LocalX >= s.tabs.Bounds().W && ctx.LocalX < s.newButton.Bounds().X {
		now := time.Now()
		double := !s.emptyClick.IsZero() && ctx.LocalX == s.emptyX && now.Sub(s.emptyClick) <= 500*time.Millisecond
		s.emptyClick, s.emptyX = now, ctx.LocalX
		if double {
			s.emptyClick = time.Time{}
			return ui.EventResult{Handled: true, Action: &ui.Action{ID: "tabs.new-buffer"}}
		}
		return ui.EventResult{Handled: true}
	}
	return ui.EventResult{}
}

// Paint is intentionally empty: the strip control paints its own labels and
// baseline (bleeding into the parent-published rule row), so the screen has no
// chrome left of its own to draw.
func (s *Screen) Paint(*surface.CellBuffer, int, int, ui.PaintContext) {}

func (s *Screen) HandleAction(_ ui.EventContext, action ui.Action) ui.EventResult {
	s.emptyClick = time.Time{}
	switch action.ID {
	case "tabs.activate", "tabs.close", "tabs.enter", "tabs.drag", "tabs.drop", "tabs.reorder", ActionNew, ActionNewMenu, "tabs.new-buffer":
		return ui.EventResult{Handled: true, Action: &action}
	}
	return ui.EventResult{Action: &action}
}

// HitTest resolves screen-local X against the tabs control, translating
// through the control's padded bounds so callers work in slot coordinates.
func (s *Screen) HitTest(localX int) (int, bool) {
	return s.tabs.HitTest(localX - s.tabs.Bounds().X)
}

func (s *Screen) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleGroup, Label: "Tab bar", Value: s.tabs.ActiveID()}
}
