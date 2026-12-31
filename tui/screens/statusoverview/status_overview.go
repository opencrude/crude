package statusoverview

import (
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/text/textsearch"
	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/statuscenter"
)

// Component IDs let the shell focus the overview and its controls.
const (
	SurfaceID ui.ComponentID = "status-overview"

	SearchID         ui.ComponentID = "status-overview/search"
	ListID           ui.ComponentID = "status-overview/list"
	UtilityActionsID ui.ComponentID = "status-overview/actions/utility"

	ListScrollID ui.ComponentID = "status-overview/list-scroll"
)

const expandedDetailIndent = 4

type DetailLine struct {
	Action string
	Label  string
	Value  string
	Role   ui.SemanticColor
	Blank  bool
}

// Item is a resource row or a group heading in the workspace overview.
type Item struct {
	ID      string
	Label   string
	Summary string

	Context string
	Icon    string
	// IconTone is the color of the icon. The zero value is the ink of the label.
	IconTone ui.SemanticColor

	Header bool

	Owner statuscenter.ResourceRef
	Lines []DetailLine

	PrimaryAction      string
	PrimaryLabel       string
	PrimaryEnabled     bool
	DisabledReason     string
	NotificationID     string
	NotificationUnread bool
	Actions            []statuscenter.Action
}

type NavigateMsg struct {
	Item   Item
	Action string
}

// MoreMsg identifies the resource and the surface that owns its selection.
type MoreMsg struct {
	Item   Item
	Target *Surface
}

type MarkReadMsg struct{ ID string }

type CloseMsg struct{}

type statusRow struct {
	ItemID       string
	Detail       bool
	Line         DetailLine
	Continuation bool
	Action       string
}

type Surface struct {
	ui.Base
	tokens *ui.TokenSet

	search         *searchControl
	phone          bool // a phone: a search bar and touch rows (phone.go)
	list           *listControl
	utilityActions *ui.ActionBar

	listScroll *ui.ScrollbarControl
	ruleInset  int
	focus      func(ui.ComponentID)
	source     []Item

	empty    ui.EmptyState // SetEmptyState
	query    string
	items    map[string]Item
	expanded map[string]bool
	// revealID is the row whose details were just opened. The next layout,
	// which knows the list height, scrolls its details into view with the
	// row itself kept on screen.
	revealID  string
	listWidth int
	docked    bool

	dockHeaderInset int
	// ring hands Tab before the search field and after the list to the
	// parent, which orders focus across its own controls.
	ring bool
}

// NewDocked builds Workspace notices, with search, disclosure and group actions.
func NewDocked(th *theme.Theme, items []Item) *Surface {
	return newSurface(th, items, true)
}

// NewStats creates a searchable list for a modal window, such as Prompt
// History. Rows start collapsed and disclose with a click or keyboard; no mode
// strip or action bar is shown.
func NewStats(th *theme.Theme, items []Item) *Surface {
	return newSurface(th, items, false)
}

func newSurface(th *theme.Theme, items []Item, docked bool) *Surface {
	if th == nil {
		th = theme.DefaultDark()
	}
	tokens := ui.NewTokenSet(th)
	s := &Surface{
		Base:     ui.NewBase(SurfaceID),
		tokens:   tokens,
		items:    make(map[string]Item),
		expanded: make(map[string]bool),
		docked:   docked,
	}
	s.search = &searchControl{Base: ui.NewBase(SearchID), owner: s, field: ui.NewFilterField(SearchID, tokens)}
	s.search.field.SetPrompt(ui.SearchGlyphEnd(tokens))
	s.search.field.SetPromptPlacement(ui.PromptEnd)
	s.search.field.SetPlaceholder("Search notices")
	s.search.field.SetSubmitAction("")
	s.list = &listControl{Base: ui.NewBase(ListID), owner: s, list: ui.NewList(ListID, tokens)}
	if docked {
		s.list.list.SetDefaultRowBackground(ui.ColorBg)
		s.list.list.SetMarkStyle(ui.RowChecksBesideText)
		s.list.list.SetRowActions("status.row-menu")
		s.list.list.SetFlatRows(true)
	}
	s.list.list.SetActivateAction("status.item.toggle")
	s.list.list.SetActivateOnClick(true)
	s.list.list.SetRowPainter(s.paintStatusRow)
	s.listScroll = ui.NewScrollbarControl(ListScrollID, s.list.list.Scroll(), tokens)
	if docked {
		s.listScroll.SetSurfaceBackground(ui.ColorBg)
	} else {
		s.search.field.SetFlat()
		s.listScroll.SetSurfaceBackground(ui.ColorPopupBg)
	}
	if docked {
		s.utilityActions = ui.NewSelectionBar(UtilityActionsID, tokens)
		s.utilityActions.SetExitActions("status.focus.list", "status.focus.search")
	}
	s.SetItems(items)
	return s
}

func (s *Surface) Children() []ui.Component {
	children := make([]ui.Component, 0, 6)
	children = append(children, s.search)
	if s.docked && !s.utilityActions.Bounds().Empty() {
		children = append(children, s.utilityActions)
	}
	children = append(children, s.list)
	if s.listScroll.Needed() {
		children = append(children, s.listScroll)
	}
	return children
}

func (s *Surface) SetTokens(tokens *ui.TokenSet) {
	s.tokens = tokens
	s.search.field.SetTokens(tokens)
	s.search.field.SetPrompt(ui.SearchGlyphEnd(tokens))
	s.list.list.SetTokens(tokens)
	s.listScroll.SetTokens(tokens)
	if s.utilityActions != nil {
		s.utilityActions.SetTokens(tokens)
	}
	s.syncItems(true)
}

func (s *Surface) SetFocusHandler(fn func(ui.ComponentID)) { s.focus = fn }
func (s *Surface) FocusSearch()                            { s.focusID(SearchID) }
func (s *Surface) SetSearchPlaceholder(text string)        { s.search.field.SetPlaceholder(text) }
func (s *Surface) SetDockHeaderInset(width int)            { s.dockHeaderInset = max(0, width) }

// SetFocusRing lets the parent move focus past the first and last control
// with Tab, as a page of the Workspace panel does.
func (s *Surface) SetFocusRing(parent bool) { s.ring = parent }

// FocusOrder includes the selection commands only while they are mounted.
func (s *Surface) FocusOrder() []ui.ComponentID {
	if s.docked && !s.utilityActions.Bounds().Empty() {
		return []ui.ComponentID{SearchID, UtilityActionsID, ListID}
	}
	return []ui.ComponentID{SearchID, ListID}
}

// FocusList gives keyboard focus to the list.
func (s *Surface) FocusList() { s.focusID(ListID) }

func (s *Surface) focusID(id ui.ComponentID) {
	if s.focus != nil {
		s.focus(id)
	}
}

// SetEmptyState names what the list shows while it has no rows.
func (s *Surface) SetEmptyState(state ui.EmptyState) { s.empty = state }

// SetItems refreshes this list without changing the filter or surviving selections.
func (s *Surface) SetItems(items []Item) { s.source = items; s.syncItems(true) }

func (s *Surface) Select(id string) bool {
	for index, row := range s.list.list.Items() {
		if row.ID != id || !s.list.list.SelectIndex(index) {
			continue
		}
		s.syncItems(true)
		return true
	}
	return false
}

// revealDetails scrolls the row revealID and its details into view: the
// last detail row first, then the row itself, so a row near the bottom never
// opens with its details below the viewport, and the row stays visible when
// the details are taller than the list.
func (s *Surface) revealDetails() {
	scroll := s.list.list.Scroll()
	if s.revealID == "" || scroll.Viewport() <= 0 {
		return
	}
	first, last := -1, -1
	for index, row := range s.list.list.Items() {
		if payload, ok := row.Payload.(statusRow); ok && payload.ItemID == s.revealID {
			if first < 0 {
				first = index
			}
			last = index
		}
	}
	s.revealID = ""
	if first < 0 {
		return
	}
	scroll.EnsureVisible(last)
	scroll.EnsureVisible(first)
}

func (s *Surface) Selected() (Item, bool) {
	row, ok := s.list.list.Selected()
	if !ok {
		return Item{}, false
	}
	return s.itemForRow(row)
}

// ItemAtRow maps a viewport row to its original item, including expanded details.
func (s *Surface) ItemAtRow(row int) (Item, bool) {
	item, ok := s.list.list.ItemAtRow(row)
	if !ok {
		return Item{}, false
	}
	return s.itemForRow(item)
}

func (s *Surface) itemForRow(row ui.ListItem) (Item, bool) {
	payload, ok := row.Payload.(statusRow)
	if !ok {
		return Item{}, false
	}
	item, ok := s.items[payload.ItemID]
	return item, ok
}

func (s *Surface) IsExpanded(id string) bool { return s.expanded[id] }
func (s *Surface) ListBounds() ui.Rect       { return s.list.Bounds() }

func (s *Surface) syncItems(stable bool) {
	s.items = make(map[string]Item)
	rows := make([]ui.ListItem, 0)
	query := strings.TrimSpace(s.query)
	match := textsearch.CompileFilter(query)
	for _, item := range s.source {
		if item.Header {
			if query == "" {
				rows = append(rows, ui.ListItem{ID: item.ID, Label: item.Label, Header: true})
			}
			continue
		}
		if query != "" && !match.MatchRow(searchFields(item)...) {
			continue
		}
		s.items[item.ID] = item
		if s.phone {
			rows = append(rows, phoneRow(item))
			continue
		}
		rows = append(rows, ui.ListItem{ID: item.ID, Label: item.Label, Detail: item.Summary, Icon: item.Icon, Payload: statusRow{ItemID: item.ID}})
		if s.expanded[item.ID] {
			rows = s.appendExpandedRows(rows, item)
		}
	}
	if stable {
		s.list.list.SetItemsStable(rows)
	} else {
		s.list.list.SetItems(rows)
	}
}

func searchFields(item Item) []string {
	fields := []string{item.Label, item.Summary, item.Context}
	for _, line := range item.Lines {
		fields = append(fields, line.Label, line.Value)
	}
	return fields
}

func (s *Surface) appendExpandedRows(rows []ui.ListItem, item Item) []ui.ListItem {
	// Single-item commands belong in expanded rows. Each command is a
	// row of its own, so nothing is reachable only through a context menu.
	if item.PrimaryAction != "" && item.PrimaryEnabled {
		rows = append(rows, ui.ListItem{ID: item.ID + "/open", Label: item.PrimaryLabel, Command: true, Payload: statusRow{ItemID: item.ID, Action: item.PrimaryAction}})
	}
	for index, action := range item.Actions {
		if action.Enabled {
			rows = append(rows, ui.ListItem{ID: item.ID + "/action/" + strconv.Itoa(index), Label: action.Label, Command: true, Payload: statusRow{ItemID: item.ID, Action: action.ID}})
		}
	}
	lines := make([]DetailLine, 0, len(item.Lines)+8)
	if item.NotificationID != "" && rendering.VisibleWidth(item.Label) > s.headlineLayout(item, s.list.list.RowContentWidth(s.listWidth)).labelW {
		lines = append(lines, DetailLine{Value: item.Label, Role: ui.ColorFg})
	}
	lines = append(lines, item.Lines...)
	if !item.PrimaryEnabled && item.DisabledReason != "" {
		if len(lines) > 0 {
			lines = append(lines, DetailLine{Blank: true})
		}
		lines = append(lines, DetailLine{Label: "Unavailable", Value: item.DisabledReason, Role: ui.ColorWarning})
	}
	if len(lines) == 0 {
		lines = append(lines, DetailLine{Value: "No additional status information.", Role: ui.ColorMuted})
	}
	width := max(1, s.listWidth-expandedDetailIndent)
	labelW := expandedLabelWidth(width)
	detailIndex := 0
	for _, line := range lines {
		if line.Blank {
			rows = append(rows, ui.ListItem{ID: item.ID + "/detail/blank/" + strconv.Itoa(detailIndex), Spacer: true})
			detailIndex++
			continue
		}
		valueWidth := width
		if line.Label != "" {
			valueWidth = max(1, width-labelW)
		}
		var parts []string
		for logicalLine := range strings.SplitSeq(line.Value, "\n") {
			parts = append(parts, rendering.WordWrap(logicalLine, valueWidth)...)
		}
		for partIndex, value := range parts {
			visual := line
			visual.Value = value
			if partIndex > 0 {
				visual.Label = ""
			}
			rows = append(rows, ui.ListItem{
				ID:       item.ID + "/detail/" + strconv.Itoa(detailIndex),
				Disabled: line.Action == "", Command: line.Action != "",
				Payload: statusRow{ItemID: item.ID, Action: line.Action, Detail: true, Line: visual, Continuation: partIndex > 0 && line.Label != ""},
			})
			detailIndex++
		}
	}
	return rows
}

// ActionItems resolves only resource rows, never their expanded commands.
func (s *Surface) ActionItems(id string) ([]Item, []ui.ContextMenuItem) {
	var items []Item
	for _, row := range s.list.list.ActionRows(id) {
		if item, ok := s.itemForRow(row); ok {
			items = append(items, item)
		}
	}
	return items, s.list.list.SelectionItems(id)
}

func (s *Surface) selectedItemText() string {
	item, ok := s.Selected()
	if !ok {
		return ""
	}
	items, _ := s.ActionItems(item.ID)
	var lines []string
	for _, it := range items {
		lines = append(lines, itemText(it))
	}
	return strings.Join(lines, "\n\n")
}

func itemText(item Item) string {
	var b strings.Builder
	b.WriteString(item.Label)
	if item.Summary != "" {
		b.WriteString("\n")
		b.WriteString(item.Summary)
	}
	for _, line := range item.Lines {
		if line.Blank {
			b.WriteString("\n")
			continue
		}
		if line.Label != "" {
			b.WriteString(line.Label)
			b.WriteString("  ")
		}
		b.WriteString(line.Value)
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

func (s *Surface) toggleSelected(expandOnly, collapseOnly bool) (bool, tea.Cmd) {
	if s.phone {
		return true, s.openPhoneItem()
	}
	if row, ok := s.list.list.Selected(); ok {
		if payload, ok := row.Payload.(statusRow); ok && payload.Action != "" && !expandOnly && !collapseOnly {
			item := s.items[payload.ItemID]
			return true, func() tea.Msg { return NavigateMsg{Item: item, Action: payload.Action} }
		}
	}
	item, ok := s.Selected()
	if !ok {
		return false, nil
	}
	wasExpanded := s.expanded[item.ID]
	switch {
	case expandOnly && wasExpanded:
		return false, nil
	case collapseOnly && !wasExpanded:
		return false, nil
	default:
		s.expanded[item.ID] = !wasExpanded
	}
	if !wasExpanded {
		s.revealID = item.ID
	}
	s.syncItems(true)
	if !wasExpanded {
		return true, s.selectedReadCmd()
	}
	return true, nil
}

func (s *Surface) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: cs.MaxH})
}

func (s *Surface) Layout(ctx ui.LayoutContext, r ui.Rect) {
	s.SetBounds(r)
	s.ruleInset = ctx.DockInset
	if phone := ctx.Phone(); phone != s.phone {
		s.phone = phone
		s.syncItems(true)
	}
	contentH := r.H
	listOffset := 2
	listH := max(0, contentH-listOffset)
	searchW := r.W
	if s.docked && s.dockHeaderInset > 0 {
		searchW = min(searchW, max(0, r.W-s.dockHeaderInset-1))
	}
	inset := 0
	if !s.docked && !s.phone {
		inset = ui.WindowInset
	}
	s.list.list.SetInset(inset)
	if s.docked {
		n := s.list.list.Marks().Count()
		s.list.list.SetFlatRows(n == 0)
		searchW = s.utilityActions.LayoutSelection(ctx, ui.Rect{W: searchW, H: min(1, contentH)}, 12, n, s.SelectionButtons()...)
	}
	if s.phone {
		s.layoutPhone(ctx, r)
		return
	}
	if s.docked {
		s.search.Layout(ctx, ui.Rect{W: searchW, H: min(1, contentH)})
	} else {
		s.search.Layout(ctx, ui.WindowFieldRect(r.W, 0))
	}
	area := ui.Rect{Y: min(listOffset, contentH), W: r.W, H: listH}
	list := s.listScroll.LayoutRight(ctx, area, 0)
	s.list.Layout(ctx, list)
	if list.W-2*inset != s.listWidth {
		s.listWidth = list.W - 2*inset
		s.syncItems(true)
		// Reflow can introduce or remove the scrollbar on the same resize.
		if next := s.listScroll.LayoutRight(ctx, area, 0); next.W != list.W {
			s.listWidth = next.W - 2*inset
			s.list.Layout(ctx, next)
			s.syncItems(true)
		}
	}
	s.revealDetails()
}

func (s *Surface) Paint(buf *surface.CellBuffer, ox, oy int, _ ui.PaintContext) {
	r := s.Bounds()
	if r.Empty() {
		return
	}
	bg := s.tokens.Color(ui.ColorPopupBg)
	if s.docked {
		bg = s.tokens.Color(ui.ColorBg)
	}
	ui.FillRect(buf, ox, oy, r, cell.BlankCell(bg))
	if s.search.Bounds().Y+1 >= r.H || s.phone {
		return
	}
	if !s.docked {
		ui.PaintWindowRule(buf, ox+r.X, oy+r.Y, ui.Rect{Y: 1, W: r.W, H: 1}, s.tokens)
		return
	}
	divider := s.tokens.Color(ui.ColorBorder)
	y := oy + r.Y + s.search.Bounds().Y + 1
	header := s.list.list.SelectionHeader()
	head, rest := header.Split(ui.Rect{W: r.W, H: 1}, 0)
	header.Paint(buf, ox+r.X, y, head, s.tokens)
	start := rest.X
	if start == 0 {
		start -= s.ruleInset
	}
	for x := ox + r.X + start; x < ox+r.X+r.W+s.ruleInset; x++ {
		buf.Set(x, y, cell.NewCell(ui.FirstRune(s.tokens.Glyphs().BorderH, '-'), divider, bg, 0))
	}
}

// WindowRules implements ui.WindowRuler: the line below the search of a window.
func (s *Surface) WindowRules() []int {
	if s.docked || s.phone {
		return nil
	}
	return []int{1}
}

func (s *Surface) paintStatusRow(buf *surface.CellBuffer, x, y, width int, item ui.ListItem, state ui.ControlState, _ ui.PaintContext, tokens *ui.TokenSet) {
	payload, ok := item.Payload.(statusRow)
	if !ok {
		return
	}
	fg, bg := tokens.ListRowColors(state)
	fg, muted := tokens.MenuInk(state, fg)
	if s.docked && s.list.list.Marks().Count() == 0 {
		// Docked rows share the panel surface, including text and details.
		// Emphasize focus with ink/bold rather than a filled selection slab.
		bg = tokens.Color(ui.ColorBg)
		fg, muted = tokens.Color(ui.ColorFg), tokens.Color(ui.ColorMuted)
		if state == ui.StateFocused || state == ui.StateSelected || state == ui.StateHovered {
			fg = tokens.Color(ui.ColorAccent2)
		}
		ui.FillRect(buf, 0, 0, ui.Rect{X: x, Y: y, W: width, H: 1}, cell.BlankCell(bg))
	}
	if payload.Action != "" && !payload.Detail {
		button := ui.RowButton{X: expandedDetailIndent, W: max(0, min(ui.ButtonWidth(item.Label), width-expandedDetailIndent)), H: 1, Label: item.Label, Variant: ui.VariantPrimary}
		button.Paint(buf, x, y, tokens, bg, state)
		return
	}
	if payload.Detail {
		role := payload.Line.Role
		if role == 0 {
			role = ui.ColorFg
		}
		labelW := expandedLabelWidth(max(1, width-expandedDetailIndent))
		valueX := x + expandedDetailIndent
		if payload.Continuation {
			valueX += labelW
		} else if payload.Line.Label != "" {
			label := rendering.TruncateVisual(payload.Line.Label, max(1, labelW-1), "…")
			buf.WriteString(valueX, y, padVisual(label, labelW), tokens.Color(ui.ColorMuted), bg, 0)
			valueX += labelW
		}
		if payload.Action != "" {
			link := ui.RowLink{W: max(0, min(x+width-valueX, rendering.VisibleWidth(payload.Line.Value))), H: 1, Label: payload.Line.Value, Ink: ui.ColorAccent2}
			link.Paint(buf, valueX, y, tokens, bg, state)
		} else {
			buf.WriteString(valueX, y, rendering.TruncateVisual(payload.Line.Value, max(0, x+width-valueX), "…"), tokens.Color(role), bg, 0)
		}
		return
	}
	entry := s.items[payload.ItemID]
	attr := cell.Attrs(0)
	if entry.NotificationID != "" {
		// Reading a notice, not moving the cursor, changes its weight.
		fg = tokens.Color(ui.ColorFg)
		if entry.NotificationUnread {
			attr = cell.AttrBold
		}
	} else if state == ui.StateFocused || state == ui.StateSelected {
		attr = cell.AttrBold
	}
	layout := s.headlineLayout(entry, width)
	iconFG := fg
	if entry.IconTone != 0 {
		iconFG = tokens.Color(entry.IconTone)
	}
	buf.WriteString(x, y, rendering.TruncateVisual(layout.prefix, width, ""), iconFG, bg, attr)
	if layout.chevronW > 0 {
		// The accordion mark ends the row, as in the Agents list.
		mark := muted
		if state == ui.StateFocused || state == ui.StateHovered {
			mark = tokens.Color(ui.ColorAccent)
		}
		buf.WriteString(x+width-rendering.VisibleWidth(layout.chevron), y, layout.chevron, mark, bg, 0)
	}
	end := x + width - layout.chevronW
	contentX := end - layout.contentW
	if layout.labelW > 0 {
		buf.WriteString(contentX, y, rendering.TruncateVisual(entry.Label, layout.labelW, "…"), fg, bg, attr)
	}
	if layout.metadata == "" {
		if layout.stateW > 0 {
			buf.WriteString(end-layout.stateW, y, rendering.TruncateVisual(entry.Summary, layout.stateW, "…"), muted, bg, attr)
		}
		return
	}
	metaX := contentX + layout.labelW + ui.TableMinGap
	metaW := max(0, layout.contentW-layout.labelW-layout.stateW-2*ui.TableMinGap)
	if metaW > 0 {
		buf.WriteString(metaX, y, rendering.TruncateVisual(layout.metadata, metaW, "…"), muted, bg, 0)
	}
	if layout.stateW > 0 {
		buf.WriteString(end-layout.stateW, y, rendering.TruncateVisual(entry.Summary, layout.stateW, "…"), muted, bg, 0)
	}
}

type headlineLayout struct {
	prefix, metadata, chevron string
	contentW, labelW, stateW  int
	chevronW                  int
}

// Disclosure and paint use the same column budget, including the glyphs and
// trailing state. A notice needs its full text only if this label is clipped.
func (s *Surface) headlineLayout(item Item, width int) headlineLayout {
	layout := headlineLayout{metadata: item.Context}
	if !s.docked {
		layout.prefix = strings.Repeat(" ", max(0, s.tokens.FormIndent()))
	}
	if item.Icon != "" {
		layout.prefix += item.Icon + " "
		if ui.IsIcon(item.Icon) {
			layout.prefix += " " // one gap for all of them, so that the labels start on one column
		}
	}
	layout.contentW = max(0, width-rendering.VisibleWidth(layout.prefix))
	// An expandable row ends with the accordion mark: down while its details
	// are closed, up while they are open. Rows start at the content column.
	layout.chevron = ui.AccordionChevron(s.tokens, s.expanded[item.ID])
	if w := rendering.VisibleWidth(layout.chevron) + 1; layout.contentW > w+4 {
		layout.chevronW = w
		layout.contentW -= w
	}
	if layout.metadata != "" {
		// At narrow widths identity and lifecycle take priority over optional facts.
		layout.stateW = min(rendering.VisibleWidth(item.Summary), 22, layout.contentW/3)
		layout.labelW = min(34, max(10, layout.contentW/4), max(0, layout.contentW-layout.stateW-ui.TableMinGap))
	} else if item.Summary == "" {
		layout.labelW = layout.contentW
	} else {
		layout.stateW = min(rendering.VisibleWidth(item.Summary), layout.contentW/2)
		layout.labelW = max(0, layout.contentW-layout.stateW-ui.TableMinGap)
		if layout.labelW == 0 {
			layout.stateW = layout.contentW
		}
	}
	return layout
}

func expandedLabelWidth(width int) int {
	return min(16, max(10, width/4))
}

// Handle routes screen-level navigation and dismissal.
func (s *Surface) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if s.docked && evt.Kind == ui.EventMouseClick {
		header := s.list.list.SelectionHeader()
		head, _ := header.Split(ui.Rect{Y: s.search.Bounds().Y + 1, W: s.Bounds().W, H: 1}, 0)
		return header.Handle(ctx, evt, head)
	}
	if !evt.IsKey() {
		return ui.EventResult{}
	}
	switch evt.Key.Code {
	case tea.KeyEsc:
		if s.docked {
			if marks := s.list.list.Marks(); marks.Count() > 0 {
				return marks.ClearSelection(ListID)
			}
			return ui.EventResult{}
		}
		return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return CloseMsg{} }}
	case tea.KeyTab:
		if s.ring && !ctx.Focused {
			return ui.EventResult{} // The last child released Tab to the Workspace strip.
		}
		s.FocusSearch()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	}
	return ui.EventResult{}
}

func (s *Surface) HandleAction(_ ui.EventContext, action ui.Action) ui.EventResult {
	switch action.ID {
	case ui.SelectionMore, CopySummaries, MarkRead, MarkUnread, Dismiss:
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: ActionSelection, Payload: Selection{Target: s, Action: action.ID}}, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
	case ui.SelectionClear:
		return s.list.list.Marks().ClearSelection(ListID)
	case "status.focus.search":
		s.FocusSearch()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "status.row-menu":
		row, _ := action.Payload.(ui.ListItem)
		if item, ok := s.itemForRow(row); ok {
			return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return MoreMsg{Item: item, Target: s} }}
		}
		return ui.EventResult{Handled: true}
	case "status.item.toggle":
		changed, cmd := s.toggleSelected(false, false)
		invalidate := ui.InvalidatePaint
		if changed {
			invalidate |= ui.InvalidateLayout
		}
		return ui.EventResult{Handled: true, Cmd: cmd, Invalidate: invalidate}
	case "status.focus.list":
		s.FocusList()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	}
	return ui.EventResult{Action: &action}
}

func (s *Surface) selectedReadCmd() tea.Cmd {
	item, ok := s.Selected()
	if !ok || !s.expanded[item.ID] || item.NotificationID == "" || !item.NotificationUnread {
		return nil
	}
	id := item.NotificationID
	return func() tea.Msg { return MarkReadMsg{ID: id} }
}

func (s *Surface) DisplayedUnreadID() string {
	item, ok := s.Selected()
	if !ok || !s.expanded[item.ID] || !item.NotificationUnread {
		return ""
	}
	return item.NotificationID
}

func (s *Surface) Semantics() ui.Semantics {
	if s.docked {
		return ui.Semantics{Role: ui.RoleGroup, Label: "Notices"}
	}
	return ui.Semantics{Role: ui.RoleGroup, Label: "Prompt History"}
}

type searchControl struct {
	ui.Base
	field *ui.FilterField
	owner *Surface
}

// TextEditor is the search text: clipboard commands and the keyboard of a
// phone act on it.
func (s *searchControl) TextEditor() ui.TextClipboardTarget { return s.field.TextEditor() }

func (s *searchControl) Measure(ctx ui.LayoutContext, cs ui.Constraints) ui.Size {
	return s.field.Measure(ctx, cs)
}
func (s *searchControl) Layout(ctx ui.LayoutContext, r ui.Rect) {
	s.SetBounds(r)
	s.field.Layout(ctx, ui.Rect{W: r.W, H: r.H})
}
func (s *searchControl) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	s.field.Paint(buf, ox+s.Bounds().X, oy+s.Bounds().Y, ctx)
}
func (s *searchControl) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	result := s.field.Handle(ctx, evt)
	if evt.IsKey() && evt.Key.Code == tea.KeyTab {
		if s.owner.ring {
			// The parent orders focus before the search field.
			return ui.EventResult{}
		}
		s.owner.FocusList()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	}
	if evt.IsKey() && evt.Key.Code == tea.KeyEnter {
		s.owner.FocusList() // Enter goes to what the search found
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	}
	if s.owner.query != s.field.Value() {
		s.owner.query = s.field.Value()
		s.owner.syncItems(false)
		s.owner.list.list.Scroll().ScrollTo(0)
	}
	result.Invalidate |= ui.InvalidateLayout | ui.InvalidatePaint
	return result
}
func (s *searchControl) Semantics() ui.Semantics { return s.field.Semantics() }

type listControl struct {
	ui.Base
	list  *ui.List
	owner *Surface
}

func (l *listControl) HandleAction(_ ui.EventContext, action ui.Action) ui.EventResult {
	if action.ID == "status.item.toggle" {
		changed, cmd := l.owner.toggleSelected(false, false)
		invalidate := ui.InvalidatePaint
		if changed {
			invalidate |= ui.InvalidateLayout
		}
		return ui.EventResult{Handled: true, Cmd: cmd, Invalidate: invalidate}
	}
	return ui.EventResult{Action: &action}
}

func (l *listControl) Bounds() ui.Rect { return l.Base.Bounds() }
func (l *listControl) Measure(ctx ui.LayoutContext, cs ui.Constraints) ui.Size {
	return l.list.Measure(ctx, cs)
}
func (l *listControl) Layout(ctx ui.LayoutContext, r ui.Rect) {
	l.SetBounds(r)
	l.list.Layout(ctx, ui.Rect{W: r.W, H: r.H})
}
func (l *listControl) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	l.list.Paint(buf, ox+l.Bounds().X, oy+l.Bounds().Y, ctx)
	if state := l.owner.empty; len(l.owner.items) == 0 && state.Title != "" {
		if strings.TrimSpace(l.owner.query) != "" {
			state = ui.NoMatches
		}
		bg := ui.ColorBg
		if !l.owner.docked {
			bg = ui.ColorPopupBg
		}
		state.Paint(buf, ox, oy, l.Bounds(), l.owner.tokens, l.owner.tokens.Color(bg), l.owner.phone)
	}
}

// handleDockedCopy copies the selected row text. It does not activate the row.
func (l *listControl) handleDockedCopy(ctx ui.EventContext, evt ui.Event) (ui.EventResult, bool) {
	owner := l.owner
	if !owner.docked || !evt.IsKey() {
		return ui.EventResult{}, false
	}
	if evt.Key.Code != 'c' || !evt.Key.Mod.Contains(tea.ModCtrl) {
		return ui.EventResult{}, false
	}
	text := owner.selectedItemText()
	if text == "" {
		return ui.EventResult{Handled: true}, true
	}
	return ui.EventResult{Handled: true, Cmd: ctx.CopyText(text)}, true
}

func (l *listControl) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if result, handled := l.handleDockedCopy(ctx, evt); handled {
		return result
	}
	if evt.IsKey() {
		if evt.Key.Code == tea.KeyF10 && evt.Key.Mod.Contains(tea.ModShift) {
			if item, ok := l.owner.Selected(); ok {
				return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return MoreMsg{Item: item, Target: l.owner} }}
			}
		}
		switch evt.Key.Code {
		case tea.KeyRight:
			if changed, cmd := l.owner.toggleSelected(true, false); changed {
				return ui.EventResult{Handled: true, Cmd: cmd, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
			}
		case tea.KeyLeft:
			if changed, cmd := l.owner.toggleSelected(false, true); changed {
				return ui.EventResult{Handled: true, Cmd: cmd, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
			}
		case tea.KeySpace:
			if l.owner.docked {
				break
			}
			changed, cmd := l.owner.toggleSelected(false, false)
			if changed {
				return ui.EventResult{Handled: true, Cmd: cmd, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
			}
		}
	}
	before := l.list.SelectedIndex()
	result := l.list.Handle(ctx, evt)
	if before != l.list.SelectedIndex() {
		result.Invalidate |= ui.InvalidateLayout | ui.InvalidatePaint
	}
	if evt.IsKey() && evt.Key.Code == tea.KeyTab {
		if l.owner.ring {
			// The parent orders focus after the list.
			return ui.EventResult{}
		}
		l.owner.FocusSearch()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	}
	return result
}
func (l *listControl) Semantics() ui.Semantics { return l.list.Semantics() }

var _ ui.ActionHandler = (*listControl)(nil)

func padVisual(value string, width int) string {
	valueWidth := rendering.VisibleWidth(value)
	if valueWidth >= width {
		return value
	}
	return value + strings.Repeat(" ", width-valueWidth)
}
