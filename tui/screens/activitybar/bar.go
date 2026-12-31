package activitybar

import (
	"slices"

	"crude/tui/cell"
	"crude/tui/fileicons"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

// Width is the fixed activity rail width in cells: one button and the toolbar
// border, which is not a pane resize handle.
const Width = ui.RailColumns + 1

const (
	iconCol = ui.RailIconColumn
	ruleCol = Width - 1
)

// RowStride is the height of one rail entry: the row of its icon and the row
// below it. Both rows are clickable, because a target of one row is too small for a mouse.
const RowStride = ui.RailStride

// errandRows is the height of Errand: a row that is clickable too, its icon and
// the line of the plan. The last one is also the upper row of Settings, which
// takes its clicks.
const errandRows = 3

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
			return ui.AgentIcon.Nerd
		case ViewWorkspaces:
			return ui.WorkspaceIcon.Nerd // nf-fa-briefcase
		case ViewRemotes:
			return "\uf0ac"
		default:
			return ui.FolderIcon.Nerd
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
	errand    Errand
	helper    *errandButton
	overflow  *ui.RailButton
	border    *ui.SplitDivider
	children  []ui.Component
}

// Errand is the state of the workspace helper above Settings.
type Errand struct {
	Label   string // the tooltip; without it the rail has no Errand
	Ink     ui.SemanticColor
	Working bool
	// Left is the percentage that is left of the plan of its account, when
	// Metered.
	Left    int
	Metered bool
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
	s.helper = &errandButton{RailButton: ui.NewRailButton(ui.NewID(ScreenID, "errand"), "", ActionErrand)}
	s.helper.SetIconRow(errandRows - 2)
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
// currently mounted. A collapsed panel drops the accent, so the rail
// shows the toggle state instead of claiming a panel is open.
func (s *Screen) SetPanelOpen(open bool) { s.panelOpen = open }

// PanelOpen reports the last state given to SetPanelOpen.
func (s *Screen) PanelOpen() bool { return s.panelOpen }

// BadgeCount returns the number of items of a destination, 0 for none. The
// navigation drawer of a phone shows it; the rail has no room for a number.
func (s *Screen) BadgeCount(v View) int { return s.badges[v] }

// SetBadge sets the number of items of a destination.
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

// SetErrand updates the workspace helper and reports a change.
func (s *Screen) SetErrand(errand Errand) bool {
	if s.errand == errand {
		return false
	}
	s.errand = errand
	return true
}

// ErrandBounds returns the mounted button's full rail-local hit band.
func (s *Screen) ErrandBounds() ui.Rect { return s.helper.Bounds() }

// NeedsAnimation reports whether the visible icon follows the activity clock.
func (s *Screen) NeedsAnimation() bool {
	return s.errand.Working && !s.ErrandBounds().Empty()
}

// Layout places sidebar destinations above the pinned workspace tools.
func (s *Screen) Layout(ctx ui.LayoutContext, r ui.Rect) {
	s.SetBounds(r)
	s.children = s.children[:0]
	s.helper.Layout(ctx, ui.Rect{})
	if r.Empty() {
		return
	}
	if r.W > ruleCol {
		s.border.Layout(ctx, ui.Rect{X: ruleCol, W: 1, H: r.H})
		s.children = append(s.children, s.border)
	}
	place := func(button *ui.RailButton, y int, icon string, active bool) {
		button.SetTokens(s.tokens)
		button.SetDisplay(icon, active, s.panelOpen)
		button.Layout(ctx, ui.Rect{Y: y, W: min(ruleCol, r.W), H: RowStride})
	}
	count := s.visibleCount(r.H)
	for i, v := range s.order[:count] {
		button := s.buttons[v]
		place(button.RailButton, i*RowStride, v.Icon(s.nerdFont), v == s.active)
		s.children = append(s.children, button)
	}
	if count < len(s.order) && s.rowsForEntries(r.H) >= RowStride {
		place(s.overflow, count*RowStride, "…", false)
		s.children = append(s.children, s.overflow)
	}
	if y := settingsBandTop(r.H); y >= 0 {
		if s.showErrand(r.H) {
			s.helper.SetTokens(s.tokens)
			s.helper.SetLabel(s.errand.Label)
			s.helper.SetInk(s.errand.Ink)
			s.helper.tokens, s.helper.state = s.tokens, s.errand
			s.helper.Layout(ctx, ui.Rect{Y: y + 1 - errandRows, W: min(ruleCol, r.W), H: errandRows})
			s.children = append(s.children, s.helper)
		}
		s.settings.SetIconRow(RowStride - 1)
		place(s.settings.RailButton, y, ViewSettings.Icon(s.nerdFont), s.active == ViewSettings)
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

// errandButton is the drop of Errand with the plan of its account below it.
type errandButton struct {
	*ui.RailButton
	tokens *ui.TokenSet
	state  Errand
}

// Paint lowers the drop on every other beat of the clock while Errand works.
func (b *errandButton) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	b.SetDisplay(b.tokens.ErrandMark(b.state.Working && !ui.BlinkOn(ctx.Frame)), false, false)
	b.RailButton.Paint(buf, ox, oy, ctx)
	if r := b.Bounds(); b.state.Metered && !r.Empty() {
		b.PaintMeter(buf, ox, oy+r.Y+r.H-1, b.state.Left)
	}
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

// settingsBandTop is the first row of Settings, whose icon stands on the last
// row of the rail as the first icon stands on the first row. It is negative
// when the rail is too short for it.
func settingsBandTop(height int) int {
	return max(-1, height-RowStride)
}

// Leave space for More and Settings on the shortest rails. More includes Errand.
func (s *Screen) showErrand(height int) bool {
	return s.errand.Label != "" && height >= RowStride+errandRows+1
}

// rowsForEntries is the space above the tools at the bottom.
func (s *Screen) rowsForEntries(height int) int {
	if s.showErrand(height) {
		return height - errandRows - 1
	}
	return max(0, height-RowStride)
}

func (s *Screen) visibleCount(height int) int {
	total := len(s.order)
	available := s.rowsForEntries(height) / RowStride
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
