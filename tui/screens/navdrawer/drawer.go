// Package navdrawer paints the phone navigation drawer: a full-height sheet
// with the workspace at the top, the places and actions of the shell as large
// rows, and pinned rows such as Settings at the bottom. It owns no navigation
// state. ActionMsg names the row the person chose; CloseMsg asks to close.
package navdrawer

import (
	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

// ScreenID is the drawer body inside its sheet frame.
const ScreenID ui.ComponentID = "navdrawer"

// Item is one row: a place to go to or an action.
type Item struct {
	ID    string
	Icon  string // shown when Projection.Icons
	Label string
	// Badge is a short count or state at the end of the row.
	Badge string
	// Active marks the place on screen now.
	Active bool
	// Danger marks an action that stops or removes work.
	Danger bool
}

// Section is a group of rows. A thin rule separates sections.
type Section struct {
	Items []Item
}

// Projection is everything the drawer shows.
type Projection struct {
	Title    string // the workspace
	Subtitle string // its branch or location
	Sections []Section
	// Pinned rows stay at the bottom of the sheet.
	Pinned []Item
	// Touch gives every row two lines, so that a finger hits it easily.
	Touch bool
	// Icons shows Item.Icon; the font has Nerd Font icons.
	Icons bool
}

// ActionMsg reports the row the person chose.
type ActionMsg struct {
	Target *Screen
	ID     string
}

// CloseMsg asks the owner to close the drawer.
type CloseMsg struct{ Target *Screen }

// line is one painted line of the scrolling list.
type line struct {
	kind lineKind
	item int // index into Screen.items for lineItem and lineSpacer
}

type lineKind uint8

const (
	lineRule lineKind = iota
	lineItem
	lineSpacer // the second line of a touch row
)

// Screen is the drawer body.
type Screen struct {
	ui.Base
	tokens     *ui.TokenSet
	projection Projection
	items      []Item // sections, then pinned
	pinnedFrom int    // index of the first pinned item
	rows       map[string]*row
	visible    []ui.Component
	lines      []line // the scrolling list
	header     int    // header lines above the list
	listTop    int
	listH      int
	pinnedTop  int
	pitch      int
	offset     int
	cursor     int // keyboard row, -1 when the pointer leads
	hover      int // row under the pointer, -1 for none
}

// New builds an empty drawer.
func New(th *theme.Theme) *Screen {
	if th == nil {
		th = theme.DefaultDark()
	}
	return &Screen{Base: ui.NewBase(ScreenID), tokens: ui.NewTokenSet(th), rows: map[string]*row{}, cursor: -1, hover: -1}
}

// SetTokens follows the shell theme.
func (s *Screen) SetTokens(tokens *ui.TokenSet) {
	if tokens != nil {
		s.tokens = tokens
	}
}

// SetProjection replaces the rows. It keeps the keyboard row on the same item.
func (s *Screen) SetProjection(p Projection) {
	selected := ""
	if s.cursor >= 0 && s.cursor < len(s.items) {
		selected = s.items[s.cursor].ID
	}
	s.projection = p
	s.items = s.items[:0]
	for _, section := range p.Sections {
		s.items = append(s.items, section.Items...)
	}
	s.pinnedFrom = len(s.items)
	s.items = append(s.items, p.Pinned...)
	s.cursor = -1
	for index, item := range s.items {
		if item.ID == selected {
			s.cursor = index
		}
	}
	if s.hover >= len(s.items) {
		s.hover = -1
	}
	s.Layout(ui.LayoutContext{}, s.Bounds())
}

// Select puts the keyboard row on the item with id, for a drawer opened
// from the keyboard. An unknown id selects the first item.
func (s *Screen) Select(id string) {
	s.cursor = -1
	for index, item := range s.items {
		if item.ID == id {
			s.cursor = index
		}
	}
	if s.cursor < 0 && len(s.items) > 0 {
		s.cursor = 0
	}
	s.reveal(s.cursor)
}

// Projection returns what the drawer shows.
func (s *Screen) Projection() Projection { return s.projection }

// Children are the row controls, so that hit testing and touch reach work.
func (s *Screen) Children() []ui.Component { return s.visible }

// Measure fills the sheet.
func (s *Screen) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: cs.MaxH})
}

// Layout places the header, the list and the pinned rows. Touch rows take
// two lines when everything fits that way; a short sheet gives them one line
// and scrolls the list.
func (s *Screen) Layout(_ ui.LayoutContext, r ui.Rect) {
	s.SetBounds(r)
	if r.Empty() {
		s.visible = s.visible[:0]
		return
	}
	pinned := len(s.items) - s.pinnedFrom
	listItems := s.pinnedFrom
	sections := 0
	for _, section := range s.projection.Sections {
		if len(section.Items) > 0 {
			sections++
		}
	}
	rules := max(0, sections-1)
	header := 4 // blank, title, subtitle, blank
	if s.projection.Subtitle == "" {
		header = 3
	}
	pinnedLines := func(pitch int) int {
		if pinned == 0 {
			return 0
		}
		return 1 + pinned*pitch
	}
	need := func(pitch int) int { return header + listItems*pitch + rules + pinnedLines(pitch) }
	s.pitch = 1
	if s.projection.Touch && need(2) <= r.H {
		s.pitch = 2
	}
	if need(s.pitch) > r.H {
		header = min(header, 2) // title and subtitle only
		if r.H < 8 {
			header = 0
		}
	}
	s.header = header
	s.pinnedTop = r.H - pinnedLines(s.pitch)
	s.listTop = header
	s.listH = max(0, s.pinnedTop-s.listTop)
	s.lines = s.lines[:0]
	index := 0
	first := true
	for _, section := range s.projection.Sections {
		if len(section.Items) == 0 {
			continue
		}
		if !first {
			s.lines = append(s.lines, line{kind: lineRule})
		}
		first = false
		for range section.Items {
			s.lines = append(s.lines, line{kind: lineItem, item: index})
			if s.pitch == 2 {
				s.lines = append(s.lines, line{kind: lineSpacer, item: index})
			}
			index++
		}
	}
	s.offset = max(0, min(s.offset, len(s.lines)-s.listH))
	s.placeRows()
}

// placeRows mounts one control per visible row, sized to its lines.
func (s *Screen) placeRows() {
	s.visible = s.visible[:0]
	r := s.Bounds()
	used := map[string]bool{}
	place := func(index, y, h int) {
		item := s.items[index]
		control := s.rows[item.ID]
		if control == nil {
			control = &row{Base: ui.NewBase(ui.NewID(ScreenID, "row/"+item.ID)), screen: s}
			s.rows[item.ID] = control
		}
		control.index = index
		control.SetBounds(ui.Rect{X: 0, Y: y, W: r.W, H: h})
		used[item.ID] = true
		s.visible = append(s.visible, control)
	}
	for y := 0; y < s.listH; y++ {
		at := s.offset + y
		if at >= len(s.lines) {
			break
		}
		l := s.lines[at]
		if l.kind == lineItem {
			h := 1
			if s.pitch == 2 && y+1 < s.listH {
				h = 2
			}
			place(l.item, s.listTop+y, h)
		} else if l.kind == lineSpacer && y == 0 {
			place(l.item, s.listTop, 1) // the top of a scrolled row
		}
	}
	for i := s.pinnedFrom; i < len(s.items); i++ {
		place(i, s.pinnedTop+1+(i-s.pinnedFrom)*s.pitch, s.pitch)
	}
	for id := range s.rows {
		if !used[id] {
			delete(s.rows, id)
		}
	}
}

// Paint draws the whole drawer body; the row controls paint nothing.
func (s *Screen) Paint(buf *surface.CellBuffer, ox, oy int, _ ui.PaintContext) {
	r := s.Bounds()
	if r.Empty() || buf == nil {
		return
	}
	bg := s.tokens.Color(ui.ColorPopupBg)
	ox, oy = ox+r.X, oy+r.Y
	ui.FillRect(buf, ox, oy, ui.Rect{W: r.W, H: r.H}, cell.BlankCell(bg))
	textW := max(0, r.W-4)
	if s.header >= 2 {
		y := 0
		if s.header >= 3 {
			y = 1
		}
		title := rendering.TruncateVisual(s.projection.Title, textW, "…")
		buf.WriteString(ox+2, oy+y, title, s.tokens.Color(ui.ColorFg), bg, cell.AttrBold)
		if s.projection.Subtitle != "" {
			subtitle := rendering.TruncateVisual(s.projection.Subtitle, textW, "…")
			buf.WriteString(ox+2, oy+y+1, subtitle, s.tokens.Color(ui.ColorMuted), bg, 0)
		}
	}
	for y := 0; y < s.listH; y++ {
		at := s.offset + y
		if at >= len(s.lines) {
			break
		}
		switch l := s.lines[at]; l.kind {
		case lineRule:
			s.paintRule(buf, ox, oy+s.listTop+y, r.W, bg)
		case lineItem:
			s.paintItem(buf, ox, oy+s.listTop+y, r.W, l.item, bg)
		}
	}
	if s.pinnedFrom < len(s.items) {
		s.paintRule(buf, ox, oy+s.pinnedTop, r.W, bg)
		for i := s.pinnedFrom; i < len(s.items); i++ {
			s.paintItem(buf, ox, oy+s.pinnedTop+1+(i-s.pinnedFrom)*s.pitch, r.W, i, bg)
		}
	}
}

func (s *Screen) paintRule(buf *surface.CellBuffer, ox, y, w int, bg cell.Color) {
	divider := s.tokens.Color(ui.ColorPopupDivider)
	for x := 2; x < w-2; x++ {
		buf.Set(ox+x, y, cell.NewCell('─', divider, bg, 0))
	}
}

// Only transient keyboard and pointer feedback paint a band. The current
// destination uses its icon, or the label in plain mode.
func (s *Screen) paintItem(buf *surface.CellBuffer, ox, y, w, index int, bg cell.Color) {
	item := s.items[index]
	accent := s.tokens.Color(ui.ColorAccent)
	fill := bg
	if index == s.cursor || s.cursor < 0 && index == s.hover {
		fill = s.tokens.Color(ui.ColorPopupSubtleBg)
	}
	left, right := 1, w-2
	if fill != bg && right > left {
		for x := left; x <= right; x++ {
			buf.Set(ox+x, y, cell.BlankCell(fill))
		}
		if s.projection.Icons {
			// Rounded ends: Powerline half circles in the pill color.
			buf.Set(ox+left, y, cell.NewCell('\ue0b6', fill, bg, 0))
			buf.Set(ox+right, y, cell.NewCell('\ue0b4', fill, bg, 0))
		}
	}
	ink := s.tokens.Color(ui.ColorFg)
	iconInk := s.tokens.Color(ui.ColorMuted)
	attr := cell.Attrs(0)
	if item.Active {
		iconInk = accent
		if !s.projection.Icons || item.Icon == "" {
			ink, attr = s.tokens.ResourceLabel(ink, false)
		}
	}
	if item.Danger {
		ink, iconInk = s.tokens.Color(ui.ColorError), s.tokens.Color(ui.ColorError)
	}
	x := 3
	if s.projection.Icons && item.Icon != "" {
		buf.WriteString(ox+x, y, item.Icon, iconInk, fill, 0)
		x += 3
	}
	badgeW := 0
	if item.Badge != "" {
		badgeW = rendering.VisibleWidth(item.Badge)
		badgeInk := s.tokens.Color(ui.ColorMuted)
		if item.Active {
			badgeInk = accent
		}
		if bx := w - 3 - badgeW; bx > x+2 {
			buf.WriteString(ox+bx, y, item.Badge, badgeInk, fill, 0)
		} else {
			badgeW = 0
		}
	}
	room := w - 3 - x
	if badgeW > 0 {
		room -= badgeW + 1
	}
	if room > 0 {
		buf.WriteString(ox+x, y, rendering.TruncateVisual(item.Label, room, "…"), ink, fill, attr)
	}
}

// Handle moves the keyboard row, chooses rows and scrolls a short sheet.
func (s *Screen) Handle(_ ui.EventContext, evt ui.Event) ui.EventResult {
	switch evt.Kind {
	case ui.EventKey:
		switch evt.Key.Code {
		case tea.KeyDown:
			return s.move(1)
		case tea.KeyUp:
			return s.move(-1)
		case tea.KeyHome:
			s.cursor = -1
			return s.move(1)
		case tea.KeyEnd:
			s.cursor = len(s.items)
			return s.move(-1)
		case tea.KeyEnter, tea.KeySpace:
			if s.cursor >= 0 && s.cursor < len(s.items) {
				return s.choose(s.cursor)
			}
		case tea.KeyEsc:
			return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return CloseMsg{Target: s} }}
		}
	case ui.EventMouseWheel:
		step := 1
		if evt.MouseWheel.Button == tea.MouseWheelUp {
			step = -1
		}
		before := s.offset
		s.offset = max(0, min(s.offset+step*s.pitch, len(s.lines)-s.listH))
		if s.offset != before {
			s.placeRows()
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout}
		}
		return ui.EventResult{Handled: true}
	}
	return ui.EventResult{}
}

func (s *Screen) move(step int) ui.EventResult {
	if len(s.items) == 0 {
		return ui.EventResult{Handled: true}
	}
	next := s.cursor + step
	if s.cursor < 0 && step > 0 {
		next = 0
	}
	if s.cursor < 0 && step < 0 {
		next = len(s.items) - 1
	}
	s.cursor = max(0, min(next, len(s.items)-1))
	s.reveal(s.cursor)
	return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout}
}

// reveal scrolls a list row into view.
func (s *Screen) reveal(index int) {
	if index >= s.pinnedFrom {
		return
	}
	for at, l := range s.lines {
		if l.kind != lineItem || l.item != index {
			continue
		}
		if at < s.offset {
			s.offset = at
		} else if at+s.pitch > s.offset+s.listH {
			s.offset = at + s.pitch - s.listH
		}
		s.offset = max(0, min(s.offset, len(s.lines)-s.listH))
		s.placeRows()
		return
	}
}

func (s *Screen) choose(index int) ui.EventResult {
	id := s.items[index].ID
	return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return ActionMsg{Target: s, ID: id} }}
}

// Semantics names the drawer for the control tools.
func (s *Screen) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleList, Label: "Navigation", Value: s.projection.Title}
}

// row is the press target of one item, including its spacer line.
type row struct {
	ui.Base
	screen *Screen
	index  int
}

func (r *row) Handle(_ ui.EventContext, evt ui.Event) ui.EventResult {
	s := r.screen
	switch evt.Kind {
	case ui.EventMouseClick:
		if evt.MouseClick.Button == tea.MouseLeft && r.index < len(s.items) {
			return s.choose(r.index)
		}
	case ui.EventMouseMotion:
		if s.hover != r.index || s.cursor >= 0 {
			s.hover, s.cursor = r.index, -1
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
		}
		return ui.EventResult{Handled: true}
	case ui.EventMouseWheel:
		return s.Handle(ui.EventContext{}, evt)
	}
	return ui.EventResult{}
}

// TouchTarget lets a finger that lands just beside a row reach it.
func (r *row) TouchTarget() bool { return true }

func (r *row) Semantics() ui.Semantics {
	if r.index >= len(r.screen.items) {
		return ui.Semantics{Role: ui.RoleMenuItem}
	}
	item := r.screen.items[r.index]
	return ui.Semantics{Role: ui.RoleMenuItem, Label: item.Label, Value: item.Badge, Selected: item.Active}
}
