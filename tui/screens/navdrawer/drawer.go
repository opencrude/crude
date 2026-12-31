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
	// Alert marks a place that needs the person: its icon takes the error
	// color, and its name stays as calm as the others.
	Alert bool
	// Closable gives a touch row a close control at its end, such as an
	// open file (ActionMsg.Close).
	Closable bool
}

// Section is a group of rows. A touch drawer names it; a thin rule
// separates sections in a drawer for a mouse.
type Section struct {
	Title string
	Items []Item
}

// Projection is everything the drawer shows.
type Projection struct {
	Title    string // the workspace
	Subtitle string // its branch or location
	Counts   string // after Subtitle, which gives way to them
	// Header, when set, makes the workspace name a touch control: its ID and
	// label, such as switching to another workspace.
	Header   Item
	Sections []Section
	// Pinned rows stay at the bottom of the sheet. A short touch sheet puts
	// them at the end of the list instead.
	Pinned []Item
	// Touch gives every row one touch target's height with a large icon,
	// so that a finger hits it easily. The list scrolls when it is longer
	// than the sheet; rows never shrink.
	Touch bool
	// Icons shows Item.Icon; the font has Nerd Font icons.
	Icons bool
}

// ActionMsg reports the row the person chose.
type ActionMsg struct {
	Target *Screen
	ID     string
	Close  bool // the close control of a Closable row
}

// CloseMsg asks the owner to close the drawer.
type CloseMsg struct{ Target *Screen }

// line is one painted line of the scrolling list.
type line struct {
	kind lineKind
	// item is an index into Screen.items for lineItem and lineSpacer, and
	// into Projection.Sections for lineTitle.
	item int
}

type lineKind uint8

const (
	lineRule lineKind = iota
	lineItem
	lineSpacer // a further line of a touch row
	lineTitle
	lineBlank
)

// Screen is the drawer body.
type Screen struct {
	ui.Base
	tokens     *ui.TokenSet
	projection Projection
	items      []Item // sections, then pinned
	pinnedFrom int    // index of the first pinned item
	rows       map[string]*row
	closers    map[string]*closer
	top        *headerRow
	visible    []ui.Component
	lines      []line // the scrolling list
	header     int    // header lines above the list
	listTop    int
	listH      int
	pinnedTop  int
	pinnedIn   bool // the pinned rows are at the end of the list
	pitch      int
	scroll     *ui.ScrollModel
	cursor     int // keyboard row, -1 when the pointer leads
	hover      int // row under the pointer, -1 for none
}

// New builds an empty drawer.
func New(th *theme.Theme) *Screen {
	if th == nil {
		th = theme.DefaultDark()
	}
	s := &Screen{Base: ui.NewBase(ScreenID), tokens: ui.NewTokenSet(th), rows: map[string]*row{}, closers: map[string]*closer{},
		scroll: ui.NewScrollModel(), cursor: -1, hover: -1}
	s.top = &headerRow{Base: ui.NewBase(ui.NewID(ScreenID, "header")), screen: s}
	return s
}

// SetTokens follows the shell theme.
func (s *Screen) SetTokens(tokens *ui.TokenSet) {
	if tokens != nil {
		s.tokens = tokens
	}
}

// SetProjection replaces the rows. It keeps the keyboard row on the same item
// and the list where the person scrolled it.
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

// ItemAt returns the ID of the row at a sheet-local point, or "".
func (s *Screen) ItemAt(x, y int) string {
	for _, child := range s.visible {
		if r, ok := child.(*row); ok && r.Bounds().Contains(x, y) && r.index < len(s.items) {
			return s.items[r.index].ID
		}
	}
	return ""
}

// Children are the row controls, so that hit testing and touch reach work.
func (s *Screen) Children() []ui.Component { return s.visible }

// Measure fills the sheet.
func (s *Screen) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: cs.MaxH})
}

// minTouchList is the least list height that a touch sheet keeps beside
// pinned rows: three touch rows.
const minTouchList = 3 * ui.PhoneTargetRows

// Layout places the header, the list and the pinned rows. A touch row is
// always one touch target tall; the list scrolls. A drawer for a mouse has
// one-line rows with a rule between sections.
func (s *Screen) Layout(_ ui.LayoutContext, r ui.Rect) {
	s.SetBounds(r)
	if r.Empty() {
		s.visible = s.visible[:0]
		return
	}
	s.pitch = 1
	if s.projection.Touch {
		s.pitch = ui.PhoneTargetRows
	}
	pinned := len(s.items) - s.pinnedFrom
	pinnedLines := 0
	if pinned > 0 {
		pinnedLines = 1 + pinned*s.pitch
	}
	s.header = 4 // blank, title, subtitle, then a blank line or a rule
	if s.projection.Subtitle == "" {
		s.header = 3
	} else if s.projection.Touch {
		s.header = touchHeaderLines
	}
	if !s.projection.Touch {
		rules := max(0, s.sectionCount()-1)
		if s.header+s.pinnedFrom+rules+pinnedLines > r.H {
			s.header = min(s.header, 2) // title and subtitle only
		}
	}
	if r.H < 8 {
		s.header = 0
	}
	s.pinnedIn = s.projection.Touch && r.H-s.header-pinnedLines < minTouchList
	s.buildLines()
	if s.pinnedIn {
		pinnedLines = 0
	}
	s.pinnedTop = r.H - pinnedLines
	s.listTop = s.header
	s.listH = max(0, s.pinnedTop-s.listTop)
	s.scroll.SetContent(len(s.lines))
	s.scroll.SetViewport(s.listH)
	s.placeRows()
}

func (s *Screen) sectionCount() int {
	n := 0
	for _, section := range s.projection.Sections {
		if len(section.Items) > 0 {
			n++
		}
	}
	return n
}

// buildLines lists the lines of the scrolling list, top down.
func (s *Screen) buildLines() {
	s.lines = s.lines[:0]
	index := 0
	add := func(count int) {
		for range count {
			s.lines = append(s.lines, line{kind: lineItem, item: index})
			for range s.pitch - 1 {
				s.lines = append(s.lines, line{kind: lineSpacer, item: index})
			}
			index++
		}
	}
	for i, section := range s.projection.Sections {
		if len(section.Items) == 0 {
			continue
		}
		switch {
		case s.projection.Touch && section.Title != "":
			// A row's own first line is the gap below the title.
			s.lines = append(s.lines, line{kind: lineBlank}, line{kind: lineTitle, item: i})
		case len(s.lines) > 0:
			s.lines = append(s.lines, line{kind: lineRule})
		}
		add(len(section.Items))
	}
	if s.pinnedIn {
		s.lines = append(s.lines, line{kind: lineRule})
		add(len(s.items) - s.pinnedFrom)
	}
}

// closeCols is the width of a row's close control at the end of the row: one
// touch target (48 pixels) and no more, because a right thumb reaches the
// rows near that end.
const closeCols = 6

// placeRows mounts one control per visible row, sized to its lines, and one
// per close mark.
func (s *Screen) placeRows() {
	s.visible = s.visible[:0]
	r := s.Bounds()
	if s.header > 0 && s.projection.Touch && s.projection.Header.ID != "" {
		s.top.SetBounds(ui.Rect{W: r.W, H: s.header})
		s.visible = append(s.visible, s.top)
	}
	used := map[string]bool{}
	place := func(index, y, h int) {
		item := s.items[index]
		control := s.rows[item.ID]
		if control == nil {
			control = &row{Base: ui.NewBase(ui.NewID(ScreenID, "row/"+item.ID)), screen: s}
			s.rows[item.ID] = control
		}
		w := r.W
		if s.closable(index) {
			w -= closeCols
			end := s.closers[item.ID]
			if end == nil {
				end = &closer{Base: ui.NewBase(ui.NewID(ScreenID, "close/"+item.ID)), screen: s}
				s.closers[item.ID] = end
			}
			end.index = index
			end.SetBounds(ui.Rect{X: w, Y: y, W: closeCols, H: h})
			s.visible = append(s.visible, end)
		}
		control.index = index
		control.SetBounds(ui.Rect{Y: y, W: w, H: h})
		used[item.ID] = true
		s.visible = append(s.visible, control)
	}
	for y := 0; y < s.listH; y++ {
		at := s.scroll.Offset() + y
		if at >= len(s.lines) {
			break
		}
		l := s.lines[at]
		if l.kind == lineItem {
			place(l.item, s.listTop+y, min(s.pitch, s.listH-y))
		} else if l.kind == lineSpacer && y == 0 {
			// The rest of a row scrolled past the top.
			rest := 1
			for rest < s.listH && at+rest < len(s.lines) && s.lines[at+rest].kind == lineSpacer {
				rest++
			}
			place(l.item, s.listTop, rest)
		}
	}
	if !s.pinnedIn {
		for i := s.pinnedFrom; i < len(s.items); i++ {
			place(i, s.pinnedTop+1+(i-s.pinnedFrom)*s.pitch, s.pitch)
		}
	}
	for id := range s.rows {
		if !used[id] {
			delete(s.rows, id)
			delete(s.closers, id)
		}
	}
}

// closable reports whether the row of item index shows a close control.
func (s *Screen) closable(index int) bool {
	return s.projection.Touch && s.items[index].Closable && s.Bounds().W >= 3*closeCols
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
	s.paintHeader(buf, ox, oy, r.W, bg)
	for y := 0; y < s.listH; y++ {
		at := s.scroll.Offset() + y
		if at >= len(s.lines) {
			break
		}
		switch l := s.lines[at]; l.kind {
		case lineRule:
			s.paintRule(buf, ox, oy+s.listTop+y, r.W, bg)
		case lineTitle:
			title := rendering.TruncateVisual(s.projection.Sections[l.item].Title, max(0, r.W-2*touchIconX), "…")
			buf.WriteString(ox+touchIconX, oy+s.listTop+y, title, s.tokens.Color(ui.ColorMuted), bg, cell.AttrBold)
		case lineItem:
			s.paintItem(buf, ox, oy+s.listTop+y, r.W, l.item, bg, min(s.pitch, s.listH-y), 0)
		case lineSpacer:
			if y == 0 {
				// A row scrolled partly past the top shows its lower part.
				hidden := 0
				for at-hidden-1 >= 0 && s.lines[at-hidden-1].kind == lineSpacer {
					hidden++
				}
				s.paintItem(buf, ox, oy+s.listTop, r.W, l.item, bg, min(s.pitch-hidden-1, s.listH), hidden+1)
			}
		}
	}
	if s.scroll.MaxOffset() > 0 && s.projection.Touch {
		for y := range s.listH {
			buf.Set(ox+r.W-1, oy+s.listTop+y, ui.PhoneScrollbarCell(s.scroll, s.listH, y, s.tokens, bg))
		}
	}
	if s.pinnedFrom < len(s.items) && !s.pinnedIn {
		s.paintRule(buf, ox, oy+s.pinnedTop, r.W, bg)
		for i := s.pinnedFrom; i < len(s.items); i++ {
			s.paintItem(buf, ox, oy+s.pinnedTop+1+(i-s.pinnedFrom)*s.pitch, r.W, i, bg, s.pitch, 0)
		}
	}
}

// paintHeader draws the workspace name over its branch. A touch header is
// one control with its icon at the end and a rule below it.
func (s *Screen) paintHeader(buf *surface.CellBuffer, ox, oy, w int, bg cell.Color) {
	if s.header < 2 {
		return
	}
	textX := 2
	if s.projection.Touch {
		textX = touchIconX // the header lines up with the row icons
	}
	textW := max(0, w-textX-2)
	y := 0
	if s.header >= 3 {
		y = 1
	}
	if s.projection.Touch {
		if icon := s.projection.Header.Icon; icon != "" && s.projection.Header.ID != "" {
			x := w - touchIconX - ui.LargeIconCols
			// Beside both lines, as the icon of every two-line row.
			ui.PaintIcon(buf, ox+x, oy+y, icon, s.tokens.Color(ui.ColorMuted), bg, s.projection.Icons, s.projection.Subtitle != "")
			textW = max(0, x-textX-2)
		}
		s.paintRule(buf, ox, oy+s.header-1, w, bg)
	}
	buf.WriteString(ox+textX, oy+y, rendering.TruncateVisual(s.projection.Title, textW, "…"), s.tokens.Color(ui.ColorFg), bg, cell.AttrBold)
	if s.projection.Subtitle != "" {
		counts := s.projection.Counts
		if counts != "" {
			counts = "  " + counts
		}
		note := rendering.TruncateVisual(s.projection.Subtitle, max(0, textW-rendering.VisibleWidth(counts)), "…") + counts
		buf.WriteString(ox+textX, oy+y+1, rendering.TruncateVisual(note, textW, "…"), s.tokens.Color(ui.ColorMuted), bg, 0)
		if s.projection.Touch {
			ui.LeadTitle(buf, ox+textX, oy+y, ox+textX+textW)
			ui.LeadNote(buf, ox+textX, oy+y+1, ox+textX+textW)
		}
	}
}

// touchHeaderLines is the height of a touch header: a blank row, the name, the
// branch, a blank row and the rule.
const touchHeaderLines = 5

// touchIconX is the column of a row icon in a touch drawer: the phone
// margin plus the inset of the icon inside the active pill.
const touchIconX = 2 * ui.PhoneMargin

func (s *Screen) paintRule(buf *surface.CellBuffer, ox, y, w int, bg cell.Color) {
	divider := s.tokens.Color(ui.ColorPopupDivider)
	for x := ui.PhoneMargin; x < w-ui.PhoneMargin; x++ {
		buf.Set(ox+x, y, cell.NewCell('─', divider, bg, 0))
	}
}

// paintItem paints the row of item index from line y: lines of its pitch
// are visible, the first skip of them scrolled away.
func (s *Screen) paintItem(buf *surface.CellBuffer, ox, y, w, index int, bg cell.Color, lines, skip int) {
	if lines <= 0 {
		return
	}
	if s.projection.Touch {
		s.paintTouchItem(buf, ox, y, w, index, bg, lines, skip)
		return
	}
	s.paintLine(buf, ox, y, w, index, bg)
}

// paintTouchItem paints a touch row of s.pitch lines; see paintItem. The row
// is one target: the current place has a rounded pill, the icon is large and
// the text sits on the middle line.
func (s *Screen) paintTouchItem(buf *surface.CellBuffer, ox, y, w, index int, bg cell.Color, lines, skip int) {
	item := s.items[index]
	fill := bg
	if item.Active || index == s.cursor {
		fill = s.tokens.Color(ui.ColorHover)
		left, right := ox+ui.PhoneMargin, ox+w-ui.PhoneMargin-1
		for row := skip; row < skip+lines && row < s.pitch; row++ {
			ui.PaintRoundedRow(buf, left, y+row-skip, right-left+1, row, s.pitch, fill, bg)
		}
	}
	textRow := s.pitch / 2
	if textRow < skip || textRow >= skip+lines {
		return
	}
	ty := y + textRow - skip
	ink, iconInk, attr := s.tokens.Color(ui.ColorFg), s.tokens.Color(ui.ColorMuted), cell.Attrs(0)
	if item.Active {
		iconInk, attr = s.tokens.Color(ui.ColorAccent), cell.AttrBold
	}
	if item.Danger || item.Alert {
		iconInk = s.tokens.Color(ui.ColorError)
	}
	if item.Danger {
		ink = iconInk
	}
	x := touchIconX
	if s.projection.Icons {
		// Every label starts on one column, also without an icon.
		if item.Icon != "" {
			ui.PaintIcon(buf, ox+x, ty, item.Icon, iconInk, fill, true, false)
		}
		x += ui.LargeIconCols + 2
	}
	right := w - touchIconX
	if s.closable(index) {
		mark := ui.CloseIcon.ForFont(s.projection.Icons)
		markW := rendering.VisibleWidth(mark)
		if s.projection.Icons {
			markW = ui.LargeIconCols
		}
		ui.PaintIcon(buf, ox+right-markW, ty, mark, s.tokens.Color(ui.ColorMuted), fill, s.projection.Icons, false)
		right = w - closeCols - 1 // a badge keeps a column from the cross
	}
	if item.Badge != "" {
		badgeW := rendering.VisibleWidth(item.Badge)
		if bx := right - badgeW; bx > x+2 {
			badgeInk := s.tokens.Color(ui.ColorMuted)
			if item.Active || item.Closable {
				badgeInk = s.tokens.Color(ui.ColorAccent)
			}
			buf.WriteString(ox+bx, ty, item.Badge, badgeInk, fill, 0)
			right = bx - 1
		}
	}
	if room := right - x; room > 0 {
		buf.WriteString(ox+x, ty, rendering.TruncateVisual(item.Label, room, "…"), ink, fill, attr)
	}
}

// Only transient keyboard and pointer feedback paint a band. The current
// destination uses its icon, or the label in plain mode.
func (s *Screen) paintLine(buf *surface.CellBuffer, ox, y, w, index int, bg cell.Color) {
	item := s.items[index]
	accent := s.tokens.Color(ui.ColorAccent)
	fill := bg
	if index == s.cursor || s.cursor < 0 && index == s.hover && !s.projection.Touch {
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
	if item.Danger || item.Alert {
		iconInk = s.tokens.Color(ui.ColorError)
	}
	if item.Danger {
		ink = iconInk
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
		before := s.scroll.Offset()
		s.scroll.ScrollBy(evt.WheelDelta())
		if s.scroll.Offset() != before {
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
	if index >= s.pinnedFrom && !s.pinnedIn {
		return
	}
	for at, l := range s.lines {
		if l.kind != lineItem || l.item != index {
			continue
		}
		if at < s.scroll.Offset() {
			s.scroll.ScrollTo(at)
		} else if at+s.pitch > s.scroll.Offset()+s.listH {
			s.scroll.ScrollTo(at + s.pitch - s.listH)
		}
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

// row is the press target of one item, over all its lines.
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

// closer is the close control at the end of a Closable row.
type closer struct {
	ui.Base
	screen *Screen
	index  int
}

func (c *closer) Handle(_ ui.EventContext, evt ui.Event) ui.EventResult {
	s := c.screen
	switch {
	case evt.Kind == ui.EventMouseWheel:
		return s.Handle(ui.EventContext{}, evt)
	case evt.Kind == ui.EventMouseClick && evt.MouseClick.Button == tea.MouseLeft && c.index < len(s.items):
		id := s.items[c.index].ID
		return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return ActionMsg{Target: s, ID: id, Close: true} }}
	}
	return ui.EventResult{}
}

func (c *closer) Semantics() ui.Semantics {
	label := ""
	if c.index < len(c.screen.items) {
		label = c.screen.items[c.index].Label
	}
	return ui.Semantics{Role: ui.RoleButton, Label: "Close " + label}
}

// headerRow is the workspace name as a touch control (Projection.Header).
type headerRow struct {
	ui.Base
	screen *Screen
}

func (h *headerRow) Handle(_ ui.EventContext, evt ui.Event) ui.EventResult {
	s := h.screen
	if evt.Kind != ui.EventMouseClick || evt.MouseClick.Button != tea.MouseLeft {
		return ui.EventResult{}
	}
	id := s.projection.Header.ID
	return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return ActionMsg{Target: s, ID: id} }}
}

func (h *headerRow) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleButton, Label: h.screen.projection.Header.Label, Value: h.screen.projection.Title}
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
