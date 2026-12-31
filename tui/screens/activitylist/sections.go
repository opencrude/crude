package activitylist

import (
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/screens/panelchrome"
	"crude/tui/surface"
	"crude/tui/ui"
)

// Section is one collapsible part of an accordion sidebar, like a view in
// VS Code's side bar: a header row with a chevron, a title and a count above a
// body that scrolls on its own. Open bodies share the panel height and the
// last open body takes the rest, so a collapsed section below it keeps its
// header at the bottom of the panel.
//
// An untitled first section holds commands above the collapsible sections.
// The owner keeps each section's expanded state. A header click or key
// reports ActionToggleSection; the owner publishes the new state with
// SetSections.
type Section struct {
	ID         string
	Title      string
	Items      []ui.ListItem
	Expanded   bool
	CountRoots bool // keep the header count stable as children appear
	// Quiet marks commands that are not what people open the view for. A
	// phone's floating button then stays calm.
	Quiet bool
	// Empty is the body text while the section has no rows. Without it,
	// an empty titled section stays collapsed until it has rows.
	Empty string
	// Body replaces the rows of a titled section with controls, such as a
	// short form. A search does not open or close it.
	Body SectionBody
}

// SectionBody is the content of a section that holds controls instead of
// rows. It is a child of the panel: the panel gives it the section's body
// rows, and it takes pointer and keyboard input there. Its component ID
// must be BodyID of its section, so the shell knows the sidebar owns its
// focus. When the keyboard leaves it, it sends ActionLeaveBody.
type SectionBody interface {
	ui.Component
	// BodyHeight is the number of rows the body needs at width.
	BodyHeight(width int) int
	// EnterFocus is the control that takes the keyboard when the cursor
	// enters the body from its header, or from below when last is true.
	EnterFocus(last bool) ui.ComponentID
}

// LeaveBody is the payload of ActionLeaveBody: the keyboard leaves the body
// with ID, back to its header or forward to the next header.
type LeaveBody struct {
	ID      ui.ComponentID
	Forward bool
}

// BodyID is the component ID of the body of section id. Controls inside the
// body use IDs below it.
func BodyID(section string) ui.ComponentID { return ui.NewID(bodyRoot, section) }

const bodyRoot ui.ComponentID = ScreenID + "/body"

// InBody reports whether id is a section body or a control inside one.
func InBody(id ui.ComponentID) bool {
	return strings.HasPrefix(string(id), string(bodyRoot)+"/")
}

// section is the retained state of one part of the sidebar list. A plain
// view has one section without a title; it has no header and is always open.
type section struct {
	id, title, empty string
	emptyLines       []string // wrapped message for a titled section
	body             SectionBody
	expanded         bool // the owner's state
	countRoots       bool
	quiet            bool
	closedInSearch   bool // the user collapsed it while a search is shown
	published        []ui.ListItem
	source           []ui.ListItem
	list             *ui.VirtualList
	scrollbar        *ui.ScrollbarControl
	count            int  // resources shown after the search
	open             bool // the body is shown in the current layout
	want             int  // body rows the content asks for
	headerY          int
	bodyY, bodyH     int
}

func newSection(id string, listID, scrollbarID ui.ComponentID, tokens *ui.TokenSet, painter ui.RowPainter) *section {
	inner := ui.NewVirtualList(listID, tokens)
	inner.SetActivateAction(ActionActivate)
	inner.SetSelectionAnchorsScroll(false)
	inner.SetOpaqueRowFill(false)
	inner.SetRowPainter(painter)
	inner.SetRoundRows(ui.ColorBg)
	bar := ui.NewScrollbarControl(scrollbarID, inner.Scroll(), tokens)
	bar.SetPointerTargetSize(ui.ScrollbarWidth)
	return &section{id: id, list: inner, scrollbar: bar, headerY: -1}
}

func (sec *section) titled() bool { return sec.title != "" }

// Use the original rows: filtering a populated section can still show "No matches".
func (sec *section) hasBody() bool { return len(sec.source) != 0 || sec.empty != "" || sec.body != nil }

// setSource retains a snapshot of the unfiltered rows and reports whether
// they changed. Publishing the same slice again, or rows with the same visible
// content, is a no-op, so a per-frame publication costs nothing when the
// owner keeps its rows. Owners never change a published slice in place.
func (sec *section) setSource(items []ui.ListItem) bool {
	if len(sec.published) == len(items) && (len(items) == 0 || &sec.published[0] == &items[0]) {
		return false
	}
	sec.published = items
	if itemsEquivalent(sec.source, items) {
		return false
	}
	sec.source = append([]ui.ListItem(nil), items...)
	return true
}

func (sec *section) firstSelectable() int {
	for index, item := range sec.list.Items() {
		if !item.Disabled {
			return index
		}
	}
	return -1
}

func (sec *section) lastSelectable() int {
	items := sec.list.Items()
	for index, item := range slices.Backward(items) {
		if !item.Disabled {
			return index
		}
	}
	return -1
}

// sidebarList wraps ui.VirtualList with sidebar policy: file-tree row styling,
// picker or navigation activation, hover tracking gated on host hover, and a
// viewport that survives the shell's per-frame relayout (no EnsureVisible
// re-anchoring in Layout).
//
// It is the panel's one focusable collection. A plain view shows one section;
// an accordion view shows titled sections. Up and Down walk across section
// headers and rows, so keyboard focus never has to leave this component.
type sidebarList struct {
	ui.Base
	filterID        ui.ComponentID
	tokens          *ui.TokenSet
	inner           *ui.VirtualList // first scrollable body, excluding leading commands
	sections        []*section
	retained        map[string]*section // accordion sections after the first, by ID
	cursor          int                 // section that holds the keyboard cursor
	onHeader        bool                // the cursor is on that section's header
	filtering       bool
	loading         bool
	activateOnClick bool
	pickerFocus     bool
	hoverID         string
	pointerHeader   bool // a click targets the header but does not leave keyboard ink
	hoverHeader     int  // section whose header the pointer is on, or -1
	hoverY          int
	hoverFold       bool
	lastClickID     string
	lastClickAt     time.Time
	// openedAt and openedX, openedY record the last click that opened a row
	// in a list that opens on one click. The second click of a double click
	// must not open the row that moved under the pointer meanwhile.
	openedAt         time.Time
	openedX, openedY int
	rowActions       bool
	// inset is the leading blank of every row: panelchrome.PadLeft beside
	// the activity rail, none in a panel page, ui.PhoneMargin on a phone.
	// end is the blank at the end of a phone's rows.
	inset, end int
	// phone lays rows out for a finger: touch-target rows on the phone
	// grid and section titles with a blank row above them.
	phone bool
	// fab is the list-local floating action button that stands for a
	// phone's one leading command, such as New Agent (place).
	fab     ui.Rect
	fabItem ui.ListItem
}

// headerRows is the height of a section header down to its title: the title
// row, with a blank row above it on a phone.
func (l *sidebarList) headerRows() int {
	if l.phone {
		return 2
	}
	return 1
}

// headerTail is the blank row below the title of a closed section on a
// phone: without rows of its own, the header is a touch target alone.
func (l *sidebarList) headerTail(sec *section) int {
	if l.phone && !sec.open {
		return ui.PhoneTargetRows - l.headerRows()
	}
	return 0
}

func newSidebarList(root ui.ComponentID, tokens *ui.TokenSet) *sidebarList {
	l := &sidebarList{Base: ui.NewBase(ui.NewID(root, "list")), tokens: tokens, hoverHeader: -1, retained: map[string]*section{}, inset: panelchrome.PadLeft}
	l.filterID = ui.NewID(root, "filter")
	first := newSection("", l.ID()+"/inner", ui.NewID(root, "scrollbar"), tokens, l.paintRow)
	l.inner, l.sections = first.list, []*section{first}
	return l
}

func (l *sidebarList) accordion() bool { return len(l.sections) > 1 || l.sections[0].titled() }

func (l *sidebarList) hasCommands() bool { return len(l.sections) > 1 && !l.sections[0].titled() }

// firstVisible skips an untitled command block when the search hides its rows.
func (l *sidebarList) firstVisible() int {
	if l.hasCommands() && len(l.sections[0].list.Items()) == 0 {
		return 1
	}
	return 0
}

func (l *sidebarList) active() *section {
	if l.cursor < 0 || l.cursor >= len(l.sections) {
		l.cursor, l.onHeader = 0, false
	}
	return l.sections[l.cursor]
}

// usePlain shows one untitled section and reports whether the shape changed.
func (l *sidebarList) usePlain() bool {
	first := l.sections[0]
	if len(l.sections) == 1 && first.id == "" && !first.titled() {
		return false
	}
	l.sections = []*section{first}
	l.inner = first.list
	first.id, first.title, first.empty, first.expanded, first.closedInSearch = "", "", "", true, false
	first.body = nil
	first.countRoots = false
	first.headerY = -1
	l.cursor, l.onHeader, l.hoverHeader = 0, false, -1
	return true
}

// useSections shows titled sections in order. It reports whether the shape
// changed (the rows must be filtered again) and whether anything else that
// paints changed: an expanded state or an empty text. Sections keep their
// rows, selection and scroll by ID.
func (l *sidebarList) useSections(specs []Section) (shape, changed bool) {
	if len(specs) == 0 {
		return l.usePlain(), false
	}
	same := len(specs) == len(l.sections)
	for index := 0; same && index < len(specs); index++ {
		same = l.sections[index].id == specs[index].ID
	}
	if !same {
		next := make([]*section, len(specs))
		for index, spec := range specs {
			switch {
			case index == 0:
				next[index] = l.sections[0]
			case l.retained[spec.ID] != nil:
				next[index] = l.retained[spec.ID]
			default:
				sec := newSection(spec.ID, ui.NewID(l.ID(), spec.ID), ui.NewID(l.sections[0].scrollbar.ID(), spec.ID), l.tokens, l.paintRow)
				l.retained[spec.ID] = sec
				next[index] = sec
			}
		}
		l.sections = next
		l.cursor, l.onHeader, l.hoverHeader = 0, false, -1
	}
	for index, spec := range specs {
		sec := l.sections[index]
		if sec.id != spec.ID || sec.title != spec.Title || sec.countRoots != spec.CountRoots || sec.body != spec.Body {
			same = false
		}
		changed = changed || sec.empty != spec.Empty || sec.expanded != spec.Expanded || sec.quiet != spec.Quiet
		sec.quiet = spec.Quiet
		sec.id, sec.title, sec.empty, sec.expanded, sec.body = spec.ID, spec.Title, spec.Empty, spec.Expanded, spec.Body
		sec.countRoots = spec.CountRoots
	}
	l.inner = l.sections[0].list
	if l.hasCommands() {
		l.inner = l.sections[1].list
	}
	return !same, changed
}

// isOpen is the one rule for showing a body: plain sections are always open;
// a search reveals available bodies unless the user closed them during it.
func (l *sidebarList) isOpen(sec *section) bool {
	switch {
	case !sec.titled():
		return true
	case sec.body != nil:
		return sec.expanded
	case !sec.hasBody():
		return false
	case l.filtering:
		return !sec.closedInSearch
	}
	return sec.expanded
}

// settleCursor keeps the cursor on a row that exists after the rows change.
func (l *sidebarList) settleCursor() {
	sec := l.active()
	if !l.accordion() {
		l.onHeader = false
		return
	}
	if l.onHeader || sec.firstSelectable() >= 0 {
		return
	}
	for index, other := range l.sections {
		if l.isOpen(other) && other.firstSelectable() >= 0 {
			l.cursor = index
			return
		}
	}
	l.cursor, l.onHeader = l.firstVisible(), true
}

func (l *sidebarList) SetTokens(tokens *ui.TokenSet) {
	l.tokens = tokens
	for _, sec := range l.sections {
		sec.list.SetTokens(tokens)
		sec.scrollbar.SetTokens(tokens)
	}
	for _, sec := range l.retained {
		sec.list.SetTokens(tokens)
		sec.scrollbar.SetTokens(tokens)
	}
}

func (l *sidebarList) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: cs.MaxH})
}

// Only keyboard movement reveals selection. Per-frame Layout and wheel
// browsing preserve the row-based viewport, including a clipped path row.
func (l *sidebarList) Layout(ctx ui.LayoutContext, r ui.Rect) {
	l.SetBounds(r)
	for _, sec := range l.sections {
		if sec.open && sec.body == nil {
			sec.list.SetChecksInside(l.inset > 0 && !l.phone)
			sec.list.Layout(ctx, ui.Rect{Y: sec.bodyY, W: r.W, H: sec.bodyH})
		} else {
			sec.list.Layout(ctx, ui.Rect{})
		}
	}
}

// place gives every header one row and divides the rest between the open
// bodies. A body asks for its content height; when they all fit, the last
// open body takes the slack. Otherwise a section body of controls, which
// cannot scroll, keeps the rows it needs first; then lists smaller than an
// equal share keep their size and the others share what is left.
func (l *sidebarList) place(width, height int) {
	bodies := l.sections
	l.fab = ui.Rect{}
	if item, ok := l.fabCommand(); ok {
		// A phone shows its one command as a floating action button at
		// the bottom right, as native apps do, not as the first row. The
		// rows end one row above it, so the button never covers a row.
		commands := bodies[0]
		commands.bodyH, commands.open = 0, false
		w := min(width-l.inset-l.end, ui.FABWidth(item.Icon, item.Label))
		l.fab = ui.Rect{X: width - l.end - w, Y: max(0, height-1-ui.PhoneTargetRows), W: w, H: ui.PhoneTargetRows}
		l.fabItem = item
		height = max(0, l.fab.Y-1)
		bodies = bodies[1:]
	} else if l.hasCommands() {
		// Reserve only the command rows, never a header or an empty state.
		commands := bodies[0]
		commands.bodyH = min(height, commands.list.Scroll().Content())
		commands.open = commands.bodyH > 0
		height -= commands.bodyH
		bodies = bodies[1:]
	}
	avail, open, total := height, 0, 0
	for _, sec := range bodies {
		sec.open, sec.bodyH = l.isOpen(sec), 0
		if sec.titled() {
			avail -= l.headerRows() + l.headerTail(sec)
		}
		if sec.open {
			sec.want = max(1, sec.list.Scroll().Content())
			if sec.body != nil {
				sec.want = max(1, sec.body.BodyHeight(width))
			} else if sec.titled() && len(sec.list.Items()) == 0 {
				sec.emptyLines = rendering.WordWrap(l.emptyText(sec), max(1, width-2*l.emptyInset()))
				sec.want = max(1, len(sec.emptyLines))
			}
			open++
			total += sec.want
		}
	}
	avail = max(0, avail)
	switch {
	case open == 0:
	case total <= avail:
		last := -1
		for index, sec := range bodies {
			if sec.open {
				sec.bodyH, last = sec.want, index
			}
		}
		// A phone page reads from the top: closed sections follow the rows
		// above them instead of standing at the bottom of the screen.
		if !l.phone || last == len(bodies)-1 {
			bodies[last].bodyH += avail - total
		}
	default:
		left, remaining := 0, avail
		for _, sec := range bodies {
			switch {
			case !sec.open:
			case sec.body != nil:
				sec.bodyH = min(sec.want, remaining)
				remaining -= sec.bodyH
			default:
				sec.bodyH = -1
				left++
			}
		}
		for left > 0 {
			share, settled := remaining/left, false
			for _, sec := range bodies {
				if sec.open && sec.bodyH < 0 && sec.want <= share {
					sec.bodyH, remaining, left, settled = sec.want, remaining-sec.want, left-1, true
				}
			}
			if settled {
				continue
			}
			extra := remaining - share*left
			for _, v := range slices.Backward(bodies) {
				if sec := v; sec.open && sec.bodyH < 0 {
					sec.bodyH, extra = share+extra, 0
				}
			}
			left = 0
		}
	}
	y := 0
	for _, sec := range l.sections {
		sec.headerY = -1
		if sec.titled() {
			y += l.headerRows()
			sec.headerY = y - 1 // the title row
			y += l.headerTail(sec)
		}
		sec.bodyY = y
		y += sec.bodyH
	}
	if sec := l.active(); !l.onHeader && !sec.open {
		l.onHeader = sec.titled()
	}
}

// fabCommand is the command a phone shows as a floating action button:
// the only row of the leading command block, while no search runs.
func (l *sidebarList) fabCommand() (ui.ListItem, bool) {
	if !l.phone || l.filtering || !l.hasCommands() {
		return ui.ListItem{}, false
	}
	rows := l.sections[0].list.Items()
	if len(rows) != 1 {
		return ui.ListItem{}, false
	}
	item, ok := rows[0].Payload.(ui.ListItem)
	return item, ok && item.Command && !item.Disabled
}

// hitAt resolves a list-local row to a section and whether it is the header.
func (l *sidebarList) hitAt(localY int) (int, bool) {
	for index, sec := range l.sections {
		if sec.titled() && localY >= 0 && localY < l.Bounds().H && localY <= sec.headerY+l.headerTail(sec) && localY > sec.headerY-l.headerRows() {
			return index, true
		}
		if sec.open && localY >= sec.bodyY && localY < sec.bodyY+sec.bodyH {
			return index, false
		}
	}
	return -1, false
}

// rowAt is the row under a list-local row, if any.
func (l *sidebarList) rowAt(localY int) (*section, ui.VirtItem, bool) {
	index, header := l.hitAt(localY)
	if index < 0 || header {
		return nil, ui.VirtItem{}, false
	}
	sec := l.sections[index]
	item, ok := sec.list.ItemAtViewportRow(localY - sec.bodyY)
	return sec, item, ok
}

func (l *sidebarList) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	ctx.Focused = ctx.Focused || l.pickerFocus
	r := l.Bounds()
	if r.Empty() || buf == nil {
		return
	}
	for index, sec := range l.sections {
		if sec.headerY >= 0 && sec.headerY < r.H {
			state := ui.StateDefault
			switch {
			case ctx.Focused && !l.pointerHeader && l.onHeader && l.cursor == index:
				state = ui.StateFocused
			case ctx.Hovered && l.hoverHeader == index:
				state = ui.StateHovered
			}
			header, check := l.sectionHeader(sec)
			if body, ok := sec.body.(interface{ HeaderDetail() string }); ok && header.Expanded {
				header.Detail = body.HeaderDetail()
			}
			header.Paint(buf, ox+r.X, oy+r.Y, l.tokens, state)
			if !check.Empty() {
				sec.list.SelectionHeader().Paint(buf, ox+r.X, oy+r.Y, check, l.tokens)
			}
		}
		if !sec.open || sec.bodyH <= 0 || sec.body != nil {
			continue
		}
		if len(sec.list.Items()) == 0 {
			if text := l.emptyText(sec); text != "" {
				if !l.accordion() {
					state := ui.EmptyState{Title: text}
					if l.filtering {
						state = ui.NoMatches
					}
					state.Paint(buf, ox+r.X, oy+r.Y, ui.Rect{X: l.inset, Y: sec.bodyY, W: r.W - l.inset - l.end, H: sec.bodyH}, l.tokens, l.tokens.Color(ui.ColorBg), l.phone)
					continue
				}
				x := l.emptyInset()
				for i, line := range sec.emptyLines[:min(len(sec.emptyLines), sec.bodyH)] {
					buf.WriteString(ox+r.X+x, oy+r.Y+sec.bodyY+i, line, l.tokens.Color(ui.ColorMuted), l.tokens.Color(ui.ColorBg), 0)
				}
			}
			continue
		}
		rows := ctx
		rows.Focused = ctx.Focused && l.cursor == index && !l.onHeader
		rows.Hovered = ctx.Hovered && l.hoverID != "" && l.hoverY >= sec.bodyY && l.hoverY < sec.bodyY+sec.bodyH
		if ctx.Hovered && l.hoverID != "" && !rows.Hovered {
			rows.Focused = false
		}
		sec.list.PaintWithHover(buf, ox+r.X, oy+r.Y, rows, l.hoverY-sec.bodyY)
	}
	ui.PaintFAB(buf, ox+r.X, oy+r.Y, l.fab, l.fabItem.Icon, l.fabItem.Label, l.sections[0].quiet, l.tokens, l.tokens.Color(ui.ColorBg))
}

// RowAnchor is the row or the header that the keys act on.
func (l *sidebarList) RowAnchor() (ui.Rect, bool) {
	sec := l.active()
	if l.onHeader {
		return ui.Rect{X: l.inset, Y: sec.headerY, W: 1, H: 1}, sec.headerY >= 0
	}
	row, ok := sec.list.RowAnchor()
	row.Y += sec.bodyY
	return row, ok && sec.open
}

func (l *sidebarList) emptyInset() int {
	if l.phone {
		return l.inset
	}
	return 1
}

func (l *sidebarList) emptyText(sec *section) string {
	switch {
	case l.filtering:
		return "No matches"
	case sec.titled():
		return sec.empty
	case l.loading:
		return ""
	}
	return emptyStateText
}

// The check starts in the same column as the row checks. Only the title
// and chevron toggle the section. Browsing uses the entire header.
func (l *sidebarList) sectionHeader(sec *section) (ui.DisclosureRow, ui.Rect) {
	r := l.Bounds()
	if !sec.titled() || sec.headerY < 0 || sec.headerY >= r.H {
		return ui.DisclosureRow{}, ui.Rect{}
	}
	header := ui.DisclosureRow{Y: sec.headerY, W: r.W, H: 1, Inset: l.inset, Label: sec.title, Count: sec.count, Expanded: sec.open && sec.bodyH > 0, Phone: l.phone}
	if !l.rowActions || !header.Expanded || sec.body != nil || sec.list.Marks().Count() == 0 {
		return header, ui.Rect{}
	}
	keep := rendering.VisibleWidth(sec.title) + 2*l.inset + ui.DisclosureMarkWidth
	line := header.Rect
	if !l.phone {
		line.X, line.W = line.X+l.inset, line.W-l.inset
	}
	check, rest := sec.list.SelectionHeader().Split(line, min(keep, max(5, r.W-7)))
	if !check.Empty() {
		header.Rect, header.Count = rest, 0
	}
	return header, check
}

func (l *sidebarList) paintRow(buf *surface.CellBuffer, x, y, w int, row ui.VirtItem, localRow int, cursor ui.ControlState, ctx ui.PaintContext, tokens *ui.TokenSet) {
	item := row.Payload.(ui.ListItem)
	if item.Spacer {
		return
	}
	if l.phone {
		item = phoneRow(item)
		var ok bool
		if localRow, ok = l.phoneLine(buf, x, y, w, row, item, localRow, cursor, tokens); !ok {
			return
		}
		// A finger has no focus ring and no hover: the row keeps its own
		// look, and the page answers a press with a ripple.
		if cursor == ui.StateFocused && !l.pickerFocus {
			cursor = ui.StateDefault
		}
		ctx.Hovered = false
	}
	if item.Separator {
		line := strings.Repeat(string(ui.FirstRune(tokens.Glyphs().BorderH, '─')), max(0, w))
		buf.WriteString(x, y, line, tokens.Color(ui.ColorBorder), cell.NoColor, 0)
		return
	}
	if item.Header {
		// The blank row above it divides the groups. A line would only repeat it.
		label := rendering.TruncateLine(item.Label, max(1, w-2))
		buf.WriteString(x+l.inset, y, label, tokens.Color(ui.ColorMuted), cell.NoColor, 0)
		return
	}
	state := ui.StateDefault
	switch {
	case item.Disabled:
		state = ui.StateDisabled
	case cursor == ui.StateFocused:
		state = ui.StateFocused
	case item.ID == l.hoverID && ctx.Hovered:
		state = ui.StateHovered
	}
	fg, bg, attr := panelchrome.RowColors(tokens, state)
	if tokens.Chips() {
		attr = 0 // the fill says it
	}
	if item.Active && state == ui.StateDefault {
		bg = tokens.Color(ui.ColorSelection)
	}
	if row.Marked() {
		bg, attr = tokens.Color(ui.ColorSelection), cell.AttrBold
	}
	// Commands remain recognizable as controls after focus/hover moves to a
	// resource or the main pane. They are not a selected-resource highlight.
	if item.Command && state != ui.StateFocused && state != ui.StateHovered {
		bg = tokens.Color(ui.ColorSubPaneBg)
	}
	if l.phone {
		// phoneLine painted the row's card; the text sits on it.
		bg = l.phoneFill(item, row, state, tokens)
	} else if !bg.IsDefault() {
		ui.FillRect(buf, 0, 0, ui.Rect{X: x, Y: y, W: w, H: 1}, cell.BlankCell(bg))
	}
	parts := l.rowParts(item, w)
	if localRow > 0 {
		indent, end := parts.labelX, 1
		if l.phone {
			end = l.end
		}
		if item.Prose {
			// A sentence reads from its start: it sits under the label and
			// loses its end, where a path keeps both of its ends.
			text := rendering.TruncateVisual(item.Subtitle, max(0, w-indent-end), "…")
			buf.WriteString(x+indent, y, text, tokens.Color(ui.ColorMuted), bg, 0)
		} else {
			path := rendering.TruncateMiddleVisual(item.Subtitle, max(0, w-indent-end), "…")
			buf.WriteString(x+indent, y, path, tokens.Color(ui.ColorMuted), bg, 0)
		}
		if l.phone {
			ui.LeadNote(buf, x+indent, y, x+w-end)
		}
		return
	}
	if parts.prefix != "" && !l.phone {
		buf.WriteString(x+l.inset, y, parts.prefix, tokens.TreeIndentFg(), bg, 0)
	}
	// A status glyph keeps its own tone. Only a destination icon carries
	// the open state; without one, put that emphasis on the label.
	hasIcon := parts.iconX >= 0
	if item.Active && (!hasIcon || strings.TrimSpace(item.Icon) == "" || item.IconTone != ui.ColorFg) && !item.Disabled {
		if !tokens.Chips() {
			fg, attr = tokens.ResourceLabel(fg, l.pickerFocus && state == ui.StateFocused)
		}
	}
	if hasIcon {
		role := item.IconTone
		if role == ui.ColorFg {
			role = ui.ColorMuted
			if item.Active || item.Command {
				role = ui.ColorAccent
			}
		}
		iconFG := tokens.Color(role)
		if item.Disabled {
			iconFG = fg
		}
		// A phone row draws its icon large, centred beside both lines of
		// a two-line row.
		ui.PaintIcon(buf, x+parts.iconX, y, item.Icon, iconFG, bg, l.phone, item.Subtitle != "")
	}
	if parts.labelW <= 0 {
		return
	}
	cx := x + parts.labelX
	label := rendering.TruncateVisual(item.Label, max(1, parts.labelW), "…")
	end := buf.WriteString(cx, y, label, fg, bg, attr)
	if item.LabelSuffix != "" && label == item.Label && cx+parts.labelW-end > 3 {
		ink := tokens.Color(ui.ColorMuted)
		if state == ui.StateFocused {
			ink = fg
		}
		suffix := rendering.TruncateVisual(" · "+item.LabelSuffix, cx+parts.labelW-end, "…")
		buf.WriteString(end, y, suffix, ink, bg, 0)
	}
	if parts.detail != "" {
		buf.WriteString(x+parts.detailX, y, parts.detail, detailColor(item, tokens), bg, 0)
	}
	if parts.badges != "" {
		buf.WriteString(x+parts.badgeX, y, parts.badges, tokens.Color(ui.ColorMuted), bg, 0)
	}
	if !parts.fold.Empty() {
		ink := tokens.Color(ui.ColorMuted)
		if !item.Disabled && ctx.Hovered && item.ID == l.hoverID && l.hoverFold {
			ink = tokens.Color(ui.ColorAccent)
		}
		buf.WriteString(x+parts.fold.X, y, ui.AccordionChevron(tokens, !item.Folded), ink, bg, 0)
	}
	if l.phone && item.Subtitle != "" {
		ui.LeadTitle(buf, cx, y, x+w-l.end)
	}
}

// rowParts places the parts of a row's first line, in row-local columns:
// tree connectors, the icon, the label, then the count badges, the fold
// chevron and the detail at the end. Paint and pointer hit tests share it,
// so a fold target is exactly where its chevron is drawn. Nothing reserves
// a column at the start for a chevron.
type rowParts struct {
	prefix         string // tree connectors
	iconX          int    // -1 without an icon
	labelX, labelW int
	badges         string
	badgeX         int
	fold           ui.Rect // the chevron; empty when the row cannot fold
	foldHit        ui.Rect // the badges and the chevron, one touch target
	detail         string
	detailX        int
}

// phoneLine paints the parts of a phone row that span its rows: the card of
// a command and the fill of a marked row, rounded at the row's ends, and a
// group title on the row's last line. It returns the text line of localRow
// (0 for the label, 1 for the second line) and false for a padding row.
func (l *sidebarList) phoneLine(buf *surface.CellBuffer, x, y, w int, row ui.VirtItem, item ui.ListItem, localRow int, cursor ui.ControlState, tokens *ui.TokenSet) (int, bool) {
	height := max(1, row.Height)
	switch {
	case item.Separator:
		return 0, false // the spacing alone separates groups
	case item.Header:
		if localRow != height-1 {
			return 0, false
		}
		label := rendering.TruncateVisual(item.Label, max(1, w-2*l.inset), "…")
		buf.WriteString(x+l.inset, y, label, tokens.Color(ui.ColorMuted), cell.NoColor, cell.AttrBold)
		return 0, false
	}
	if fill := l.phoneFill(item, row, cursor, tokens); !fill.Equal(tokens.Color(ui.ColorBg)) {
		ui.PaintRoundedRow(buf, x+l.inset, y, w-2*l.inset, localRow, height, fill, tokens.Color(ui.ColorBg))
	}
	lines := 1
	if item.Subtitle != "" {
		lines = 2
	}
	line := localRow - (height-lines)/2
	return line, line >= 0 && line < lines
}

// phoneFill is the surface behind a phone row's text: a command's card,
// the selection of a marked row, or the list background.
func (l *sidebarList) phoneFill(item ui.ListItem, row ui.VirtItem, state ui.ControlState, tokens *ui.TokenSet) cell.Color {
	switch {
	case row.Marked():
		return tokens.Color(ui.ColorSelection)
	case l.pickerFocus && state == ui.StateFocused:
		return tokens.TreeCursorBg()
	case item.Command:
		return tokens.Color(ui.ColorSubPaneBg)
	}
	return tokens.Color(ui.ColorBg)
}

func (l *sidebarList) rowParts(item ui.ListItem, w int) rowParts {
	parts := rowParts{iconX: -1}
	iconW := rendering.VisibleWidth(item.Icon)
	// The virtual list has already reserved the checkbox and compact menu.
	pad, iconGap := 1, rendering.VisibleWidth(ui.IconSpace(item.Icon))
	if ui.IsIcon(item.Icon) {
		iconGap = 2 // one column of icons, so one place for every label
	}
	cx := l.inset
	if l.phone {
		// The phone grid: the icon on the margin and the label in the
		// label column. A card's content is inset by one margin more.
		pad, iconGap = l.end, max(1, ui.PhoneLabelCol-ui.PhoneMargin-iconW)
		if item.Command {
			cx, pad = cx+ui.PhoneMargin, pad+ui.PhoneMargin
		}
	}
	remain := w - cx - pad
	if l.phone && item.Depth > 0 {
		// A child starts in its parent's label column; a phone draws no
		// tree lines.
		indent := min(item.Depth*(ui.PhoneLabelCol-ui.PhoneMargin), max(0, remain-8))
		parts.prefix = strings.Repeat(" ", indent)
		cx += indent
		remain -= indent
	} else if prefixW := treePrefixWidth(item, w, iconW); prefixW > 0 {
		var branch strings.Builder
		for depth := 1; depth < item.Depth && 3*depth < prefixW; depth++ {
			branch.WriteString("│  ")
		}
		if item.TreeLast {
			branch.WriteString("└─ ")
		} else {
			branch.WriteString("├─ ")
		}
		parts.prefix = rendering.TruncateVisual(branch.String(), prefixW, "")
		pw := rendering.VisibleWidth(parts.prefix)
		cx += pw
		remain -= pw
	}
	if iconW > 0 && remain >= iconW {
		parts.iconX = cx
		cx += iconW + iconGap
		remain -= iconW + iconGap
	}
	parts.labelX = cx
	if remain <= 0 {
		return parts
	}
	const minResourceLabel = 5
	labelMin := minResourceLabel
	if item.Prose {
		labelMin = max(labelMin, rendering.VisibleWidth(item.Label))
	}
	foldW := 0
	if item.Foldable && !item.Command {
		foldW = rendering.VisibleWidth(ui.AccordionChevron(l.tokens, !item.Folded))
	}
	room := remain - labelMin - ui.TableMinGap
	badges, badgeW := item.Trailing.Fit(room - foldW - 1)
	trailW := badgeW
	if foldW > 0 {
		gap := 0
		if badgeW > 0 {
			gap = 1
		}
		if trailW+gap+foldW <= room {
			trailW += gap + foldW
		} else {
			foldW = 0
		}
	}
	if trailW > 0 {
		remain -= trailW + ui.TableMinGap
	}
	detail := item.Detail
	if l.phone {
		detail = strings.TrimRight(detail, " ") // a phone draws icons in their cells
	}
	detailW := 0
	if detail != "" {
		detailW = rendering.VisibleWidth(detail)
		name := rendering.VisibleWidth(item.Label)
		if detailW+2 > remain || trailW > 0 && detailW+ui.TableMinGap+minResourceLabel > remain ||
			(item.Prose || item.Subtitle != "") && detailW+ui.TableMinGap+name > remain && (name <= remain || remain < 3*detailW+minResourceLabel) {
			// A whole name is worth more than the detail beside it. A long title
			// is cut either way, so its detail keeps its column.
			detail, detailW = "", 0
		}
	}
	parts.labelW = remain
	if detailW > 0 {
		parts.labelW = remain - detailW - ui.TableMinGap
		if item.Prose && item.LabelSuffix != "" && w < 40 {
			parts.labelW++
		}
	}
	right := w - pad
	if detailW > 0 {
		parts.detail, parts.detailX = detail, right-detailW
		right -= detailW + ui.TableMinGap
	}
	if trailW > 0 {
		if badgeW > 0 {
			parts.badges, parts.badgeX = badges, right-trailW
		}
		if foldW > 0 {
			parts.fold = ui.Rect{X: right - foldW, W: foldW, H: 1}
			parts.foldHit = ui.Rect{X: right - trailW, W: trailW, H: 1}
		}
	}
	return parts
}

// detailColor maps well-known status details to semantic colors: git status
// letters use the file tree's git palette so the Git view matches tree
// badges; agent/terminal lifecycle states use success/error.
func detailColor(item ui.ListItem, tokens *ui.TokenSet) cell.Color {
	if strings.HasPrefix(item.ID, "git:") {
		switch item.Detail {
		case "A":
			return tokens.TreeGitAdded()
		case "D", "!":
			return tokens.TreeGitDeleted()
		case "U":
			return tokens.TreeGitUntracked()
		case "M", "R":
			return tokens.TreeGitModified()
		}
	}
	switch item.Detail {
	case "running":
		return tokens.Color(ui.ColorSuccess)
	case "exited":
		return tokens.Color(ui.ColorError)
	}
	return tokens.Color(ui.ColorMuted)
}

func (l *sidebarList) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	switch evt.Kind {
	case ui.EventMouseMotion:
		l.hoverY = ctx.LocalY
		header, id, fold := -1, "", false
		if index, onHeader := l.hitAt(ctx.LocalY); onHeader {
			header = index
		} else if sec, row, ok := l.rowAt(ctx.LocalY); ok && !row.Disabled {
			id = row.ID
			_, fold = l.foldItemAt(sec, ctx.LocalX, ctx.LocalY)
		}
		if id != l.hoverID || header != l.hoverHeader || fold != l.hoverFold {
			l.hoverID, l.hoverHeader, l.hoverFold = id, header, fold
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
		}
		return ui.EventResult{Handled: true}
	case ui.EventMouseWheel:
		sec := l.wheelSection(ctx.LocalY)
		if sec == nil {
			return ui.EventResult{Handled: true}
		}
		child := ctx
		child.LocalY -= sec.bodyY
		res := sec.list.Handle(child, evt)
		sec.list.Scroll().SetAutoScroll(false)
		l.hoverID, l.hoverFold = "", false
		if _, row, ok := l.rowAt(ctx.LocalY); ok && !row.Disabled {
			l.hoverID = row.ID
			_, l.hoverFold = l.foldItemAt(sec, ctx.LocalX, ctx.LocalY)
		}
		return res
	case ui.EventMouseClick:
		if evt.MouseClick.Button != tea.MouseLeft {
			return ui.EventResult{}
		}
		if l.fab.Contains(ctx.LocalX, ctx.LocalY) {
			row := ui.VirtItem{ID: l.fabItem.ID, Command: true, Payload: l.fabItem}
			return sidebarAction(ui.EventResult{Handled: true, Action: &ui.Action{ID: ActionActivate, Payload: row}})
		}
		index, header := l.hitAt(ctx.LocalY)
		if index < 0 {
			return ui.EventResult{}
		}
		l.pointerHeader = header
		if header {
			sec := l.sections[index]
			_, check := l.sectionHeader(sec)
			if result := sec.list.SelectionHeader().Handle(ctx, evt, check); result.Handled {
				l.cursor, l.onHeader = index, false
				return result
			}
			l.cursor, l.onHeader = index, true
			return l.toggle(index)
		}
		sec := l.sections[index]
		child := ctx
		child.LocalY -= sec.bodyY
		// The chevron is a control of its own: one click folds, never
		// selects or opens the resource behind the row.
		if item, ok := l.foldItemAt(sec, ctx.LocalX, ctx.LocalY); ok {
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint, Action: &ui.Action{ID: ActionToggleFold, Payload: item}}
		}
		if l.activateOnClick && !l.openedAt.IsZero() && ctx.LocalX == l.openedX && ctx.LocalY == l.openedY &&
			time.Since(l.openedAt) <= doubleClickWindow {
			// A double click on a list that opens on one click: the first
			// click opened the row. Opening the row now under the pointer
			// could start a different resource.
			l.openedAt = time.Time{}
			return ui.EventResult{Handled: true}
		}
		res := sec.list.Handle(child, evt)
		if res.Handled {
			l.cursor, l.onHeader = index, false
		}
		if l.activateOnClick && res.Action != nil && res.Action.ID == ActionActivate {
			l.openedAt, l.openedX, l.openedY = time.Now(), ctx.LocalX, ctx.LocalY
		}
		if !l.activateOnClick && res.Action != nil && res.Action.ID == ActionActivate && !activateIsCommand(res.Action) {
			// Resource rows (agents, terminals, changed files) arm on the
			// first click and open on the second, matching the pickers.
			// Command rows are buttons and must fire immediately.
			id := activateID(res.Action)
			now := time.Now()
			if id == "" || l.lastClickID != id || now.Sub(l.lastClickAt) > doubleClickWindow {
				l.lastClickID, l.lastClickAt = id, now
				res.Action = nil
			} else {
				l.lastClickID, l.lastClickAt = "", time.Time{}
			}
		}
		return sidebarAction(res)
	case ui.EventKey:
		l.pointerHeader = false
		if l.filtering {
			if evt.Key.Code == tea.KeyTab && (evt.Key.Mod == 0 || evt.Key.Mod == tea.ModShift) {
				return focusSearchTarget(l.filterID)
			}
			if evt.Key.Code == tea.KeyUp && evt.Key.Mod == 0 && l.cursor == l.firstResultSection() &&
				!l.onHeader && l.active().list.SelectedIndex() == l.active().firstSelectable() {
				return focusSearchTarget(l.filterID)
			}
		}
		if res, handled := l.handleAccordionKey(evt); handled {
			return res
		}
		sec := l.active()
		// Page movement is in terminal rows, not resource indices: a two-row
		// resource must not cause a page key to jump twice as far.
		if evt.Key.Code == tea.KeyPgUp || evt.Key.Code == tea.KeyPgDown {
			before := sec.list.SelectedIndex()
			direction := 1
			if evt.Key.Code == tea.KeyPgUp {
				direction = -1
			}
			row := sec.list.ItemStartRow(sec.list.SelectedIndex()) + direction*sec.list.Scroll().Viewport()
			row = max(0, min(row, sec.list.Scroll().Content()-1))
			index := sec.list.ItemIndexAtRow(row)
			for index >= 0 && index < len(sec.list.Items()) && !sec.list.SelectIndex(index) {
				index += direction
			}
			sec.list.EnsureSelectedVisible()
			sec.list.Scroll().SetAutoScroll(false)
			if evt.Key.Mod.Contains(tea.ModShift) {
				sec.list.ExtendGroup(before)
				return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
			}
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
		}
		// Left folds and Right unfolds the selected subtree owner, as in the
		// file tree. Rows that cannot fold leave the keys to the list.
		if evt.Key.Code == tea.KeyLeft || evt.Key.Code == tea.KeyRight {
			if row, ok := sec.list.Selected(); ok {
				if item, ok := row.Payload.(ui.ListItem); ok && item.Foldable && !item.Disabled && item.Folded == (evt.Key.Code == tea.KeyRight) {
					return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint, Action: &ui.Action{ID: ActionToggleFold, Payload: item}}
				}
			}
		}
		res := sec.list.Handle(ctx, evt)
		if res.Handled {
			sec.list.Scroll().SetAutoScroll(false)
			sec.list.EnsureSelectedVisible()
		}
		return sidebarAction(res)
	}
	return l.active().list.Handle(ctx, evt)
}

func (l *sidebarList) foldItemAt(sec *section, x, y int) (ui.ListItem, bool) {
	local := y - sec.bodyY
	index := sec.list.ItemIndexAtRow(sec.list.Scroll().Offset() + local)
	// A phone row is one touch target over all its rows.
	if local < 0 || local >= sec.bodyH || index < 0 || !l.phone && local+sec.list.Scroll().Offset() != sec.list.ItemStartRow(index) {
		return ui.ListItem{}, false
	}
	item, ok := sec.list.Items()[index].Payload.(ui.ListItem)
	if !ok || item.Disabled {
		return ui.ListItem{}, false
	}
	g := sec.list.RowGutters()
	return item, item.Foldable && l.rowParts(item, sec.list.Bounds().W-g.Left-g.Right).foldHit.Contains(x-g.Left, 0)
}

// wheelSection is the section a wheel step scrolls: the one under the
// pointer, or the cursor's section for the panel chrome above the list.
func (l *sidebarList) wheelSection(localY int) *section {
	index, _ := l.hitAt(localY)
	// The command strip does not scroll. Wheel input over it or the
	// search field belongs to an open resource list.
	if l.hasCommands() && index == 0 {
		index = -1
	}
	if index >= 0 {
		if sec := l.sections[index]; sec.open {
			return sec
		}
		return nil
	}
	if sec := l.active(); sec.open && sec.titled() {
		return sec
	}
	for _, sec := range l.sections {
		if sec.open && (!l.hasCommands() || sec.titled()) {
			return sec
		}
	}
	return nil
}

func focusSearchTarget(id ui.ComponentID) ui.EventResult {
	return ui.EventResult{Handled: true, Action: &ui.Action{ID: "ui.focus", Payload: id}, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
}

func (l *sidebarList) firstResultSection() int {
	for i, sec := range l.sections {
		if l.isOpen(sec) && sec.firstSelectable() >= 0 {
			return i
		}
	}
	return -1
}

// handleAccordionKey moves the cursor across headers and section bounds.
// It leaves movement inside a body to the list.
func (l *sidebarList) handleAccordionKey(evt ui.Event) (ui.EventResult, bool) {
	if !l.accordion() {
		return ui.EventResult{}, false
	}
	moved := ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
	sec := l.active()
	rows := sec.open && sec.firstSelectable() >= 0
	switch evt.Key.Code {
	case tea.KeyHome:
		l.enter(l.firstVisible(), false)
		return moved, true
	case tea.KeyEnd:
		l.enter(len(l.sections)-1, true)
		return moved, true
	case tea.KeyDown:
		switch {
		case l.onHeader && sec.body != nil && sec.open:
			return l.enterBody(l.cursor, false), true
		case l.onHeader && rows:
			l.enter(l.cursor, false)
		case l.onHeader || sec.list.SelectedIndex() >= sec.lastSelectable():
			if l.cursor+1 < len(l.sections) {
				l.cursor, l.onHeader = l.cursor+1, true
			}
		default:
			return ui.EventResult{}, false
		}
		return moved, true
	case tea.KeyUp:
		switch {
		case l.onHeader:
			if l.cursor > l.firstVisible() {
				if above := l.sections[l.cursor-1]; above.body != nil && above.open {
					return l.enterBody(l.cursor-1, true), true
				}
				l.enter(l.cursor-1, true)
			}
		case sec.list.SelectedIndex() <= sec.firstSelectable():
			l.onHeader = sec.titled()
		default:
			return ui.EventResult{}, false
		}
		return moved, true
	}
	if !l.onHeader {
		return ui.EventResult{}, false
	}
	switch {
	case evt.Key.Code == tea.KeyEnter || evt.Key.Code == tea.KeySpace:
		return l.toggle(l.cursor), true
	case evt.Key.Code == tea.KeyRight && !sec.open:
		return l.toggle(l.cursor), true
	case evt.Key.Code == tea.KeyRight && sec.body != nil:
		return l.enterBody(l.cursor, false), true
	case evt.Key.Code == tea.KeyRight && rows:
		l.enter(l.cursor, false)
		return moved, true
	case evt.Key.Code == tea.KeyLeft && sec.open:
		return l.toggle(l.cursor), true
	}
	// Other keys on a header have no meaning; they must not reach a hidden
	// row selection.
	return ui.EventResult{Handled: evt.Key.Code == tea.KeyPgUp || evt.Key.Code == tea.KeyPgDown || evt.Key.Code == tea.KeyLeft || evt.Key.Code == tea.KeyRight}, true
}

// enter puts the cursor on the first or last row of a section, or on its
// header when the section shows no rows.
func (l *sidebarList) enter(index int, last bool) {
	sec := l.sections[index]
	l.cursor = index
	row := sec.firstSelectable()
	if last {
		row = sec.lastSelectable()
	}
	if !sec.open || row < 0 {
		l.onHeader = sec.titled()
		return
	}
	l.onHeader = false
	sec.list.SelectIndex(row)
	sec.list.EnsureSelectedVisible()
	sec.list.Scroll().SetAutoScroll(false)
}

// enterBody gives the keyboard to the body of section index. The list keeps
// its cursor on the header, so the keyboard comes back there.
func (l *sidebarList) enterBody(index int, last bool) ui.EventResult {
	l.cursor, l.onHeader = index, true
	return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint | ui.InvalidateFocus,
		Action: &ui.Action{ID: "ui.focus", Payload: l.sections[index].body.EnterFocus(last)}}
}

// leaveBody puts the cursor on the header of the body with id, or on the
// next header when the keyboard leaves it forward.
func (l *sidebarList) leaveBody(leave LeaveBody) bool {
	for index, sec := range l.sections {
		if sec.body == nil || sec.body.ID() != leave.ID {
			continue
		}
		l.pointerHeader = false
		l.cursor, l.onHeader = index, true
		if leave.Forward && index+1 < len(l.sections) {
			l.cursor++
		}
		return true
	}
	return false
}

// toggle opens or closes a section. During a search the panel keeps the
// choice itself; otherwise the owner decides and publishes it.
func (l *sidebarList) toggle(index int) ui.EventResult {
	sec := l.sections[index]
	if !sec.hasBody() {
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
	}
	result := ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
	if l.filtering && sec.body == nil {
		sec.closedInSearch = !sec.closedInSearch
		return result
	}
	result.Action = &ui.Action{ID: ActionToggleSection, Payload: sec.id}
	return result
}

// Only activation carries resource data. Native resize/scroll actions retain
// their original typed payloads all the way to their owning shell handler.
func sidebarAction(result ui.EventResult) ui.EventResult {
	if result.Action != nil && (result.Action.ID == ActionActivate || result.Action.ID == ActionRowMenu) {
		result.Action.Payload = result.Action.Payload.(ui.VirtItem).Payload.(ui.ListItem)
	}
	return result
}

func activateID(a *ui.Action) string {
	row, ok := a.Payload.(ui.VirtItem)
	if !ok {
		return ""
	}
	item, ok := row.Payload.(ui.ListItem)
	if !ok {
		return ""
	}
	return item.ID
}

func activateIsCommand(a *ui.Action) bool {
	row, ok := a.Payload.(ui.VirtItem)
	if !ok {
		return false
	}
	item, ok := row.Payload.(ui.ListItem)
	return ok && item.Command
}

func (l *sidebarList) Tooltip() (string, ui.Rect, bool) {
	r := l.Bounds()
	if l.hoverID == "" || l.hoverY < 0 || l.hoverY >= r.H {
		return "", ui.Rect{}, false
	}
	sec, row, ok := l.rowAt(l.hoverY)
	if !ok || row.ID != l.hoverID || row.Disabled {
		return "", ui.Rect{}, false
	}
	item := row.Payload.(ui.ListItem)
	offset := sec.list.Scroll().Offset()
	firstY := sec.list.ItemStartRow(sec.list.ItemIndexAtRow(offset+l.hoverY-sec.bodyY)) - offset
	lastY := min(sec.bodyH, firstY+row.Height)
	firstY = max(firstY, 0)
	return item.Tooltip, ui.Rect{Y: sec.bodyY + firstY, W: r.W, H: lastY - firstY}, item.Tooltip != ""
}

func (l *sidebarList) Semantics() ui.Semantics {
	sec := l.active()
	if l.onHeader {
		state := "collapsed"
		if sec.open {
			state = "expanded"
		}
		return ui.Semantics{Role: ui.RoleList, Label: string(l.ID()), Value: sec.title + ", " + state}
	}
	return sec.list.Semantics()
}
