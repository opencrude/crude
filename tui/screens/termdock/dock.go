package termdock

import (
	"strconv"
	"strings"

	"crude/workspace/terminalruntime"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/screens/shellterm"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

const (
	ScreenID  ui.ComponentID = "termdock"
	DividerID ui.ComponentID = "termdock/divider"
	TabsID    ui.ComponentID = "termdock/tabs"
	HeaderID  ui.ComponentID = "termdock/header"
)

const (
	PanelWorkspace = "workspace"
	PanelProblems  = "problems"

	PanelTerminal = "terminal"

	PanelGit = "git"
	// PanelPerformance is the process-level Performance dashboard.
	PanelPerformance = "performance"
)

const (
	dividerH = 1

	// MinRenderableHeight fits the divider, the tab strip, and the smallest terminal grid.
	MinRenderableHeight = dividerH + ui.StripHeight + terminalruntime.MinRows
	terminalLabelWidth  = 18
)

// Actions from the shared bottom-panel header.
const (
	ActionNew        = "terminal.new"
	ActionHide       = "workspace.panel.hide"
	ActionClosePanel = "workspace.panel.close"
	// ActionOpenAsTab and ActionOpenAsWindow move the active surface out of
	// the dock (payload: panel ID).
	ActionOpenAsTab    = "workspace.panel.tab"
	ActionOpenAsWindow = "workspace.panel.window"
)

// Placement icons are shared by the dock and floating window title bars.
var (
	MoveToWindow = ui.ActionIcon{Text: "W", Nerd: "\uf2d2"}     // fa-window_restore
	MoveToTab    = ui.ActionIcon{Text: "T", Nerd: "\uf2d0"}     // fa-window_maximize
	DockWindow   = ui.ActionIcon{Text: "D", Nerd: "\U000f10a9"} // md-dock_bottom
	KillTerminal = ui.ActionIcon{Text: "X", Nerd: "\uf1f8"}     // fa-trash
)

type headerAction struct {
	id    string
	glyph string
	rect  ui.Rect
}

type panelEntry struct {
	id      string
	content ui.Component
}

type headerControl struct {
	ui.Base
	owner   *Screen
	buttons map[string]*ui.IconButton
}

type Screen struct {
	ui.Base
	th          *theme.Theme
	tokens      *ui.TokenSet
	split       *ui.SplitModel
	divider     *ui.SplitDivider
	tabs        *ui.Tabs
	header      *headerControl
	panels      map[string]panelEntry
	activePanel string
	open        bool

	order      []string
	screens    map[string]*shellterm.Screen
	attention  map[string]bool
	active     string
	focused    bool
	renderable bool

	actions   []headerAction
	newButton *ui.IconButton
}

func New(th *theme.Theme) *Screen {
	if th == nil {
		th = theme.DefaultDark()
	}
	tokens := ui.NewTokenSet(th)
	split := ui.NewSplitModel(ui.Vertical)
	split.SetMinSizes(8, MinRenderableHeight)
	s := &Screen{
		Base:      ui.NewBase(ScreenID),
		th:        th,
		tokens:    tokens,
		split:     split,
		divider:   ui.NewSplitDivider(DividerID, split),
		tabs:      ui.NewTabs(TabsID, tokens),
		panels:    make(map[string]panelEntry),
		screens:   make(map[string]*shellterm.Screen),
		attention: make(map[string]bool),
	}
	s.divider.SetTokens(tokens)
	s.divider.SetColorRole(ui.ColorBorder)
	s.divider.SetFill(true)
	s.divider.SetTransparent(true)
	s.tabs.SetChrome(ui.TabsShell)
	s.tabs.SetRuleFullBleed(true)
	s.header = &headerControl{Base: ui.NewBase(HeaderID), owner: s, buttons: make(map[string]*ui.IconButton)}
	s.newButton = ui.NewTabButton(ui.NewID(ScreenID, "new"), "New terminal", ActionNew, tokens)
	return s
}

func (s *Screen) SetTokens(tokens *ui.TokenSet) {
	s.tokens = tokens
	s.divider.SetTokens(tokens)
	s.tabs.SetTokens(tokens)
	s.newButton.SetTokens(tokens)
	for _, button := range s.header.buttons {
		button.SetTokens(tokens)
	}
	for _, panel := range s.panels {
		if consumer, ok := panel.content.(interface{ SetTokens(*ui.TokenSet) }); ok {
			consumer.SetTokens(tokens)
		}
	}
	for _, child := range s.screens {
		if child != nil {
			child.SetTokens(tokens)
		}
	}
}

func (s *Screen) SetTheme(th *theme.Theme) {
	if th == nil {
		return
	}
	s.th = th
	s.SetTokens(ui.NewTokenSet(th))
}

func (s *Screen) SetPanel(id string, content ui.Component) {
	if id == "" || content == nil || id == PanelTerminal {
		return
	}
	s.panels[id] = panelEntry{id: id, content: content}
	if consumer, ok := content.(interface{ SetTokens(*ui.TokenSet) }); ok {
		consumer.SetTokens(s.tokens)
	}
}

func (s *Screen) Panel(id string) ui.Component {
	return s.panels[id].content
}

func (s *Screen) RemovePanel(id string) { delete(s.panels, id) }

func (s *Screen) ShowPanel(id string) bool {
	if id == PanelTerminal {
		if s.Empty() {
			return false
		}
	} else if _, ok := s.panels[id]; !ok {
		return false
	}
	s.activePanel = id
	s.open = true
	s.syncTabs()
	return true
}

func (s *Screen) TogglePanel(id string) bool {
	if s.open && s.activePanel == id {
		s.open = false
		s.focused = false
		return false
	}
	return s.ShowPanel(id)
}

func (s *Screen) ClosePanel()          { s.open, s.focused = false, false }
func (s *Screen) IsOpen() bool         { return s.open }
func (s *Screen) ActivePanel() string  { return s.activePanel }
func (s *Screen) TerminalActive() bool { return s.open && s.activePanel == PanelTerminal }

func (s *Screen) Empty() bool { return len(s.order) == 0 }

func (s *Screen) IDs() []string {
	out := make([]string, len(s.order))
	copy(out, s.order)
	return out
}

func (s *Screen) Contains(id string) bool {
	_, ok := s.screens[id]
	return ok
}

func (s *Screen) ActiveID() string { return s.active }

// TerminalAt preserves the clicked instance, including an inactive tab.
func (s *Screen) TerminalAt(x, y int) string {
	r := s.Bounds()
	x, y = x-r.X, y-r.Y
	tabs := s.tabs.Bounds()
	if y == tabs.Y && x >= tabs.X && x < tabs.X+tabs.W {
		if index, _ := s.tabs.HitTest(x - tabs.X); index >= 0 && index < len(s.order) {
			return s.order[index]
		}
	}
	return s.active
}

func (s *Screen) Number(id string) int {
	if child := s.screens[id]; child != nil && child.Number() > 0 {
		return child.Number()
	}
	for index, existing := range s.order {
		if existing == id {
			return index + 1
		}
	}
	return 0
}

func (s *Screen) Active() *shellterm.Screen {
	if s.active == "" {
		return nil
	}
	return s.screens[s.active]
}

func (s *Screen) SetFocused(v bool) { s.focused = v && s.open }

func (s *Screen) OwnsFocus(id ui.ComponentID) bool {
	if id == ScreenID || id == TabsID || id == DividerID {
		return true
	}
	if panel := s.activeContent(); panel != nil {
		if owner, ok := panel.(interface{ OwnsFocus(ui.ComponentID) bool }); ok && owner.OwnsFocus(id) {
			return true
		}
		if panel.ID() == id || strings.HasPrefix(string(id), string(panel.ID())+"/") {
			return true
		}
	}
	for _, child := range s.screens {
		if child != nil && child.ID() == id {
			return true
		}
	}
	return false
}

func (s *Screen) PreferredFocus() ui.ComponentID {
	if s.TerminalActive() {
		if child := s.Active(); child != nil {
			return child.ID()
		}
	}
	if panel := s.activeContent(); panel != nil {
		if preferred, ok := panel.(interface{ PreferredFocus() ui.ComponentID }); ok {
			return preferred.PreferredFocus()
		}
		return panel.ID()
	}
	return ScreenID
}

func (s *Screen) PrepareResize(first, minMain, minDock int) {
	if minDock < MinRenderableHeight {
		minDock = MinRenderableHeight
	}
	s.split.SetMinSizes(minMain, minDock)
	s.divider.SetCurrentFirst(first)
}

func (s *Screen) Mount(id string, screen *shellterm.Screen) {
	s.mount(id, screen, true)
}

// MountInactive adds a terminal without opening the dock or selecting it over
// another terminal.
func (s *Screen) MountInactive(id string, screen *shellterm.Screen) {
	s.mount(id, screen, false)
}

func (s *Screen) mount(id string, screen *shellterm.Screen, activate bool) {
	if id == "" || screen == nil {
		return
	}
	if _, exists := s.screens[id]; !exists {
		s.order = append(s.order, id)
	}
	s.screens[id] = screen
	screen.SetFloating(false)
	screen.SetTokens(s.tokens)
	if activate || s.active == "" {
		s.active = id
	}
	delete(s.attention, id)
	if activate {
		s.ShowPanel(PanelTerminal)
	} else if s.TerminalActive() {
		s.syncTabs()
	}
}

func (s *Screen) Unmount(id string) *shellterm.Screen {
	screen := s.screens[id]
	if screen == nil {
		return nil
	}
	delete(s.screens, id)
	delete(s.attention, id)
	for i, existing := range s.order {
		if existing == id {
			s.order = append(s.order[:i], s.order[i+1:]...)
			break
		}
	}
	if s.active == id {
		s.active = ""
		if len(s.order) > 0 {
			s.active = s.order[len(s.order)-1]
		}
	}
	if s.Empty() && s.activePanel == PanelTerminal {
		s.ClosePanel()
	}
	s.syncTabs()
	return screen
}

func (s *Screen) SetActive(id string) bool {
	if _, ok := s.screens[id]; !ok {
		return false
	}
	s.active = id
	delete(s.attention, id)
	s.syncTabs()
	return true
}

func (s *Screen) SetAttention(id string, v bool) {
	if _, ok := s.screens[id]; !ok {
		return
	}
	if v && id != s.active {
		s.attention[id] = true
	} else {
		delete(s.attention, id)
	}
	s.syncTabs()
}

func (s *Screen) HasAttention(id string) bool { return s.attention[id] }

func (s *Screen) SetTitle(id, title string) {
	if title == "" {
		return
	}
	if child := s.screens[id]; child != nil {
		child.SetWindowTitle(title)
	}
	s.syncTabs()
}

// SetTooltipFunc supplies the hover text of a terminal tab by terminal ID,
// like every other tab strip: the full name, folder and state.
func (s *Screen) SetTooltipFunc(fn func(id string) string) { s.tabs.SetTooltipFunc(fn) }

func (s *Screen) syncTabs() { s.tabs.SetItems(s.tabItems(), s.active) }

func (s *Screen) tabItems() []ui.TabItem {
	items := make([]ui.TabItem, 0, len(s.order))
	for index, id := range s.order {
		child := s.screens[id]
		if child == nil {
			continue
		}
		numberValue := child.Number()
		if numberValue == 0 {
			numberValue = index + 1
		}
		number := strconv.Itoa(numberValue)
		label := rendering.TruncateVisual(child.TabLabel(s.tokens.NerdFont()), terminalLabelWidth, "…")
		icon, ink := child.TabIcon(s.tokens)
		items = append(items, ui.TabItem{ID: id, Label: label, CompactLabel: "T " + number, Attention: s.attention[id], Icon: icon, IconColor: ink})
	}
	return items
}

func (s *Screen) activeContent() ui.Component {
	if !s.open {
		return nil
	}
	if s.activePanel == PanelTerminal {
		return s.Active()
	}
	return s.panels[s.activePanel].content
}

func (s *Screen) Children() []ui.Component {
	if !s.open || !s.renderable {
		return nil
	}
	out := []ui.Component{}
	if child := s.activeContent(); child != nil {
		out = append(out, child)
	}
	if s.TerminalActive() {
		out = append(out, s.tabs, s.newButton)
	}
	if !s.header.Bounds().Empty() {
		out = append(out, s.header)
	}
	out = append(out, s.divider)
	return out
}

func (s *Screen) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: cs.MaxH})
}

func (s *Screen) Layout(ctx ui.LayoutContext, r ui.Rect) {
	s.SetBounds(r)
	s.renderable = s.open && r.W > 0 && r.H >= MinRenderableHeight
	if !s.renderable {
		s.actions = s.actions[:0]
		s.header.Layout(ctx, ui.Rect{})
		return
	}
	// A phone shows the panel as a whole screen of its tab bar: no resize
	// edge, and no controls that move, float or hide it, which the tab bar
	// and the app bar already do.
	phone := ctx.Phone()
	divider, bodyY := dividerH, dividerH
	if phone {
		divider, bodyY = 0, 1 // a blank row: the tabs do not touch the app bar
	}
	s.divider.Layout(ctx, ui.Rect{X: 0, Y: 0, W: r.W, H: divider})
	bodyH := max(0, r.H-bodyY)
	pad, inner := ui.ContentInset(r.W, s.tokens.PadLR())
	if phone {
		pad, inner = ui.ContentInset(r.W, ui.PhoneMargin)
	}
	nerd := s.tokens.NerdFont()
	iconTab, iconFloat := MoveToTab.ForFont(nerd), MoveToWindow.ForFont(nerd)
	iconHide := ui.ActionIcon{Text: "_", Nerd: "\ueab4"}.ForFont(nerd)

	if s.TerminalActive() && phone {
		s.layoutPhoneTerminal(ctx, r)
		return
	}
	if s.TerminalActive() {
		// First what acts on this terminal, then the list of all terminals,
		// then what moves or hides the panel, as in other editors.
		glyphs := []headerAction{{id: shellterm.ActionClose, glyph: KillTerminal.ForFont(nerd)}, {id: "terminal.picker", glyph: ui.ActionIcon{Text: "=", Nerd: ui.MenuIcon.Nerd}.ForFont(nerd)}, {id: ActionOpenAsTab, glyph: iconTab}, {id: shellterm.ActionPromote, glyph: iconFloat}, {id: ActionHide, glyph: iconHide}}
		s.layoutHeader(ctx, r.W-pad, bodyY, glyphs)
		s.tabs.SetRuleBleed(pad, r.W)
		available := max(0, inner-s.header.Bounds().W-1)
		buttonW := min(5, available)
		tabW := available - buttonW
		s.tabs.Layout(ctx, ui.Rect{X: pad, Y: bodyY, W: tabW, H: ui.StripHeight})
		x := min(tabW, s.tabs.LabelRowEnd())
		s.tabs.Layout(ctx, ui.Rect{X: pad, Y: bodyY, W: x, H: ui.StripHeight})
		// + has one place, beside the other buttons and away from the × of a tab.
		s.newButton.Layout(ctx, ui.Rect{X: pad + tabW, Y: bodyY, W: buttonW, H: 1})
		if child := s.Active(); child != nil {
			// The text of a program starts below the name of its tab.
			child.Layout(ctx, ui.Rect{X: pad, Y: bodyY + ui.StripHeight, W: inner, H: max(0, bodyH-ui.StripHeight)})
		}
		return
	}

	s.actions = s.actions[:0]
	s.header.Layout(ctx, ui.Rect{})
	if child := s.activeContent(); child != nil {
		glyphs := []headerAction{{id: ActionOpenAsTab, glyph: iconTab}, {id: ActionOpenAsWindow, glyph: iconFloat}, {id: ActionHide, glyph: iconHide}}
		if phone {
			glyphs = glyphs[:0]
		}
		if _, ok := child.(interface{ RequestClose() ui.EventResult }); ok {
			glyphs = append(glyphs, headerAction{id: ActionClosePanel, glyph: ui.ActionIcon{Text: "x", Nerd: "\uea76"}.ForFont(nerd)})
		}
		// Settings supplies its own margins. The workspace tools share the
		// composer's text rail, but not its separator geometry.
		switch s.activePanel {
		case PanelWorkspace, PanelGit, PanelProblems, PanelPerformance:
			ctx.DockInset = pad
		default:
			pad, inner = 0, r.W
		}
		s.layoutHeader(ctx, r.W-pad, bodyY, glyphs)
		if panel, ok := child.(interface{ SetDockHeaderInset(int) }); ok {
			panel.SetDockHeaderInset(s.header.Bounds().W)
		}
		child.Layout(ctx, ui.Rect{X: pad, Y: bodyY, W: inner, H: bodyH})
	}
}

// phoneTerminalShort is a phone's screen with so few rows, as above its
// keyboard on its side, that the terminal's text needs them all.
const phoneTerminalShort = 12

// layoutPhoneTerminal gives a phone's screen to the terminal: its text runs
// from edge to edge, as code and pictures do, for every column counts. A blank
// row keeps it from touching the bar above and the bar below. New terminal and
// the terminal's menu are in the app bar, so the row above the text has only
// tabs, and one terminal needs no row.
func (s *Screen) layoutPhoneTerminal(ctx ui.LayoutContext, r ui.Rect) {
	s.actions = s.actions[:0]
	s.header.Layout(ctx, ui.Rect{})
	s.newButton.Layout(ctx, ui.Rect{})
	tabs, top := ui.Rect{}, 0
	if len(s.order) > 1 {
		pad, inner := ui.ContentInset(r.W, ui.PhoneMargin)
		tabs, top = ui.Rect{X: pad, Y: 1, W: inner, H: ui.StripHeight}, 1+ui.StripHeight
		s.tabs.SetRuleBleed(pad, r.W)
	}
	s.tabs.Layout(ctx, tabs)
	room := 0
	if r.H > phoneTerminalShort {
		room = 1
	}
	if child := s.Active(); child != nil {
		child.Layout(ctx, ui.Rect{Y: top + room, W: r.W, H: max(0, r.H-top-2*room)})
	}
}

func (s *Screen) layoutHeader(ctx ui.LayoutContext, width, top int, glyphs []headerAction) {
	actionsW := 0
	for index := range glyphs {
		glyphs[index].rect = ui.Rect{W: rendering.VisibleWidth(glyphs[index].glyph) + 2, H: 1}
		actionsW += glyphs[index].rect.W
	}
	for len(glyphs) > 0 && actionsW > max(0, width-1) {
		actionsW -= glyphs[0].rect.W
		glyphs = glyphs[1:]
	}
	left := 0
	for index := range glyphs {
		glyphs[index].rect.X = left
		left += glyphs[index].rect.W
		id := glyphs[index].id
		button := s.header.buttons[id]
		if button == nil {
			names := map[string]string{
				"terminal.picker": "Choose terminal",
				ActionOpenAsTab:   "Open as tab", ActionOpenAsWindow: "Open as window",
				shellterm.ActionPromote: "Open as window", shellterm.ActionClose: "Kill terminal",
				ActionHide: "Hide panel", ActionClosePanel: "Close panel",
			}
			button = ui.NewIconButton(ui.NewID(HeaderID, id), glyphs[index].glyph, names[id], id, s.tokens)
			s.header.buttons[id] = button
		}
		button.SetGlyph(glyphs[index].glyph)
		button.Layout(ctx, glyphs[index].rect)
	}
	s.actions = append(s.actions[:0], glyphs...)
	s.header.Layout(ctx, ui.Rect{X: width - actionsW, Y: top, W: actionsW, H: 1})
}

func (s *Screen) Paint(buf *surface.CellBuffer, ox, oy int, _ ui.PaintContext) {
	r := s.Bounds()
	bg := cell.NoColor
	if s.tokens != nil {
		bg = s.tokens.Color(ui.ColorBg)
	}
	ui.FillRect(buf, ox, oy, r, cell.BlankCell(bg))
}

func (s *Screen) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if !s.renderable {
		return ui.EventResult{}
	}
	if evt.IsKey() && evt.Key.Code == tea.KeyEsc && !s.TerminalActive() {
		s.ClosePanel()
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: "workspace.panel.closed"}, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint | ui.InvalidateFocus}
	}
	return ui.EventResult{}
}

func (s *Screen) runHeaderAction(id string) ui.EventResult {
	switch id {
	case ActionClosePanel:
		if owner, ok := s.activeContent().(interface{ RequestClose() ui.EventResult }); ok {
			return owner.RequestClose()
		}
	case ActionHide, "terminal.picker":
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: id}, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
	case ActionOpenAsTab, ActionOpenAsWindow:
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: id, Payload: s.activePanel}, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
	case ActionNew:
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: ActionNew}, Invalidate: ui.InvalidatePaint}
	case shellterm.ActionPromote, shellterm.ActionClose:
		if s.active == "" {
			return ui.EventResult{Handled: true}
		}
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: id, Payload: s.active}, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
	}
	return ui.EventResult{Handled: true}
}

func (s *Screen) HandleAction(_ ui.EventContext, action ui.Action) ui.EventResult {
	switch action.ID {
	case ActionNew:
		return s.runHeaderAction(ActionNew)
	case "tabs.activate":
		if !s.TerminalActive() {
			return ui.EventResult{Action: &action}
		}
		id, _ := action.Payload.(string)
		if s.SetActive(id) {
			if child := s.Active(); child != nil {
				return ui.EventResult{Handled: true, Action: &ui.Action{ID: "ui.focus", Payload: child.ID()}, Invalidate: ui.InvalidateLayout | ui.InvalidateFocus | ui.InvalidatePaint}
			}
		}
		return ui.EventResult{Handled: true}
	case "tabs.enter":
		if !s.TerminalActive() {
			return ui.EventResult{Action: &action}
		}
		if child := s.Active(); child != nil {
			return ui.EventResult{Handled: true, Action: &ui.Action{ID: "ui.focus", Payload: child.ID()}, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
		}
		return ui.EventResult{Handled: true}
	case "workspace.panel.closed":
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidateFocus | ui.InvalidatePaint}
	}
	return ui.EventResult{Action: &action}
}

func (header *headerControl) Paint(*surface.CellBuffer, int, int, ui.PaintContext) {}

func (header *headerControl) Children() []ui.Component {
	out := make([]ui.Component, 0, len(header.owner.actions))
	for _, action := range header.owner.actions {
		out = append(out, header.buttons[action.id])
	}
	return out
}

func (header *headerControl) HandleAction(_ ui.EventContext, action ui.Action) ui.EventResult {
	return header.owner.runHeaderAction(action.ID)
}

func (header *headerControl) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleGroup, Label: "Dock actions"}
}

func (s *Screen) Semantics() ui.Semantics {
	label := "Workspace panel"
	if s.TerminalActive() {
		if child := s.Active(); child != nil {
			label = child.Title()
		}
	} else if s.activePanel != "" {
		label = strings.ToUpper(s.activePanel[:1]) + s.activePanel[1:]
	}
	return ui.Semantics{Role: ui.RoleGroup, Label: label, Selected: s.focused}
}

var _ ui.Component = (*Screen)(nil)
var _ ui.Parent = (*Screen)(nil)
var _ ui.ActionHandler = (*Screen)(nil)
