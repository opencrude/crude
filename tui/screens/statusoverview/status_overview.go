package statusoverview

import (
	"crude/text/textsearch"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/statuscenter"
)

type ViewID string

const (
	ViewTabs          ViewID = "tabs"
	ViewWorkspace     ViewID = "workspace"
	ViewNotifications ViewID = "notifications"
)

const (
	SurfaceID        ui.ComponentID = "status-overview"
	ViewsID          ui.ComponentID = "status-overview/views"
	SearchID         ui.ComponentID = "status-overview/search"
	ListID           ui.ComponentID = "status-overview/list"
	UtilityActionsID ui.ComponentID = "status-overview/actions/utility"
	PrimaryActionsID ui.ComponentID = "status-overview/actions/primary"
	ListScrollID     ui.ComponentID = "status-overview/list-scroll"
)

const expandedDetailIndent = 4

type DetailLine struct {
	Action string
	Label  string
	Value  string
	Role   ui.SemanticColor
	Blank  bool
}

type UsageSection struct {
	ID    string
	Label string
	Lines []DetailLine
}

type Item struct {
	ID       string
	Label    string
	Summary  string
	Compact  string
	Context  string
	Subtitle string
	Icon     string
	FilePath string
	Header   bool
	Active   bool
	Owner    statuscenter.ResourceRef
	Lines    []DetailLine
	Usage    []UsageSection
	// ActivateAction makes this a command row instead of a disclosure row.
	ActivateAction     string
	PrimaryAction      string
	PrimaryLabel       string
	PrimaryEnabled     bool
	DisabledReason     string
	NotificationID     string
	NotificationUnread bool
	Actions            []statuscenter.Action
}

type Projection struct {
	Views  map[ViewID][]Item
	Active ViewID
}

type NavigateMsg struct {
	Item   Item
	Action string
}

type CopySummaryMsg struct{ Item Item }

// MoreMsg identifies the resource and the surface that owns its selection.
type MoreMsg struct {
	Item   Item
	Target *Surface
}
type ViewChangedMsg struct{ View ViewID }
type MarkReadMsg struct{ ID string }
type DismissMsg struct{ ID string }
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
	tokens         *ui.TokenSet
	views          *ui.Tabs
	search         *searchControl
	list           *listControl
	utilityActions *ui.ActionBar
	primaryActions *ui.ActionBar
	listScroll     *ui.ScrollbarControl
	ruleInset      int
	focus          func(ui.ComponentID)
	projection     Projection
	activeView     ViewID
	query          string
	items          map[string]Item
	expanded       map[string]bool
	// revealID is the row whose details were just opened. The next layout,
	// which knows the list height, scrolls its details into view with the
	// row itself kept on screen.
	revealID        string
	listWidth       int
	docked          bool
	stats           bool
	dockHeaderInset int
	// ring hands Tab before the search field and after the list to the
	// parent, which orders focus across its own controls.
	ring bool
}

func New(th *theme.Theme, projection Projection) *Surface {
	return newSurface(th, projection, false, false)
}

// NewDocked creates the single-view status surface used by the workspace dock.
// The footer owns panel switching; the surface contains search, expandable
// statistics and commands for the checked rows.
func NewDocked(th *theme.Theme, projection Projection) *Surface {
	return newSurface(th, projection, true, false)
}

// NewStats creates a searchable list for a modal window, such as Prompt
// History. Rows start collapsed and disclose with a click or keyboard; no mode
// strip or action bar is shown.
func NewStats(th *theme.Theme, projection Projection) *Surface {
	return newSurface(th, projection, false, true)
}

func newSurface(th *theme.Theme, projection Projection, docked, stats bool) *Surface {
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
		stats:    stats,
	}
	s.views = ui.NewTabs(ViewsID, tokens)
	s.views.SetItems(viewItems(), string(ViewTabs))
	s.search = &searchControl{Base: ui.NewBase(SearchID), owner: s, field: ui.NewFilterField(SearchID, tokens)}
	s.search.field.SetPrompt(ui.SearchGlyphEnd(tokens))
	s.search.field.SetPromptPlacement(ui.PromptEnd)
	s.search.field.SetPlaceholder("Search status")
	if stats {
		s.search.field.SetPlaceholder("Search open tabs")
	} else if docked && projection.Active == ViewTabs {
		s.search.field.SetPlaceholder("Search agents, files and terminals")
	}
	s.search.field.SetSubmitAction("")
	// Search inputs use the shared filter fill everywhere, docked or not:
	// a field painted in the panel colour reads as plain text.
	s.search.field.SetBackgroundColor(ui.FilterSurface(tokens))
	s.search.field.SetPromptColor(tokens.Color(ui.ColorAccent))
	s.list = &listControl{Base: ui.NewBase(ListID), owner: s, list: ui.NewList(ListID, tokens)}
	if docked {
		s.list.list.SetDefaultRowBackground(ui.ColorBg)
		s.list.list.SetMarkStyle(ui.RowChecksOnSelection)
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
		s.listScroll.SetSurfaceBackground(ui.ColorPopupBg)
	}
	if docked {
		s.utilityActions = ui.NewSelectionBar(UtilityActionsID, tokens)
		s.utilityActions.SetExitActions("status.focus.list", "status.focus.search")
	} else {
		s.utilityActions = ui.NewActionBar(UtilityActionsID, tokens)
		s.utilityActions.SetAlignEnd(false)
		s.utilityActions.SetExitActions("status.focus.primary", "status.focus.list")
	}
	s.primaryActions = ui.NewActionBar(PrimaryActionsID, tokens)
	s.primaryActions.SetExitActions("status.focus.views", "status.focus.utility")
	s.SetProjection(projection)
	return s
}

func viewItems() []ui.TabItem {
	return []ui.TabItem{
		{ID: string(ViewTabs), Label: "Tabs"},
		{ID: string(ViewWorkspace), Label: "Workspace"},
		{ID: string(ViewNotifications), Label: "Notifications"},
	}
}

func (s *Surface) Children() []ui.Component {
	children := make([]ui.Component, 0, 6)
	if !s.docked && !s.stats {
		children = append(children, s.views)
	}
	children = append(children, s.search)
	if s.docked && !s.utilityActions.Bounds().Empty() {
		children = append(children, s.utilityActions)
	}
	children = append(children, s.list)
	if s.listScroll.Needed() {
		children = append(children, s.listScroll)
	}
	if !s.docked && !s.stats {
		children = append(children, s.utilityActions, s.primaryActions)
	}
	return children
}

func (s *Surface) SetTokens(tokens *ui.TokenSet) {
	s.tokens = tokens
	s.views.SetTokens(tokens)
	s.search.field.SetTokens(tokens)
	s.search.field.SetPrompt(ui.SearchGlyphEnd(tokens))
	// Search inputs use the shared filter fill everywhere, docked or not:
	// a field painted in the panel colour reads as plain text.
	s.search.field.SetBackgroundColor(ui.FilterSurface(tokens))
	s.search.field.SetPromptColor(tokens.Color(ui.ColorAccent))
	s.list.list.SetTokens(tokens)
	s.listScroll.SetTokens(tokens)
	s.utilityActions.SetTokens(tokens)
	s.primaryActions.SetTokens(tokens)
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

// FocusUtilityActions gives keyboard focus to the utility actions.
func (s *Surface) FocusUtilityActions() { s.focusID(UtilityActionsID) }

// FocusPrimaryActions gives keyboard focus to the primary actions.
func (s *Surface) FocusPrimaryActions() { s.focusID(PrimaryActionsID) }

func (s *Surface) focusID(id ui.ComponentID) {
	if s.focus != nil {
		s.focus(id)
	}
}

func (s *Surface) SetProjection(projection Projection) {
	s.projection = projection
	if projection.Active != "" {
		s.activeView = projection.Active
	}
	if s.activeView == "" {
		s.activeView = ViewTabs
	}
	s.views.SetItems(viewItems(), string(s.activeView))
	s.syncItems(true)
}

func (s *Surface) ActiveView() ViewID { return s.activeView }

func (s *Surface) Select(id string) bool {
	for index, row := range s.list.list.Items() {
		if row.ID != id || !s.list.list.SelectIndex(index) {
			continue
		}
		if !s.stats && !s.docked && s.items[id].ActivateAction == "" {
			s.expanded[id] = true
		}
		s.syncItems(true)
		return true
	}
	return false
}

// Reveal selects the row id and opens its details, as the header's tab count
// asks for one agent or file.
func (s *Surface) Reveal(id string) bool {
	for index, row := range s.list.list.Items() {
		if row.ID != id || !s.list.list.SelectIndex(index) {
			continue
		}
		if s.items[id].ActivateAction == "" {
			s.expanded[id] = true
			s.revealID = id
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

// SetExpanded shows or hides all selected resources without activating them.
func (s *Surface) SetExpanded(items []Item, expanded bool) {
	for _, item := range items {
		if current, ok := s.items[item.ID]; ok && current.ActivateAction == "" {
			s.expanded[item.ID] = expanded
		}
	}
	s.syncItems(true)
}

func (s *Surface) IsExpanded(id string) bool { return s.expanded[id] }
func (s *Surface) ListBounds() ui.Rect       { return s.list.Bounds() }

func (s *Surface) syncItems(stable bool) {
	s.items = make(map[string]Item)
	rows := make([]ui.ListItem, 0)
	query := strings.TrimSpace(s.query)
	match := textsearch.CompileFilter(query)
	for _, item := range s.projection.Views[s.activeView] {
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
		rows = append(rows, ui.ListItem{ID: item.ID, Label: item.Label, Detail: item.Summary, Icon: item.Icon, Command: item.ActivateAction != "", Payload: statusRow{ItemID: item.ID}})
		if item.ActivateAction == "" && s.expanded[item.ID] {
			rows = s.appendExpandedRows(rows, item)
		}
	}
	if stable {
		s.list.list.SetItemsStable(rows)
	} else {
		s.list.list.SetItems(rows)
	}
	s.rebuildActions()
}

func searchFields(item Item) []string {
	fields := []string{item.Label, item.Summary, item.Subtitle, item.Compact, item.Context}
	for _, line := range item.Lines {
		fields = append(fields, line.Label, line.Value)
	}
	for _, section := range item.Usage {
		fields = append(fields, section.Label)
		for _, line := range section.Lines {
			fields = append(fields, line.Label, line.Value)
		}
	}
	return fields
}

func (s *Surface) appendExpandedRows(rows []ui.ListItem, item Item) []ui.ListItem {
	// Single-item commands belong in expanded rows. Each command is a
	// row of its own, so nothing is reachable only through a context menu.
	if s.docked || s.stats {
		if item.PrimaryAction != "" && item.PrimaryEnabled {
			rows = append(rows, ui.ListItem{ID: item.ID + "/open", Label: item.PrimaryLabel, Command: true, Payload: statusRow{ItemID: item.ID, Action: item.PrimaryAction}})
		}
		for index, action := range item.Actions {
			if action.Enabled {
				rows = append(rows, ui.ListItem{ID: item.ID + "/action/" + strconv.Itoa(index), Label: action.Label, Command: true, Payload: statusRow{ItemID: item.ID, Action: action.ID}})
			}
		}
	}
	lines := make([]DetailLine, 0, len(item.Lines)+8)
	if item.NotificationID != "" && rendering.VisibleWidth(item.Label) > s.headlineLayout(item, s.list.list.RowContentWidth(s.listWidth)).labelW {
		lines = append(lines, DetailLine{Value: item.Label, Role: ui.ColorFg})
	}
	if item.Subtitle != "" {
		lines = append(lines, DetailLine{Value: item.Subtitle, Role: ui.ColorMuted})
	}
	if len(item.Lines) > 0 {
		if item.Subtitle != "" {
			lines = append(lines, DetailLine{Blank: true})
		}
		lines = append(lines, item.Lines...)
	}
	for _, section := range item.Usage {
		if len(lines) > 0 {
			lines = append(lines, DetailLine{Blank: true})
		}
		lines = append(lines, DetailLine{Value: section.Label, Role: ui.ColorAccent})
		lines = append(lines, section.Lines...)
	}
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
	if row, ok := s.list.list.Selected(); ok {
		if payload, ok := row.Payload.(statusRow); ok && payload.Action != "" && !expandOnly && !collapseOnly {
			return true, func() tea.Msg { return NavigateMsg{Item: s.items[payload.ItemID], Action: payload.Action} }
		}
	}
	item, ok := s.Selected()
	if !ok {
		return false, nil
	}
	if item.ActivateAction != "" {
		if expandOnly || collapseOnly {
			return false, nil
		}
		return true, func() tea.Msg { return NavigateMsg{Item: item, Action: item.ActivateAction} }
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

func (s *Surface) rebuildActions() {
	if s.docked || s.stats {
		return
	}
	item, ok := s.Selected()
	utility := make([]ui.ActionBarButton, 0, 2)
	if ok {
		utility = append(utility, ui.ActionBarButton{ID: "status-overview/copy", Label: "Copy summary", Action: "status.copy", Variant: ui.VariantSecondary, Enabled: true})
		if item.NotificationID != "" || len(item.Actions) > 0 {
			utility = append(utility, ui.ActionBarButton{ID: "status-overview/more", Label: "More", Action: "status.more", Variant: ui.VariantSecondary, Enabled: true})
		}
	}
	primary := make([]ui.ActionBarButton, 0, 2)
	if ok && item.PrimaryLabel != "" {
		primary = append(primary, ui.ActionBarButton{ID: "status-overview/primary", Label: item.PrimaryLabel, Action: "status.primary", Variant: ui.VariantPrimary, Enabled: item.PrimaryEnabled})
	}
	primary = append(primary, ui.ActionBarButton{ID: "status-overview/close", Label: "Close", Action: "status.close", Variant: ui.VariantSecondary, Enabled: true})
	s.utilityActions.SetButtons(utility...)
	s.primaryActions.SetButtons(primary...)
	s.primaryActions.SetCancelAction("status.close")
}

func (s *Surface) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: cs.MaxH})
}

func (s *Surface) Layout(ctx ui.LayoutContext, r ui.Rect) {
	s.SetBounds(r)
	s.ruleInset = ctx.DockInset
	innerX := 0
	if !s.docked {
		innerX = min(2, max(0, r.W/2))
	}
	innerW := max(0, r.W-2*innerX)
	topY := 0
	ruleY := r.H
	if !s.docked && !s.stats {
		topY = min(2, max(0, r.H-2))
		ruleY = max(topY+1, r.H-2)
		actionY := min(r.H-1, ruleY+1)
		s.views.Layout(ctx, ui.Rect{X: innerX, Y: 0, W: innerW, H: min(2, r.H)})
		primarySize := s.primaryActions.Measure(ctx, ui.Constraints{MaxW: innerW, MaxH: 1})
		primaryW := min(innerW, primarySize.W)
		primaryX := innerX + innerW - primaryW
		s.primaryActions.Layout(ctx, ui.Rect{X: primaryX, Y: actionY, W: primaryW, H: 1})
		utilityW := max(0, primaryX-innerX-2)
		s.utilityActions.Layout(ctx, ui.Rect{X: innerX, Y: actionY, W: utilityW, H: 1})
	}
	contentH := max(0, ruleY-topY)
	listOffset := 2
	listH := max(0, contentH-listOffset)
	searchW := innerW
	if s.docked && s.dockHeaderInset > 0 {
		searchW = min(innerW, max(0, r.W-s.dockHeaderInset-innerX-1))
	}
	if s.docked {
		n := s.list.list.Marks().Count()
		s.list.list.SetFlatRows(n == 0)
		searchW = s.utilityActions.LayoutSelection(ctx, ui.Rect{W: searchW, H: min(1, contentH)}, 12, n, s.SelectionButtons()...)
	}
	s.search.Layout(ctx, ui.Rect{X: innerX, Y: topY, W: searchW, H: min(1, contentH)})
	area := ui.Rect{X: innerX, Y: topY + min(listOffset, contentH), W: innerW, H: listH}
	list := s.listScroll.LayoutRight(ctx, area, 0)
	s.list.Layout(ctx, list)
	if list.W != s.listWidth {
		s.listWidth = list.W
		s.syncItems(true)
		// Reflow can introduce or remove the scrollbar on the same resize.
		if next := s.listScroll.LayoutRight(ctx, area, 0); next.W != list.W {
			s.listWidth = next.W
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
	bg, divider := s.tokens.Color(ui.ColorPopupBg), s.tokens.Color(ui.ColorPopupDivider)
	if s.docked {
		bg, divider = s.tokens.Color(ui.ColorBg), s.tokens.Color(ui.ColorBorder)
	}
	ui.FillRect(buf, ox, oy, r, cell.BlankCell(bg))
	if !s.docked && !s.stats {
		ruleY := max(0, r.H-2)
		for x := ox + r.X + 2; x < ox+r.X+r.W-2; x++ {
			buf.Set(x, oy+r.Y+ruleY, cell.NewCell(ui.FirstRune(s.tokens.Glyphs().BorderH, '-'), divider, bg, 0))
		}
	}
	if s.search.Bounds().Y+1 >= r.H {
		return
	}
	y := oy + r.Y + s.search.Bounds().Y + 1
	start := s.search.Bounds().X
	if s.docked {
		header := s.list.list.SelectionHeader()
		head, rest := header.Split(ui.Rect{W: r.W, H: 1}, 0)
		header.Paint(buf, ox+r.X, y, head, s.tokens)
		start = rest.X
		if start == 0 {
			start -= s.ruleInset
		}
	}
	for x := ox + r.X + start; x < ox+r.X+r.W-s.search.Bounds().X+s.ruleInset; x++ {
		buf.Set(x, y, cell.NewCell(ui.FirstRune(s.tokens.Glyphs().BorderH, '-'), divider, bg, 0))
	}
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
	attr := cell.Attrs(0)
	if state == ui.StateFocused || state == ui.StateSelected {
		attr = cell.AttrBold
	}
	entry := s.items[payload.ItemID]
	layout := s.headlineLayout(entry, width)
	buf.WriteString(x, y, rendering.TruncateVisual(layout.prefix, width, ""), fg, bg, attr)
	if layout.chevronW > 0 {
		// The accordion mark ends the row, as in the Agents list.
		mark := muted
		if state == ui.StateFocused || state == ui.StateHovered {
			mark = tokens.Color(ui.ColorAccent)
		}
		buf.WriteString(x+width-rendering.VisibleWidth(layout.chevron), y, layout.chevron, mark, bg, 0)
	}
	end := x + width - layout.chevronW
	contentX := end - layout.contentW - layout.fileIconW
	if layout.fileIconW > 0 {
		iconInk := cell.NoColor
		if state == ui.StateFocused && (!s.docked || s.list.list.Marks().Count() > 0) {
			iconInk = fg
		}
		contentX += tokens.PaintFileIcon(buf, contentX, y, layout.contentW+layout.fileIconW, entry.FilePath, iconInk, bg)
	}
	if layout.labelW > 0 {
		buf.WriteString(contentX, y, rendering.TruncateVisual(entry.Label, layout.labelW, "…"), fg, bg, attr)
	}
	if layout.metadata == "" && entry.Compact == "" {
		if layout.stateW > 0 {
			buf.WriteString(end-layout.stateW, y, rendering.TruncateVisual(entry.Summary, layout.stateW, "…"), muted, bg, attr)
		}
		return
	}
	metaX := contentX + layout.labelW + ui.TableMinGap
	metaW := max(0, layout.contentW-layout.labelW-layout.stateW-2*ui.TableMinGap)
	if entry.Compact != "" && metaW >= 36 {
		compactW := min(rendering.VisibleWidth(entry.Compact), metaW/2)
		buf.WriteString(metaX+metaW-compactW, y, rendering.TruncateVisual(entry.Compact, compactW, "…"), muted, bg, 0)
		metaW -= compactW + ui.TableMinGap
	}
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
	fileIconW, chevronW       int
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
	}
	layout.contentW = max(0, width-rendering.VisibleWidth(layout.prefix))
	// An expandable row ends with the accordion mark: down while its details
	// are closed, up while they are open. Rows start at the content column.
	if item.ActivateAction == "" {
		layout.chevron = ui.AccordionChevron(s.tokens, s.expanded[item.ID])
		if w := rendering.VisibleWidth(layout.chevron) + 1; layout.contentW > w+4 {
			layout.chevronW = w
			layout.contentW -= w
		}
	}
	if glyph, _ := s.tokens.FileIcon(item.FilePath); glyph != "" {
		if advance := rendering.VisibleWidth(glyph) + 1; advance < layout.contentW {
			layout.fileIconW = advance
			layout.contentW -= advance
		}
	}
	if layout.metadata == "" {
		layout.metadata = item.Subtitle
	}
	if layout.metadata != "" || item.Compact != "" {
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
		if s.stats || s.docked {
			s.FocusSearch()
		} else if evt.Key.Mod.Contains(tea.ModShift) {
			s.FocusPrimaryActions()
		} else {
			s.FocusSearch()
		}
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	}
	return ui.EventResult{}
}

func (s *Surface) HandleAction(_ ui.EventContext, action ui.Action) ui.EventResult {
	switch action.ID {
	case "tabs.activate":
		if id, ok := action.Payload.(string); ok {
			s.activeView, s.query = ViewID(id), ""
			s.search.field.SetValue("")
			s.syncItems(false)
			s.FocusSearch()
		}
		return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return ViewChangedMsg{View: s.activeView} }, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint | ui.InvalidateFocus}
	case "tabs.enter":
		s.FocusSearch()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case ui.SelectionMore, CopySummaries, CopyPaths, ShowDetails, HideDetails, MarkRead, MarkUnread, Dismiss:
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
	case "status.primary":
		if item, ok := s.Selected(); ok && item.PrimaryEnabled {
			return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return NavigateMsg{Item: item, Action: item.PrimaryAction} }}
		}
		return ui.EventResult{Handled: true}
	case "status.copy":
		if item, ok := s.Selected(); ok {
			item = s.copyItem(item)
			return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return CopySummaryMsg{Item: item} }}
		}
	case "status.more":
		if item, ok := s.Selected(); ok {
			item = s.copyItem(item)
			return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return MoreMsg{Item: item, Target: s} }}
		}
	case "status.notice.read":
		if item, ok := s.Selected(); ok && item.NotificationID != "" {
			return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return MarkReadMsg{ID: item.NotificationID} }}
		}
	case "status.notice.dismiss":
		if item, ok := s.Selected(); ok && item.NotificationID != "" {
			return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return DismissMsg{ID: item.NotificationID} }}
		}
	case "status.close":
		return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return CloseMsg{} }}
	case "status.focus.utility":
		if s.utilityActions.Bounds().W > 0 {
			s.FocusUtilityActions()
		} else {
			s.FocusList()
		}
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "status.focus.primary":
		s.FocusPrimaryActions()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "status.focus.views":
		s.focusID(ViewsID)
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	case "status.focus.list":
		s.FocusList()
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	}
	if after, ok := strings.CutPrefix(action.ID, "status.action:"); ok {
		index, err := strconv.Atoi(after)
		if item, ok := s.Selected(); err == nil && ok && index >= 0 && index < len(item.Actions) && item.Actions[index].Enabled {
			selectedAction := item.Actions[index].ID
			return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return NavigateMsg{Item: item, Action: selectedAction} }}
		}
		return ui.EventResult{Handled: true}
	}
	return ui.EventResult{Action: &action}
}

func (s *Surface) copyItem(item Item) Item {
	lines := make([]DetailLine, 0, len(item.Lines)+8)
	if item.Subtitle != "" {
		lines = append(lines, DetailLine{Value: item.Subtitle, Role: ui.ColorMuted}, DetailLine{Blank: true})
	}
	lines = append(lines, item.Lines...)
	for _, section := range item.Usage {
		lines = append(lines, DetailLine{Blank: true}, DetailLine{Value: section.Label, Role: ui.ColorAccent})
		lines = append(lines, section.Lines...)
	}
	item.Lines = lines
	return item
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
	return ui.Semantics{Role: ui.RoleGroup, Label: "Status overview"}
}

type searchControl struct {
	ui.Base
	field *ui.FilterField
	owner *Surface
}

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
			if item, ok := l.owner.Selected(); l.owner.docked && ok && item.ActivateAction == "" {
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
		l.owner.rebuildActions()
		result.Invalidate |= ui.InvalidateLayout | ui.InvalidatePaint
	}
	if evt.IsKey() && evt.Key.Code == tea.KeyTab {
		if l.owner.ring {
			// The parent orders focus after the list.
			return ui.EventResult{}
		} else if l.owner.docked || l.owner.stats || evt.Key.Mod.Contains(tea.ModShift) {
			l.owner.FocusSearch()
		} else if l.owner.utilityActions.Bounds().W > 0 {
			l.owner.FocusUtilityActions()
		} else {
			l.owner.FocusPrimaryActions()
		}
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
