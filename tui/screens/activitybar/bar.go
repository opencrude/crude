package activitybar

import (
	"slices"
	"strconv"

	"crude/tui/cell"
	"crude/tui/fileicons"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

// Width is the fixed activity rail width in cells:
//
//	col 0  outer shell gutter
//	col 1  hover inset
//	col 2  gap
//	col 3  view icon
//	col 4  icon breathing room / wide-icon continuation
//	col 5  count on the band's top/bottom row (moves right for a wider icon)
//	col 6  trailing padding
//	col 7  toolbar border (not a pane resize handle)
const Width = 8

const (
	outerGutterCol = 0
	bandStart      = 1
	iconCol        = ui.RailIconColumn
	badgeCol       = 5
	panelPadCol    = 5
	afterIconCol   = 6
	ruleCol        = Width - 1
)

// RowStride is the height of one rail entry. Entries start at the rail's
// first row so the rail reads as a column that begins at the top, and the
// whole band is clickable (a one-row target is too small for a mouse).
//
// The band is odd-height so the glyph sits on its exact middle row: every
// hover highlight covers the whole band, so a
// band always reads as a balanced block around its icon rather than a box
// hanging below a top-aligned glyph.
const RowStride = 3

const ScreenID ui.ComponentID = "activitybar"

const (
	ActionSelect   = "activity.select"
	ActionOverflow = "activity.overflow"
	// ActionErrand opens the workspace helper menu, not a sidebar view.
	ActionErrand = "workspace-errand"
)

// View is one activity-bar destination.
type View int

const (
	ViewFiles View = iota
	ViewAgents
	ViewWorkspaces
	ViewRemotes
	ViewSettings
)

// ID returns the stable identifier of a sidebar view.
func (v View) ID() string {
	switch v {
	case ViewAgents:
		return "agents"
	case ViewWorkspaces:
		return "workspaces"
	case ViewRemotes:
		return "remotes"
	case ViewSettings:
		return "settings"
	default:
		return "files"
	}
}

// ViewFromID is the inverse of View.ID.
func ViewFromID(id string) (View, bool) {
	for view := ViewFiles; view <= ViewSettings; view++ {
		if view.ID() == id {
			return view, true
		}
	}
	return ViewFiles, false
}

func (v View) Label() string {
	switch v {
	case ViewAgents:
		return "Agents"
	case ViewWorkspaces:
		return "Recent Workspaces"
	case ViewRemotes:
		return "Remotes"
	case ViewSettings:
		return "Settings"
	default:
		return "Explorer"
	}
}

// Icon returns the rail glyph for the view. Nerd-font codepoints come from
// the same coverage the file tree already relies on; the fallbacks are ASCII initials.
func (v View) Icon(nerdFont bool) string {
	if v == ViewSettings {
		return SettingsIcon(nerdFont)
	}
	if nerdFont {
		switch v {
		case ViewAgents:
			// nf-md-robot: a neutral agent glyph instead of one operating
			// system's logo. Present in both the 2.x and 3.x glyph sets;
			// nf-fa-robot (U+F544) is a down-arrow there.
			return "\U000f06a9"
		case ViewWorkspaces:
			return "\uf0b1" // nf-fa-briefcase
		case ViewRemotes:
			return "\uf0ac"
		default:
			return fileicons.Folder
		}
	}
	switch v {
	case ViewAgents:
		return "A"
	case ViewWorkspaces:
		return "W"
	case ViewRemotes:
		return "R"
	default:
		return "F"
	}
}

// Title adds a view icon only when the font supports it. The plain
// initial belongs to the bare rail, not a menu with a full label.
func (v View) Title(label string, nerd bool) string {
	return ui.ActionIcon{Nerd: v.Icon(true)}.Prefix(nerd, label)
}

// SettingsIcon is the manage control pinned to the bottom of the rail.
func SettingsIcon(nerdFont bool) string {
	if nerdFont {
		return fileicons.SettingsGear
	}
	return "S"
}

var views = []View{ViewFiles, ViewAgents, ViewWorkspaces, ViewRemotes}

// Views returns the rail order.
func Views() []View { return append(append([]View(nil), views...), ViewSettings) }

// Screen is the VS Code-style left activity rail.
type Screen struct {
	ui.Base
	th        *theme.Theme
	tokens    *ui.TokenSet
	active    View
	panelOpen bool
	nerdFont  bool
	badges    map[View]int
	order     []View
	buttons   [ViewRemotes + 1]*railDestination
	settings  *railDestination
	errand    ui.SpanStyle
	tools     ui.ActionSpans
	overflow  *ui.RailButton
	border    *ui.SplitDivider
	children  []ui.Component
}

func New(th *theme.Theme) *Screen {
	if th == nil {
		th = theme.DefaultDark()
	}
	s := &Screen{
		Base:      ui.NewBase(ScreenID),
		th:        th,
		tokens:    ui.NewTokenSet(th),
		panelOpen: true,
		badges:    map[View]int{},
		order:     append([]View(nil), views...),
	}
	for _, view := range views {
		s.buttons[view] = &railDestination{RailButton: ui.NewRailButton(ui.NewID(ScreenID, view.ID()), view.Label(), ActionSelect), view: view}
	}
	s.settings = &railDestination{RailButton: ui.NewRailButton(ui.NewID(ScreenID, "settings"), "Settings", ActionSelect), view: ViewSettings}
	s.overflow = ui.NewRailButton(ui.NewID(ScreenID, "more"), "More", ActionOverflow)
	s.border = ui.NewSplitDivider(ui.NewID(ScreenID, "border"), nil)
	s.border.SetResizable(false)
	s.SetTokens(s.tokens)
	return s
}

func (s *Screen) Active() View { return s.active }

func (s *Screen) SetActive(v View) { s.active = v }

// SetOrder sets the rail order and keeps the workspace switching views pinned.
func (s *Screen) SetOrder(ids []string) {
	s.order = nil
	for _, id := range ids {
		for _, view := range views {
			if view.ID() == id {
				s.order = append(s.order, view)
				break
			}
		}
	}
	// Workspace switching and backend choice are primary shell navigation,
	// not optional tools. Every projection keeps them directly beneath
	// Agents (or Files when Agents is unpinned), independently of optional
	// shortcut preferences: Files / Agents / Recent Workspaces / Remotes /
	// Skills / MCP.
	s.order = slices.DeleteFunc(s.order, func(view View) bool {
		return view == ViewWorkspaces || view == ViewRemotes
	})
	insert := 0
	for i, view := range s.order {
		if view == ViewFiles && insert == 0 {
			insert = i + 1
		}
		if view == ViewAgents {
			insert = i + 1
			break
		}
	}
	s.order = slices.Insert(s.order, insert, ViewWorkspaces, ViewRemotes)
}

// ViewAt returns the mounted view at a local row of the rail.
func (s *Screen) ViewAt(localY int) (View, bool) {
	for _, child := range s.children {
		if v, ok := child.(*railDestination); ok && v.Bounds().Contains(0, localY) {
			return v.view, true
		}
	}
	return ViewFiles, false
}

// SetPanelOpen reports whether the sidebar panel for the active view is
// currently mounted. A collapsed panel drops the active edge so the rail
// shows the toggle state instead of claiming a panel is open.
func (s *Screen) SetPanelOpen(open bool) { s.panelOpen = open }

// PanelOpen reports the last state given to SetPanelOpen.
func (s *Screen) PanelOpen() bool { return s.panelOpen }

// SetBadge sets the pending-item count shown beside a view's icon. Counts
// above 99 collapse to "99+" so the rail never widens past two digits.
// BadgeCount returns the number shown on a destination, 0 for none.
func (s *Screen) BadgeCount(v View) int { return s.badges[v] }

func (s *Screen) SetBadge(v View, n int) {
	if s.badges == nil {
		s.badges = map[View]int{}
	}
	s.badges[v] = n
}

// SetTokens applies the rail and its border's theme.
func (s *Screen) SetTokens(tokens *ui.TokenSet) {
	s.tokens = tokens
	s.th = tokens.Theme()
	s.nerdFont = tokens.NerdFont()
	s.border.SetTokens(tokens)
	s.border.SetForeground(tokens.TreeBorderFg())
}

func (s *Screen) SetTheme(th *theme.Theme) {
	if th == nil {
		return
	}
	s.SetTokens(ui.NewTokenSet(th))
}

func (s *Screen) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: Width, H: cs.MaxH})
}

// Children returns the visible buttons and the fixed border.
func (s *Screen) Children() []ui.Component { return s.children }

// SetErrand updates the workspace helper. An empty style removes the button.
func (s *Screen) SetErrand(style ui.SpanStyle) bool {
	if s.errand == style {
		return false
	}
	s.errand = style
	return true
}

// ErrandBounds returns the mounted button's full rail-local hit band.
func (s *Screen) ErrandBounds() ui.Rect {
	r, _ := s.tools.Bounds(ActionErrand)
	return r
}

// NeedsAnimation reports whether the visible star follows the activity clock.
func (s *Screen) NeedsAnimation() bool {
	return s.errand.ActivityText != "" && !s.ErrandBounds().Empty()
}

// Layout places sidebar destinations above the pinned workspace tools.
func (s *Screen) Layout(ctx ui.LayoutContext, r ui.Rect) {
	s.SetBounds(r)
	s.children = s.children[:0]
	s.tools.Begin(s.ID(), s.tokens)
	defer s.tools.End()
	if r.Empty() {
		return
	}
	if r.W > ruleCol {
		s.border.Layout(ctx, ui.Rect{X: ruleCol, W: 1, H: r.H})
		s.children = append(s.children, s.border)
	}
	place := func(button *ui.RailButton, y int, icon, badge string, active bool) {
		button.SetTokens(s.tokens)
		button.SetDisplay(icon, badge, active, s.panelOpen)
		button.Layout(ctx, ui.Rect{Y: y, W: min(ruleCol, r.W), H: RowStride})
	}
	count := s.visibleCount(r.H)
	for i, v := range s.order[:count] {
		button := s.buttons[v]
		place(button.RailButton, i*RowStride, v.Icon(s.nerdFont), badgeText(s.badges[v]), v == s.active)
		s.children = append(s.children, button)
	}
	if count < len(s.order) && r.H >= RowStride*2 {
		place(s.overflow, count*RowStride, "…", "", false)
		s.children = append(s.children, s.overflow)
	}
	if y := settingsBandTop(r.H); y >= 0 {
		if s.showErrand(r.H) {
			style := s.errand
			text := " " + s.tokens.Glyphs().Errand + " "
			style.PadLeft = iconCol - bandStart - 1
			if rendering.VisibleWidth(style.ActivityText) != rendering.VisibleWidth(text) {
				style.ActivityText = ""
			}
			band := ui.Rect{X: bandStart, Y: y - RowStride, W: min(ruleCol, r.W) - bandStart, H: RowStride}
			s.tools.Place(ctx, band, text, ActionErrand, "", style)
			s.children = append(s.children, s.tools.Children()...)
		}
		place(s.settings.RailButton, y, ViewSettings.Icon(s.nerdFont), "", s.active == ViewSettings)
		s.children = append(s.children, s.settings)
	}
}

// Paint draws the rail surface behind its children.
func (s *Screen) Paint(buf *surface.CellBuffer, ox, oy int, _ ui.PaintContext) {
	r := s.Bounds()
	if buf == nil || r.Empty() {
		return
	}
	ui.FillRect(buf, ox, oy, r, cell.BlankCell(s.tokens.Color(ui.ColorBg)))
}

type railDestination struct {
	*ui.RailButton
	view View
}

func (b *railDestination) Handle(ctx ui.EventContext, event ui.Event) ui.EventResult {
	result := b.RailButton.Handle(ctx, event)
	if result.Action != nil {
		result.Action.Payload = b.view
	}
	return result
}

func (b *railDestination) HandleControl(ctx ui.EventContext, op ui.ControlOperation) (ui.EventResult, error) {
	result, err := b.RailButton.HandleControl(ctx, op)
	if result.Action != nil {
		result.Action.Payload = b.view
	}
	return result, err
}

func badgeText(n int) string {
	switch {
	case n <= 0:
		return ""
	case n > 99:
		return "99+"
	default:
		return strconv.Itoa(n)
	}
}

// settingsBandTop is the component-local row where the manage gear band
// starts. Empty when the rail is too short to keep a full band below the
// destinations.
func settingsBandTop(height int) int {
	top := height - RowStride
	if top < 0 {
		return -1
	}
	return top
}

// Leave space for More and Settings on the shortest rails. More includes Errand.
func (s *Screen) showErrand(height int) bool {
	return s.errand.Tooltip != "" && height >= 3*RowStride
}

func (s *Screen) visibleCount(height int) int {
	if s.showErrand(height) {
		height -= RowStride
	}
	total := len(s.order)
	available := max(0, height/RowStride-1)
	if available >= total {
		return total
	}
	return max(0, available-1)
}

// SettingsAt reports whether a rail-local row sits on the bottom manage gear.
func SettingsAt(localY, height int) bool {
	top := settingsBandTop(height)
	return top >= 0 && localY >= top && localY < top+RowStride
}

func (s *Screen) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleGroup, Label: "Activity bar", Value: s.active.Label()}
}
