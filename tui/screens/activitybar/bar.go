package activitybar

import (
	"slices"
	"strconv"

	"crude/tui/cell"
	"crude/tui/screens/panelchrome"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

// Width is the fixed activity rail width in cells:
//
//	col 0  outer shell gutter
//	col 1  active marker
//	col 2  gap
//	col 3  view icon
//	col 4  icon breathing room / wide-icon continuation
//	col 5  count on the band's top/bottom row (moves right for a wider icon)
//	col 6  trailing padding
//	col 7  toolbar border (not a pane resize handle)
const Width = 8

const (
	outerGutterCol = 0
	markerCol      = 1
	iconCol        = 3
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
// highlight (hover background, active marker) covers the whole band, so a
// band always reads as a balanced block around its icon rather than a box
// hanging below a top-aligned glyph.
const RowStride = 3

// iconRow is the band-local row carrying the icon. Badges use the row above
// or below it, keeping their raised/lowered position without tiny script glyphs.
const iconRow = RowStride / 2

const ScreenID ui.ComponentID = "activitybar"

const (
	ActionSelect   = "activity.select"
	ActionSettings = "activity.settings"
	ActionOverflow = "activity.overflow"
)

// View is one activity-bar destination.
type View int

const (
	ViewFiles View = iota
	ViewAgents
	ViewWorkspaces
	ViewSkills
	ViewMCP
	ViewRemotes
)

// ID returns the stable identifier of a sidebar view.
func (v View) ID() string {
	switch v {
	case ViewAgents:
		return "agents"
	case ViewWorkspaces:
		return "workspaces"
	case ViewSkills:
		return "skills"
	case ViewMCP:
		return "mcp"
	case ViewRemotes:
		return "remotes"
	default:
		return "files"
	}
}

// ViewFromID is the inverse of View.ID.
func ViewFromID(id string) (View, bool) {
	for view := ViewFiles; view <= ViewRemotes; view++ {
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
	case ViewSkills:
		return "Skills"
	case ViewMCP:
		return "MCP"
	case ViewRemotes:
		return "Remotes"
	default:
		return "Explorer"
	}
}

// Icon returns the rail glyph for the view. Nerd-font codepoints come from
// the same coverage the file tree already relies on; the fallbacks are BMP
// symbols with neutral east-asian width so column math is unaffected.
func (v View) Icon(nerdFont bool) string {
	if nerdFont {
		switch v {
		case ViewAgents:
			// nf-md-robot: a neutral agent glyph instead of one operating
			// system's logo. Present in both the 2.x and 3.x glyph sets;
			// nf-fa-robot (U+F544) is a down-arrow there.
			return "\U000f06a9"
		case ViewSkills:
			return "\uf02d"
		case ViewWorkspaces:
			return "\uf0b1" // nf-fa-briefcase
		case ViewMCP:
			return "\uf1e6"
		case ViewRemotes:
			return "\uf0ac"
		default:
			return "\uf07b" // nf-fa-folder
		}
	}
	switch v {
	case ViewAgents:
		return "◈"
	case ViewSkills:
		return "≡"
	case ViewWorkspaces:
		return "▦"
	case ViewMCP:
		return "⋈"
	case ViewRemotes:
		return "↔"
	default:
		return "▤"
	}
}

// Glyph is the non-nerd-font rail symbol. Kept for callers that only need a
// stable single-cell identity for a view.
func (v View) Glyph() string { return v.Icon(false) }

// SettingsIcon is the manage control pinned to the bottom of the rail.
// nf-fa-cogs is the denser two-cog glyph the Agents entry used to carry;
// a single cog (nf-fa-cog) reads as a one-column speck.
func SettingsIcon(nerdFont bool) string {
	if nerdFont {
		return "\uf085" // nf-fa-cogs
	}
	return "⚙"
}

var views = []View{ViewFiles, ViewAgents, ViewWorkspaces, ViewRemotes, ViewSkills, ViewMCP}

// Views returns the rail order.
func Views() []View { return append([]View(nil), views...) }

// Screen is the VS Code-style left activity rail.
type Screen struct {
	ui.Base
	th                 *theme.Theme
	tokens             *ui.TokenSet
	active             View
	panelOpen          bool
	nerdFont           bool
	badges             map[View]int
	order              []View
	buttons            [ViewRemotes + 1]*railDestination
	settings, overflow *ui.RailButton
	border             *ui.SplitDivider
	children           []ui.Component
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
		order:     Views(),
	}
	for _, view := range views {
		s.buttons[view] = &railDestination{RailButton: ui.NewRailButton(ui.NewID(ScreenID, view.ID()), view.Label(), ActionSelect), view: view}
	}
	s.settings = ui.NewRailButton(ui.NewID(ScreenID, "settings"), "Settings", ActionSettings)
	s.overflow = ui.NewRailButton(ui.NewID(ScreenID, "more"), "More", ActionOverflow)
	s.border = ui.NewSplitDivider(ui.NewID(ScreenID, "border"), nil)
	s.border.SetResizable(false)
	s.SetTokens(s.tokens)
	s.applyTheme(th)
	return s
}

func (s *Screen) Active() View { return s.active }

func (s *Screen) SetActive(v View) { s.active = v }

// SetOrder sets the rail order and keeps the workspace switching views pinned.
func (s *Screen) SetOrder(ids []string) {
	s.order = nil
	for _, id := range ids {
		for _, view := range Views() {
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
// currently mounted. A collapsed panel drops the accent marker so the rail
// shows the toggle state instead of claiming a panel is open.
func (s *Screen) SetPanelOpen(open bool) { s.panelOpen = open }

// PanelOpen reports the last state given to SetPanelOpen.
func (s *Screen) PanelOpen() bool { return s.panelOpen }

// SetBadge sets the pending-item count shown beside a view's icon. Counts
// above 99 collapse to "99+" so the rail never widens past two digits.
func (s *Screen) SetBadge(v View, n int) {
	if s.badges == nil {
		s.badges = map[View]int{}
	}
	s.badges[v] = n
}

// SetTokens applies the rail and its border's theme.
func (s *Screen) SetTokens(tokens *ui.TokenSet) {
	s.tokens = tokens
	s.border.SetTokens(tokens)
	s.border.SetForeground(tokens.TreeBorderFg())
}

func (s *Screen) SetTheme(th *theme.Theme) {
	if th == nil {
		return
	}
	s.th = th
	s.SetTokens(ui.NewTokenSet(th))
	s.applyTheme(th)
}

func (s *Screen) applyTheme(th *theme.Theme) {
	s.nerdFont = panelchrome.NerdFont(th)
}

func (s *Screen) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: Width, H: cs.MaxH})
}

// Children returns the visible buttons and the fixed border.
func (s *Screen) Children() []ui.Component { return s.children }

// Layout places the visible rail buttons and the settings button.
func (s *Screen) Layout(ctx ui.LayoutContext, r ui.Rect) {
	s.SetBounds(r)
	s.children = s.children[:0]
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
		place(s.settings, y, SettingsIcon(s.nerdFont), "", false)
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

func visibleViewCount(height int) int {
	return visibleCount(height, len(views))
}

func (s *Screen) visibleCount(height int) int { return visibleCount(height, len(s.order)) }

func visibleCount(height, total int) int {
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
