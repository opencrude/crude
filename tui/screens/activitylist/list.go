package activitylist

import (
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/text/textsearch"
	"crude/tui/cell"
	"crude/tui/screens/panelchrome"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/control"
)

const (
	ScreenID    ui.ComponentID = "activitylist"
	ListID      ui.ComponentID = "activitylist/list"
	FilterID    ui.ComponentID = "activitylist/filter"
	ScrollbarID ui.ComponentID = "activitylist/scrollbar"
	DividerID   ui.ComponentID = "activitylist/divider"
	ProgressID  ui.ComponentID = "activitylist/progress"

	ActionActivate = "sidebar.activate"
	// ActionBack leaves an in-place picker without changing its destination.
	ActionBack = "sidebar.back"
	// ActionRowMenu opens the resource menu for the addressed sidebar item.
	ActionRowMenu = "sidebar.row-menu"
	// ActionToggleFold carries the foldable ListItem whose subtree the user
	// asked to hide or show. The owner of the items decides and re-publishes.
	ActionToggleFold = "sidebar.toggle-fold"
	// ActionStart starts what a start row says, such as a new chat, and
	// ActionStartMenu opens the other ways to do so (SetStarts). The payload is
	// the component ID of the row.
	ActionStart     = "sidebar.start"
	ActionStartMenu = "sidebar.start-menu"
)

// treePrefixWidth reserves the icon before clipping deep tree connectors.
func treePrefixWidth(item ui.ListItem, width, iconWidth int) int {
	return min(3*item.Depth, max(0, width-4-iconWidth))
}

// doubleClickWindow matches the picker screens' click-arming interval.
const doubleClickWindow = 500 * time.Millisecond

// listTop is the search and the row below it, which shows progress while the
// list loads, so a refresh never moves the rows.
const listTop = panelchrome.HeaderRows + 1

// edge is the space between the side of a sidebar and the fill of a row.
const edge = 1

// phoneHeaderTop is the blank row above a phone's search bar, below the
// app bar.
const phoneHeaderTop = 1

// Screen is the shared body of the sidebars and of the lists that look like
// them: a search, the rows that start something new, and one list. A sidebar has
// no title, because the rail names it, and no line. Titles divide the list into
// groups. Nothing in it is closed at first, so nobody has to find out what opens.
type Screen struct {
	ui.Base
	filterControl bool
	starts        []*ui.StartRow // SetStarts
	page          *Page          // SetPage
	phone         bool           // full-width touch navigator, without a divider
	th            *theme.Theme
	tokens        *ui.TokenSet
	filter        *activityFilterField
	back          *ui.IconButton
	list          *sidebarList
	split         *ui.SplitModel
	divider       *ui.SplitDivider
	progress      *ui.ProgressRule
	// toolbar is an optional control row a destination places between the
	// search and the list (the Settings scope switch).
	toolbar ui.Component
	flush   bool // NewPanel: no leading inset beside a rail
	// tight leaves out the blank rows between the groups of a plain list
	// that does not fit; the rule of each title still divides them.
	tight, keepGroupSpacing bool
	// selection shares the search row with group actions while rows are
	// marked; selectionActions names them for the marked rows.
	selection        *ui.ActionBar
	selectionActions func([]ui.ListItem) []ui.ActionBarButton
	heading          string
	icon             string
	badge            string
}

func New(th *theme.Theme) *Screen {
	return NewNavigator(th, ScreenID)
}

// NewPicker mounts the navigator inside a pane. The pane owns its edges;
// a leading Back button replaces the sidebar icon.
func NewPicker(th *theme.Theme, id ui.ComponentID) *Screen {
	s := NewNavigator(th, id)
	s.divider = nil
	s.back = newBackButton(id, s.tokens)
	s.syncPrompt()
	s.SetActivateOnClick(true)
	return s
}

// SetPickerFocus keeps the keyboard choice visible while typing a query.
func (s *Screen) SetPickerFocus(focused bool) {
	s.list.pickerFocus = focused && s.back != nil
}

// NewPanel mounts the navigator in a docked panel or a panel window: search
// above one list that fills the panel. The panel owns its edges, so there is
// no divider and no Back button.
func NewPanel(th *theme.Theme, id ui.ComponentID) *Screen {
	s := NewNavigator(th, id)
	s.divider = nil
	// The panel's other pages start at its edge; so do this search and rows.
	s.flush, s.list.inset = true, 0
	s.syncPrompt()
	return s
}

// NewNavigator builds an independent sidebar.
func NewNavigator(th *theme.Theme, id ui.ComponentID) *Screen {
	if th == nil {
		th = theme.DefaultDark()
	}
	tokens := ui.NewTokenSet(th)
	s := &Screen{
		Base:    ui.NewBase(id),
		th:      th,
		tokens:  tokens,
		heading: "Agents",
	}
	filterID := ui.NewID(id, "filter")
	s.filter = &activityFilterField{Base: ui.NewBase(filterID), owner: s, field: ui.NewFilterField(filterID, tokens)}
	s.filter.SetPlaceholder("Search")
	s.syncPrompt()
	s.filter.OnChanged(func(string) {
		// Live publications keep their anchor. A different query has no
		// previous row, offset, hover or double-click target.
		s.list.forgetPointer()
		s.list.inner.Selection().ClearSelection()
		s.list.inner.Scroll().ScrollTo(0)
		s.applyFilter()
	})
	s.list = newSidebarList(id, tokens)
	s.progress = ui.NewProgressRule(ui.NewID(id, "progress"), tokens)
	s.progress.SetSurfaceBackground(ui.ColorBg)
	s.split = ui.NewSplitModel(ui.Horizontal)
	s.split.SetMinSizes(20, 0)
	s.divider = ui.NewSplitDivider(ui.NewID(id, "divider"), s.split)
	s.divider.SetTokens(tokens)
	return s
}

type activityFilterField struct {
	ui.Base
	owner *Screen
	field *ui.FilterField
}

// TextEditor is the search text: clipboard commands and the keyboard of a
// phone act on it.
func (f *activityFilterField) TextEditor() ui.TextClipboardTarget { return f.field.TextEditor() }

func (f *activityFilterField) SetPrompt(value string) { f.field.SetPrompt(value) }
func (f *activityFilterField) SetPromptPlacement(value ui.PromptPlacement) {
	f.field.SetPromptPlacement(value)
}
func (f *activityFilterField) SetPlaceholder(value string)   { f.field.SetPlaceholder(value) }
func (f *activityFilterField) OnChanged(fn func(string))     { f.field.OnChanged(fn) }
func (f *activityFilterField) Value() string                 { return f.field.Value() }
func (f *activityFilterField) SetTokens(tokens *ui.TokenSet) { f.field.SetTokens(tokens) }
func (f *activityFilterField) Measure(ctx ui.LayoutContext, cs ui.Constraints) ui.Size {
	return f.field.Measure(ctx, cs)
}
func (f *activityFilterField) Layout(ctx ui.LayoutContext, r ui.Rect) {
	f.SetBounds(r)
	f.field.Layout(ctx, ui.Rect{W: r.W, H: r.H})
}
func (f *activityFilterField) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	f.field.Paint(buf, ox+f.Bounds().X, oy+f.Bounds().Y, ctx)
}
func (f *activityFilterField) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if evt.Kind == ui.EventMouseWheel && f.owner != nil {
		ctx.LocalY += f.Bounds().Y
		return f.owner.Handle(ctx, evt)
	}
	if evt.IsKey() && f.owner != nil && f.owner.list != nil {
		list := f.owner.list
		if list.filtering && evt.Key.Mod == 0 && (evt.Key.Code == tea.KeyUp || evt.Key.Code == tea.KeyDown || evt.Key.Code == tea.KeyTab) {
			if list.enterFirst() {
				return focusTarget(list.ID())
			}
			return ui.EventResult{Handled: true}
		}
		if starts := f.owner.starts; len(starts) > 0 && !list.phone && evt.Key.Mod == 0 {
			switch evt.Key.Code {
			case tea.KeyUp:
				return ui.EventResult{Handled: true}
			case tea.KeyDown:
				return focusTarget(starts[0].ID())
			}
		}
		switch evt.Key.Code {
		case tea.KeyUp, tea.KeyDown, tea.KeyPgUp, tea.KeyPgDown, tea.KeyHome, tea.KeyEnd, tea.KeyEnter:
			return f.owner.list.Handle(ctx, evt)
		}
	}
	return f.field.Handle(ctx, evt)
}
func (f *activityFilterField) ControlActions() []control.Descriptor {
	if !f.owner.filterControl {
		return nil
	}
	actions := f.field.ControlActions()
	for i := range actions {
		if actions[i].ID == ActionActivate {
			actions[i].ID = "activate"
		}
	}
	return actions
}
func (f *activityFilterField) HandleControl(ctx ui.EventContext, op ui.ControlOperation) (ui.EventResult, error) {
	if !f.owner.filterControl {
		return ui.EventResult{}, &control.Fault{Code: control.Unavailable, Message: "Sidebar search is not available"}
	}
	if op.Verb == "activate" {
		if item, ok := f.owner.SelectedItem(); ok {
			return ui.EventResult{Handled: true, Action: &ui.Action{ID: ActionActivate, Payload: item}}, nil
		}
		return ui.EventResult{}, &control.Fault{Code: control.Unavailable, Message: "No matching settings"}
	}
	return f.field.HandleControl(ctx, op)
}

// SetFilterControl configures the destination's search prompt and semantic navigation.
func (s *Screen) SetFilterControl(label string, enabled bool) {
	s.filter.SetPlaceholder(label)
	s.filterControl = enabled
	var action string
	if enabled {
		action = ActionActivate
	}
	s.filter.field.SetSubmitAction(action)
}

func (f *activityFilterField) Semantics() ui.Semantics { return f.field.Semantics() }

func (s *Screen) SetHeading(h string) {
	s.heading = h
	if s.filter != nil {
		s.filter.SetPlaceholder("Search " + strings.ToLower(h))
	}
}

func (s *Screen) SetIcon(icon string) { s.icon = icon }

func (s *Screen) SetBadge(badge string) { s.badge = badge }

// SetToolbar places a destination's control row under the search, above the
// list, with one quiet row before the list. Nil removes it.
func (s *Screen) SetToolbar(toolbar ui.Component) { s.toolbar = toolbar }

// SetKeepGroupSpacing preserves the caller's spacer rows even when the
// navigator has to scroll, so resizing a window does not regroup its items.
func (s *Screen) SetKeepGroupSpacing(keep bool) { s.keepGroupSpacing = keep }

// toolbarRows is the toolbar and the space after it. On a phone the toolbar is
// one touch target high and goes with the search bar above it.
func (s *Screen) toolbarRows() int {
	if s.phone {
		return ui.PhoneTargetRows + ui.PhoneGroupGap
	}
	return 2
}

// SetLoading projects the catalog owner's state onto the shared progress rule.
// The Host supplies the same animation clock used by the launcher.
func (s *Screen) SetLoading(loading bool) { s.progress.SetActive(loading) }

// SetActivateOnClick lets navigation collections request confirmation on one
// click while picker-style collections retain click-to-select/double-to-open.
func (s *Screen) SetActivateOnClick(activate bool) { s.list.activateOnClick = activate }

// Start is a row that starts something new.
type Start struct {
	Icon  ui.ActionIcon
	Label string
	// More names the menu of the other ways to start. Without it the row has
	// no chevron.
	More string
	// Quiet leaves the lead of a phone's screen to the list.
	Quiet bool
}

// SetStarts shows a row for each start between the search and the list. A phone shows the first
// one as a floating button at the bottom.
func (s *Screen) SetStarts(starts ...Start) {
	for i := len(s.starts); i < len(starts); i++ {
		s.starts = append(s.starts, ui.NewStartRow(s.StartID(i), ActionStart, ActionStartMenu, s.tokens))
	}
	s.starts, s.list.above = s.starts[:len(starts)], ""
	if len(starts) > 0 && !s.phone {
		s.list.above = s.stop(len(starts))
	}
	for i, start := range starts {
		s.starts[i].Set(start.Icon, start.Label, start.More)
		s.starts[i].SetQuiet(start.Quiet)
		s.starts[i].SetNeighbors(s.stop(i), s.stop(i+2))
	}
}

// StartID is the component of a start row, counted from 0.
func (s *Screen) StartID(index int) ui.ComponentID {
	return ui.NewID(s.ID(), "start-"+strconv.Itoa(index))
}

// StartMenuRect is the place of a start row's menu, local to the row.
func (s *Screen) StartMenuRect(id ui.ComponentID) ui.Rect {
	for _, row := range s.starts {
		if row.ID() == id {
			return row.MoreRect()
		}
	}
	return ui.Rect{}
}

// TakesFocus reports whether id is a control of the panel other than its list.
func (s *Screen) TakesFocus(id ui.ComponentID) bool {
	return id == s.filter.ID() || slices.ContainsFunc(s.starts, func(row *ui.StartRow) bool { return row.ID() == id })
}

// stop is a control of the panel, counted from the top: the search, the start
// rows, and the list.
func (s *Screen) stop(index int) ui.ComponentID {
	switch {
	case index <= 0:
		return s.filter.ID()
	case index <= len(s.starts):
		return s.starts[index-1].ID()
	}
	return s.list.ID()
}

// sidebar reports that the screen stands beside the rail with its own edges, not
// in a panel or a picker.
func (s *Screen) sidebar() bool { return s.back == nil && !s.flush && !s.phone }

// syncPrompt puts the search icon on the icon column of a sidebar's rows. A panel
// and a picker have it at the end, as every other page does.
func (s *Screen) syncPrompt() {
	if s.back != nil || s.flush || !s.tokens.NerdFont() {
		s.filter.SetPrompt(ui.SearchGlyphEnd(s.tokens))
		s.filter.SetPromptPlacement(ui.PromptEnd)
		return
	}
	s.filter.SetPrompt(ui.SearchIcon(s.tokens) + strings.Repeat(" ", ui.RowIconColumns-1))
	s.filter.SetPromptPlacement(ui.PromptStart)
}

// SetHint is what the panel says below its few rows while there is room, such as
// what the person can do here. The zero state says nothing.
func (s *Screen) SetHint(state ui.EmptyState) { s.list.hint = state }

// SetEmpty is what the panel says while it has no rows.
func (s *Screen) SetEmpty(state ui.EmptyState) { s.list.empty = state }

// Animated reports that a visible row turns its mark of running work.
func (s *Screen) Animated() bool { return (s.list.busy || s.list.walk.Walking()) && s.page == nil }

// NextStep is the time until the title under the pointer moves, if one does.
func (s *Screen) NextStep(frame int) (time.Duration, bool) {
	if s.page != nil || !s.list.walk.Walking() {
		return 0, false
	}
	return s.list.walk.NextStep(frame), true
}

// ViewState is the search and the place of a view that the shell saves.
type ViewState struct {
	Filter, Selection string
	Offset            int
}

// ViewState returns the filter, selection and scroll offset of the view.
func (s *Screen) ViewState() ViewState {
	state := ViewState{Filter: s.filter.Value(), Offset: s.list.inner.Scroll().Offset()}
	if selected, ok := s.list.inner.Selected(); ok {
		state.Selection = selected.ID
	}
	return state
}

// RestoreViewState applies a saved filter, selection and scroll offset.
func (s *Screen) RestoreViewState(state ViewState) {
	s.list.forgetPointer()
	s.filter.field.SetValue(state.Filter)
	s.applyFilter()
	for index, item := range s.list.inner.Items() {
		if item.ID == state.Selection && state.Selection != "" {
			s.list.inner.SelectIndex(index)
		}
	}
	s.list.inner.Scroll().ScrollTo(state.Offset)
}

// RevealFirst puts the keyboard cursor on the first row. The caller moves the
// keyboard focus to the list.
func (s *Screen) RevealFirst() { s.list.enterFirst() }

// headerTop is the blank rows above a phone's search bar. A panel has its own
// below its tabs.
func (s *Screen) headerTop() int {
	if s.flush {
		return 0
	}
	return phoneHeaderTop
}

func (s *Screen) headerTitle() panelchrome.Title {
	return panelchrome.Title{Icon: s.icon, Badge: s.badge, Flush: s.flush, Phone: s.phone}
}

// SetItems replaces the rows of the panel. The shell calls this every frame, so
// identical content is a no-op, and the selection and the scroll survive. It
// reports whether the panel looks different, so the owner can mark its paint
// damage.
func (s *Screen) SetItems(items []ui.ListItem) bool {
	if s.list == nil || !s.list.setSource(items) {
		return false
	}
	s.applyFilter()
	return true
}

func (s *Screen) applyFilter() {
	query := textsearch.CompileListQuery(s.Query())
	s.list.filtering = !query.Empty()
	items := s.list.source
	if !query.Empty() {
		items = matchingRows(items, query)
		if s.filterControl {
			for _, item := range items {
				if strings.EqualFold(item.Label, strings.TrimSpace(s.Query())) {
					items = []ui.ListItem{item}
					break
				}
			}
		}
	}
	if s.tight {
		items = slices.DeleteFunc(slices.Clone(items), func(item ui.ListItem) bool { return item.Spacer })
	}
	applyVisibleItems(s.list.inner, items, s.phone)
}

// Adjacent ranked hits share their parent rows. Returning to a branch shows
// its context again, without duplicating a selectable resource or its count.
func matchingRows(source []ui.ListItem, query textsearch.ListQuery) []ui.ListItem {
	type hit struct {
		branch  []int
		penalty int
	}
	var hits []hit
	var branch []int
	for i, item := range source {
		branch = append(branch[:min(max(0, item.Depth), len(branch))], i)
		if item.Selectable() && matches(item, query) {
			penalty := query.CasePenalty(item.Label, item.SearchName, item.LabelSuffix, item.Subtitle, item.SearchText, item.Detail)
			hits = append(hits, hit{slices.Clone(branch), penalty})
		}
	}
	textsearch.SortTree(hits, func(i int) int { return len(hits[i].branch) }, func(i, j int) bool {
		return hits[i].penalty < hits[j].penalty
	})
	items := make([]ui.ListItem, 0, len(hits))
	var previous, rows []int
	for _, hit := range hits {
		for depth, index := range hit.branch {
			if depth < len(previous) && previous[depth] == index {
				continue
			}
			if depth < len(rows) {
				items[rows[depth]].TreeLast = false
				rows, previous = rows[:depth], previous[:depth]
			}
			item := source[index]
			if depth+1 < len(hit.branch) {
				item = ui.ListItem{Label: item.Label, Icon: item.Icon, Disabled: true}
			}
			item.Depth, item.TreeLast, item.Foldable = depth, true, false
			rows = append(rows, len(items))
			items = append(items, item)
		}
		previous = hit.branch
	}
	return items
}

func applyVisibleItems(inner *ui.VirtualList, items []ui.ListItem, phone bool) {
	prevID := ""
	if it, ok := inner.Selected(); ok && !it.Disabled {
		prevID = it.ID
	}
	prevOffset := inner.Scroll().Offset()
	rows := make([]ui.VirtItem, len(items))
	selected := -1
	for i, item := range items {
		height := 1
		switch {
		case phone:
			height = phoneRowHeight(item)
		case item.Subtitle != "":
			height = 2
		}
		rows[i] = ui.VirtItem{ID: item.ID, Label: item.Label, Height: height, Disabled: !item.Selectable(), Command: item.Command, Payload: item}
		if item.Selectable() && (selected < 0 || item.ID == prevID) {
			selected = i
		}
	}
	inner.SetItems(rows)
	inner.SelectIndex(selected)
	inner.Scroll().ScrollTo(prevOffset)
}

// phoneRow gives the quiet continuation of a label a line of its own: a
// phone is too narrow for a name and a title beside each other.
func phoneRow(item ui.ListItem) ui.ListItem {
	if item.Subtitle == "" {
		item.Subtitle, item.LabelSuffix = item.LabelSuffix, ""
	}
	return item
}

// phoneRowHeight is the height of a row on a phone: one touch target for a
// line of text, one more row for a second line, two rows for a group
// title (a blank row and the title) and one for a spacer or separator.
func phoneRowHeight(item ui.ListItem) int {
	item = phoneRow(item)
	switch {
	case item.Spacer, item.Separator:
		return 1
	case item.Header:
		return 2
	case item.Subtitle != "":
		return ui.PhoneTargetRows + 1
	}
	return ui.PhoneTargetRows
}

// SameRows reports whether two item slices carry the same visible data.
// Payload-bearing items never compare equal so stale payloads cannot be
// retained by the skip path.
func SameRows(a, b []ui.ListItem) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		x, y := a[i], b[i]
		if x.Payload != nil || y.Payload != nil {
			return false
		}
		if x.ID != y.ID || x.Label != y.Label || x.LabelSuffix != y.LabelSuffix || x.Detail != y.Detail || x.Subtitle != y.Subtitle || x.Icon != y.Icon || x.IconMark != y.IconMark || x.IconTone != y.IconTone {
			return false
		}
		if x.Trailing != y.Trailing || x.SearchText != y.SearchText || x.SearchName != y.SearchName || x.Tooltip != y.Tooltip {
			return false
		}
		if x.Disabled != y.Disabled || x.Header != y.Header || x.Separator != y.Separator || x.Spacer != y.Spacer {
			return false
		}
		if x.Command != y.Command {
			return false
		}
		if x.Active != y.Active {
			return false
		}
		if x.Depth != y.Depth || x.TreeLast != y.TreeLast || x.Foldable != y.Foldable || x.Folded != y.Folded {
			return false
		}
		if x.Prose != y.Prose || x.Busy != y.Busy || x.DetailTone != y.DetailTone {
			return false
		}
	}
	return true
}

// matches searches names, titles and paths with the shared list query. A
// long summary is prose and cannot create weak fuzzy hits.
func matches(item ui.ListItem, query textsearch.ListQuery) bool {
	if item.Prose {
		return query.MatchWithProse(item.SearchText, item.Label, item.SearchName, item.LabelSuffix, item.Subtitle)
	}
	return query.Match(item.Label, item.SearchName, item.Detail, item.Subtitle, item.SearchText)
}

func (s *Screen) SetSplitMaxFirst(n int) {
	if s.split != nil {
		s.split.SetMaxFirst(n)
	}
}

func (s *Screen) SplitFirst() int {
	if s.split == nil {
		return 0
	}
	return s.split.FirstSize()
}

func (s *Screen) SetTokens(tokens *ui.TokenSet) {
	s.tokens = tokens
	if s.back != nil {
		s.back.SetTokens(tokens)
	}
	if s.filter != nil {
		s.filter.SetTokens(tokens)
		s.syncPrompt()
	}
	if s.list != nil {
		s.list.SetTokens(tokens)
	}
	for _, row := range s.starts {
		row.SetTokens(tokens)
	}
	if s.divider != nil {
		s.divider.SetTokens(tokens)
	}
	if s.progress != nil {
		s.progress.SetTokens(tokens)
	}
}

func (s *Screen) SetTheme(th *theme.Theme) {
	if th == nil {
		return
	}
	s.th = th
	s.SetTokens(ui.NewTokenSet(th))
}

func (s *Screen) Children() []ui.Component {
	out := make([]ui.Component, 0, 8)
	if s.back != nil {
		out = append(out, s.back)
	}
	if s.page != nil {
		out = append(out, s.page.Body)
	} else {
		out = append(out, s.filter, s.list, s.list.scrollbar)
		for _, row := range s.starts {
			out = append(out, row)
		}
		if s.toolbar != nil {
			out = append(out, s.toolbar)
		}
		if s.selection != nil {
			out = append(out, s.selection)
		}
	}
	if s.divider != nil {
		out = append(out, s.divider)
	}
	return append(out, s.progress)
}

// SetSelectionBar gives marked rows joined group actions on the search row,
// as the other Workspace pages do. actions names the buttons for the marked
// rows in display order; the bar's own Clear button ends them.
func (s *Screen) SetSelectionBar(bar *ui.ActionBar, actions func([]ui.ListItem) []ui.ActionBarButton) {
	s.selection, s.selectionActions = bar, actions
}

// MarkedItems returns the checked rows in display order, never the cursor.
func (s *Screen) MarkedItems() []ui.ListItem {
	marks := s.list.inner.Marks()
	if marks.Count() == 0 {
		return nil
	}
	var out []ui.ListItem
	for _, row := range s.list.inner.Items() {
		if marks.Has(row.ID) {
			if item, ok := row.Payload.(ui.ListItem); ok {
				out = append(out, item)
			}
		}
	}
	return out
}

// ClearMarks releases every check and returns the keyboard to the rows.
func (s *Screen) ClearMarks() ui.EventResult {
	s.list.inner.Marks().Clear()
	return ui.EventResult{Handled: true, Action: &ui.Action{ID: "ui.focus", Payload: s.list.ID()}, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint | ui.InvalidateFocus}
}

func (s *Screen) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: cs.MaxH})
}

// contentWidth is the pane width left of the divider column.
func (s *Screen) contentWidth(r ui.Rect) int {
	if r.W > 1 && !s.phone && s.divider != nil {
		return r.W - 1
	}
	return r.W
}

// listWidth is the width of everything above the rows. A sidebar keeps a margin at
// both ends, where its scrollbar and a phone's stand.
func (s *Screen) listWidth(r ui.Rect) int {
	if s.sidebar() {
		return max(0, s.contentWidth(r)-2*edge)
	}
	if s.phone || !s.list.scrollbar.NeededForViewport(r.H-s.listTopRow(r)) {
		return s.contentWidth(r)
	}
	width := panelchrome.BodyWidth(s.contentWidth(r), true)
	if s.flush {
		width-- // its rows have no margin of their own before the scrollbar
	}
	return max(0, width)
}

// shortPanel is the height below which the blank row above the list goes to it. The
// header of checked rows keeps a row there at every height.
const shortPanel = 14

func (s *Screen) listTopRow(r ui.Rect) int {
	top := listTop
	switch {
	case s.phone:
		// A blank row, the search bar, then one row that shows progress
		// while loading.
		top = s.headerTop() + s.headerTitle().Rows() + 1
	case s.sidebar():
		top += len(s.starts)
		if r.H < shortPanel && !s.checking() {
			top--
		}
	case s.back != nil && r.H < top+4:
		// Prefer the rows to the line below the search.
		top = panelchrome.HeaderRows
	}
	if s.toolbar != nil {
		top += s.toolbarRows()
	}
	return min(top, max(0, r.H))
}

// fab is the place of a phone's first start: at the bottom right, as in native
// apps. The rows end one row above it, so it never covers one.
func (s *Screen) fab(r ui.Rect) ui.Rect {
	if !s.phone || len(s.starts) == 0 || s.list.filtering || len(s.MarkedItems()) > 0 {
		return ui.Rect{}
	}
	w := min(r.W-2*ui.PhoneMargin, s.starts[0].FloatWidth())
	return ui.Rect{X: r.W - ui.PhoneMargin - w, Y: max(0, r.H-1-ui.PhoneTargetRows), W: w, H: ui.PhoneTargetRows}
}

// Layout aligns the header, the lead button and the rows.
func (s *Screen) Layout(ctx ui.LayoutContext, r ui.Rect) {
	s.SetBounds(r)
	if phone := ctx.Phone(); s.phone != phone {
		s.phone = phone
		s.list.phone = phone
		s.list.inset, s.list.end = panelchrome.PadLeft, 1
		switch {
		case s.flush:
			// The panel around the list has the phone margins already.
			s.list.inset, s.list.end = 0, 0
		case phone:
			s.list.inset, s.list.end = ui.PhoneMargin, ui.PhoneMargin
		}
		s.applyFilter() // rebuild row heights only on a device transition
	}
	s.layoutDivider(ctx, r)
	if s.page != nil {
		s.layoutPage(ctx, r)
		return
	}
	bleed := 0
	if s.flush && !s.phone && ctx.DockInset > 0 {
		bleed = 1 // the fill of a row ends in the margin of the panel
	}
	if s.flush && s.list.inset != bleed {
		s.list.inset, s.list.end = bleed, bleed
		s.applyFilter()
	}
	contentW := s.contentWidth(r)
	listY := s.listTopRow(r)
	listH := max(0, r.H-listY)
	fab := s.fab(r)
	if !fab.Empty() {
		listH = max(0, fab.Y-1-listY)
	}
	if tight := !s.keepGroupSpacing && s.overflows(listH); tight != s.tight {
		s.tight = tight
		s.applyFilter()
	}
	listW := s.listWidth(r)
	field := s.headerTitle().FieldRect(listW)
	x := 0
	if s.sidebar() {
		// The search stands on the columns of the rows, above the starts.
		x = edge
		field = ui.Rect{X: edge + s.list.inset, W: max(0, listW-s.list.inset), H: 1}
	}
	if s.phone {
		field.Y += s.headerTop()
	}
	if s.back != nil {
		w := s.back.Measure(ctx, ui.Loose(field.W, field.H)).W
		s.back.Layout(ctx, ui.Rect{X: field.X, W: w, H: field.H})
		field.X, field.W = field.X+w, field.W-w
	}
	if s.selection != nil {
		marked := s.MarkedItems()
		var actions []ui.ActionBarButton
		if len(marked) > 0 && s.selectionActions != nil {
			actions = s.selectionActions(marked)
		}
		field.W = s.selection.LayoutSelection(ctx, field, 12, len(marked), actions...)
	}
	s.filter.Layout(ctx, field)
	_, rule := s.selectionRow(listW, listY)
	if (s.phone || s.sidebar()) && !s.progress.Active() {
		rule = ui.Rect{} // the line shows only while the list loads
	}
	if ctx.DockInset > 0 && !rule.Empty() {
		if rule.X == 0 {
			rule.X = -ctx.DockInset
		}
		rule.W = r.W + ctx.DockInset - rule.X
	}
	s.progress.Layout(ctx, rule)
	for i, row := range s.starts {
		at := ui.Rect{X: x, Y: i + 1, W: listW, H: 1}
		if i+1 >= r.H || !s.sidebar() {
			at = ui.Rect{}
		}
		if i == 0 && !fab.Empty() {
			at = fab
		}
		row.Layout(ctx, at)
	}
	if s.toolbar != nil {
		width := max(0, listW-2*panelchrome.PadLeft)
		y := listY - s.toolbarRows()
		bar := ui.Rect{X: x + panelchrome.PadLeft, Y: y, W: width, H: min(1, max(0, r.H-y))}
		if s.phone {
			// A phone puts the toolbar below its search bar, one touch
			// target high on the phone margins.
			bar = ui.Rect{X: ui.PhoneMargin, Y: y, W: max(0, listW-2*ui.PhoneMargin), H: min(ui.PhoneTargetRows, max(0, r.H-y))}
		}
		s.toolbar.Layout(ctx, bar)
	}
	s.list.loading = s.progress.NeedsFrame()
	s.list.Layout(ctx, ui.Rect{X: x - bleed, Y: listY, W: listW + 2*bleed, H: listH})
	if listH <= 0 || contentW < 1 || !s.list.scrollbar.NeededForViewport(listH) {
		s.list.scrollbar.Layout(ctx, ui.Rect{})
		return
	}
	barW := contentW - panelchrome.BodyWidth(contentW, true)
	if s.phone {
		barW = 1
	}
	s.list.scrollbar.Layout(ctx, ui.Rect{X: contentW - barW, Y: listY, W: barW, H: listH})
}

func (s *Screen) layoutDivider(ctx ui.LayoutContext, r ui.Rect) {
	switch {
	case s.divider == nil:
	case s.phone:
		s.divider.Layout(ctx, ui.Rect{})
	case r.W > 0:
		if s.split != nil && !s.split.Dragging() {
			s.split.SetFirstSize(r.W - 1)
		}
		s.divider.SetCurrentFirst(r.W - 1)
		s.divider.Layout(ctx, ui.Rect{X: r.W - 1, Y: 0, W: 1, H: r.H})
	}
}

// overflows reports whether the list needs more than height with a blank row
// between its groups. The answer does not depend on what it shows now.
func (s *Screen) overflows(height int) bool {
	if s.phone {
		return false
	}
	rows, gaps := 0, 0
	for _, item := range s.list.source {
		rows++
		switch {
		case item.Spacer:
			gaps++
		case item.Subtitle != "":
			rows++
		}
	}
	return gaps > 0 && rows > height
}

// checking reports that rows are checked, so their header shows.
func (s *Screen) checking() bool { return s.list.rowActions && s.list.inner.Marks().Count() > 0 }

func (s *Screen) selectionRow(width, top int) (ui.Rect, ui.Rect) {
	rows, x := s.headerTitle().Rows(), 0
	switch {
	case s.phone:
		rows += s.headerTop()
	case s.sidebar():
		rows, x = rows+len(s.starts), edge
	}
	row := ui.Rect{X: x, Y: rows, W: width, H: min(1, max(0, top-rows))}
	if !s.checking() {
		return ui.Rect{}, row
	}
	if !s.phone {
		row.X, row.W = row.X+s.list.inset, row.W-s.list.inset
	}
	return s.list.inner.SelectionHeader().Split(row, 0)
}

func (s *Screen) Paint(buf *surface.CellBuffer, ox, oy int, _ ui.PaintContext) {
	r := s.Bounds()
	if r.Empty() || buf == nil {
		return
	}
	bg := cell.NoColor
	if s.tokens != nil {
		bg = s.tokens.Color(ui.ColorBg)
	}
	ui.FillRect(buf, ox, oy, r, cell.BlankCell(bg))
	if s.page != nil {
		s.paintPageTitle(buf, ox+r.X, oy+r.Y, r)
		return
	}
	if !s.sidebar() {
		body := ui.Rect{X: r.X, Y: r.Y, W: s.list.Bounds().W, H: r.H}
		if s.phone {
			body.Y, body.H = body.Y+s.headerTop(), max(0, body.H-s.headerTop())
		}
		panelchrome.PaintTitle(buf, ox, oy, body, s.tokens, s.headerTitle())
	}
	if head, _ := s.selectionRow(s.list.Bounds().W, s.list.Bounds().Y); !head.Empty() {
		s.list.inner.SelectionHeader().Paint(buf, ox+r.X, oy+r.Y, head, s.tokens)
	}
}

// Filtering reports whether the current query filters the panel's rows.
func (s *Screen) Filtering() bool { return s.list.filtering }

// Query returns the current panel filter.
func (s *Screen) Query() string {
	if s == nil || s.filter == nil {
		return ""
	}
	return s.filter.Value()
}

// ItemAtLocalY resolves a panel-local row to its visible list item. Chrome,
// titles, the scrollbar and empty rows return false.
func (s *Screen) ItemAtLocalY(localY int) (ui.ListItem, bool) {
	if s == nil || s.list == nil || s.page != nil {
		return ui.ListItem{}, false
	}
	item, ok := s.list.rowAt(localY - s.list.Bounds().Y)
	if !ok || item.Disabled {
		return ui.ListItem{}, false
	}
	value, ok := item.Payload.(ui.ListItem)
	return value, ok
}

// SelectedItem returns the item under the keyboard cursor.
func (s *Screen) SelectedItem() (ui.ListItem, bool) {
	if s == nil || s.list == nil {
		return ui.ListItem{}, false
	}
	item, ok := s.list.inner.Selected()
	if !ok {
		return ui.ListItem{}, false
	}
	value, ok := item.Payload.(ui.ListItem)
	return value, ok
}

// Handle catches pointer events that miss every child. Wheel anywhere in the
// pane scrolls the list; scrollbar hit slop and capture stay Host-owned.
func (s *Screen) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	escape := evt.IsKey() && evt.Key.Code == tea.KeyEsc && evt.Key.Mod == 0
	if escape && (s.back != nil || s.page != nil) {
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: ActionBack}}
	}
	if s.page != nil {
		return ui.EventResult{Handled: evt.Kind == ui.EventMouseClick}
	}
	if escape && s.list.rowActions && s.list.inner.Marks().Count() > 0 {
		return s.ClearMarks()
	}
	listY := s.list.Bounds().Y
	switch evt.Kind {
	case ui.EventMouseWheel:
		child := ctx
		child.LocalY = ctx.LocalY - listY
		return s.list.Handle(child, evt)
	case ui.EventMouseClick:
		if head, _ := s.selectionRow(s.list.Bounds().W, listY); !head.Empty() {
			if result := s.list.inner.SelectionHeader().Handle(ctx, evt, head); result.Handled {
				return result
			}
		}
		if evt.MouseClick.Button == tea.MouseLeft {
			return ui.EventResult{Handled: true}
		}
	}
	return ui.EventResult{}
}

func (s *Screen) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleGroup, Label: s.heading}
}

// EnableRowActions distinguishes managed resources from a page navigator.
func (s *Screen) EnableRowActions(enabled bool) {
	action := ""
	if enabled {
		action = ActionRowMenu
	}
	s.list.rowActions = enabled
	s.list.inner.SetRowActions(action)
}

// ActionRows are the row with id, or all checked rows when it is one of them,
// and the commands that check rows.
func (s *Screen) ActionRows(id string) ([]ui.ListItem, []ui.ContextMenuItem) {
	rows := s.list.inner.ActionRows(id)
	if len(rows) == 0 {
		return nil, nil
	}
	items := make([]ui.ListItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, row.Payload.(ui.ListItem))
	}
	return items, s.list.inner.SelectionItems(id)
}
