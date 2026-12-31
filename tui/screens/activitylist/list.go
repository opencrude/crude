package activitylist

import (
	"slices"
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
	// ActionToggleSection carries the ID of the accordion Section whose
	// header the user clicked or toggled with Enter, Space, Left or Right.
	// The owner decides and re-publishes with SetSections.
	ActionToggleSection = "sidebar.toggle-section"
	// ActionLeaveBody is sent by a SectionBody when the keyboard leaves
	// it. Payload: LeaveBody.
	ActionLeaveBody = "sidebar.leave-body"
)

// treePrefixWidth reserves the icon before clipping deep tree connectors.
func treePrefixWidth(item ui.ListItem, width, iconWidth int) int {
	return min(3*item.Depth, max(0, width-4-iconWidth))
}

// doubleClickWindow matches the picker screens' click-arming interval.
const doubleClickWindow = 500 * time.Millisecond

// Reserve the launcher's standard progress rule beneath search, whether idle
// or loading, so refresh never moves the resource hit targets.
const listTop = panelchrome.HeaderRows + 1

const emptyStateText = "No items"

// phoneHeaderTop is the blank row above a phone's search bar, below the
// app bar.
const phoneHeaderTop = 1

// Screen is the shared sidebar body for Workspaces, Agents, Skills, and MCP.
// Plain views publish one list with SetItems; Agents publishes collapsible
// sections with SetSections. One search field filters every section.
type Screen struct {
	ui.Base
	filterControl bool
	phone         bool // full-width touch navigator, without a divider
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
	s.back = ui.NewIconButton(ui.NewID(id, "back"), "←", "Back", ActionBack, s.tokens)
	s.back.SetInline(true)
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
	s.filter.SetPrompt(ui.SearchGlyphEnd(tokens))
	s.filter.SetPromptPlacement(ui.PromptEnd)
	s.filter.SetPlaceholder("Search agents")
	s.filter.OnChanged(func(string) {
		// Live publications keep their anchor. A different query has no
		// previous row, offset, hover or double-click target.
		s.list.cursor, s.list.onHeader = 0, false
		s.list.lastClickID, s.list.lastClickAt, s.list.hoverID, s.list.hoverHeader = "", time.Time{}, "", -1
		s.list.openedAt = time.Time{}
		for _, sec := range s.list.sections {
			sec.closedInSearch = false
			sec.list.Selection().ClearSelection()
			sec.list.Scroll().ScrollTo(0)
		}
		s.applyFilter()
	})
	s.list = newSidebarList(id, tokens)
	s.progress = ui.NewProgressRule(ui.NewID(id, "progress"), tokens)
	s.progress.SetSurfaceBackground(ui.ColorBg)
	s.split = ui.NewSplitModel(ui.Horizontal)
	s.split.SetMinSizes(12, 0)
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
			if first := list.firstResultSection(); first >= 0 {
				list.enter(first, false)
				return focusSearchTarget(list.ID())
			}
			return ui.EventResult{Handled: true}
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

type ViewState struct {
	Filter, Selection string
	Offset            int
}

// ViewState returns the filter, selection and scroll offset of the view. The
// offset is the first scrollable body's; the selection is the keyboard cursor's row.
func (s *Screen) ViewState() ViewState {
	state := ViewState{Filter: s.filter.Value(), Offset: s.list.inner.Scroll().Offset()}
	if selected, ok := s.list.active().list.Selected(); ok && !s.list.onHeader {
		state.Selection = selected.ID
	}
	return state
}

// RestoreViewState applies a saved filter, selection and scroll offset. The
// selection may be in any section.
func (s *Screen) RestoreViewState(state ViewState) {
	s.list.lastClickID, s.list.lastClickAt, s.list.hoverID, s.list.hoverHeader = "", time.Time{}, "", -1
	s.list.openedAt = time.Time{}
	s.filter.field.SetValue(state.Filter)
	s.applyFilter()
	s.list.cursor, s.list.onHeader = 0, false
	for number, sec := range s.list.sections {
		for index, item := range sec.list.Items() {
			if item.ID == state.Selection && state.Selection != "" {
				sec.list.SelectIndex(index)
				s.list.cursor = number
			}
		}
	}
	s.list.settleCursor()
	s.list.inner.Scroll().ScrollTo(state.Offset)
}

// RevealSection puts the keyboard cursor on the first row of the section
// with id, or on its header when it shows no rows. The owner expands the
// section first; the caller moves keyboard focus to the list.
func (s *Screen) RevealSection(id string) bool {
	for index, sec := range s.list.sections {
		if sec.id == id && sec.titled() {
			sec.open = s.list.isOpen(sec)
			s.list.enter(index, false)
			sec.list.Scroll().ScrollTo(0)
			return true
		}
	}
	return false
}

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

// SetItems shows one plain list and replaces its unfiltered source data. The
// shell calls this every frame, so identical content is a no-op and
// selection/scroll survive paint. It reports whether the panel looks
// different, so the owner can mark the panel's paint damage.
func (s *Screen) SetItems(items []ui.ListItem) bool {
	if s.list == nil {
		return false
	}
	shape := s.list.usePlain()
	if s.list.sections[0].setSource(items) || shape {
		s.applyFilter()
		return true
	}
	return false
}

// SetSections shows collapsible sections in order. Like SetItems it runs
// every frame: unchanged sections are a no-op, and each section keeps its
// selection and scroll by ID. It reports whether the panel looks different.
func (s *Screen) SetSections(sections []Section) bool {
	if s.list == nil {
		return false
	}
	shape, changed := s.list.useSections(sections)
	for index, spec := range sections {
		shape = s.list.sections[index].setSource(spec.Items) || shape
	}
	if shape {
		s.applyFilter()
	}
	return shape || changed
}

func (s *Screen) applyFilter() {
	query := textsearch.CompileListQuery(s.Query())
	if filtering := !query.Empty(); filtering != s.list.filtering {
		// Each search starts with every section open.
		s.list.filtering = filtering
		for _, sec := range s.list.sections {
			sec.closedInSearch = false
		}
	}
	for _, sec := range s.list.sections {
		items := sec.source
		if !query.Empty() {
			items = matchingRows(sec.source, query)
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
		sec.count = 0
		for _, item := range items {
			if item.Selectable() && !item.Command && (!sec.countRoots || item.Depth == 0 || s.list.filtering) {
				sec.count++
			}
		}
		applyVisibleItems(sec.list, items, s.phone)
	}
	s.list.settleCursor()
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
			penalty := query.CasePenalty(item.Label, item.LabelSuffix, item.Subtitle, item.SearchText, item.Detail)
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

// itemsEquivalent reports whether two item slices carry the same visible
// data. Payload-bearing items never compare equal so stale payloads cannot
// be retained by the skip path.
func itemsEquivalent(a, b []ui.ListItem) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		x, y := a[i], b[i]
		if x.Payload != nil || y.Payload != nil {
			return false
		}
		if x.ID != y.ID || x.Label != y.Label || x.LabelSuffix != y.LabelSuffix || x.Detail != y.Detail || x.Subtitle != y.Subtitle || x.Icon != y.Icon || x.IconTone != y.IconTone {
			return false
		}
		if x.Trailing != y.Trailing || x.SearchText != y.SearchText || x.Tooltip != y.Tooltip {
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
		if x.Prose != y.Prose {
			return false
		}
	}
	return true
}

// matches searches names, titles and paths with the shared list query. A
// long summary is prose and cannot create weak fuzzy hits.
func matches(item ui.ListItem, query textsearch.ListQuery) bool {
	if item.Prose {
		return query.MatchWithProse(item.SearchText, item.Label, item.LabelSuffix, item.Subtitle)
	}
	return query.Match(item.Label, item.Detail, item.Subtitle, item.SearchText)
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
		s.filter.SetPrompt(ui.SearchGlyphEnd(tokens))
		s.filter.SetPromptPlacement(ui.PromptEnd)
	}
	if s.list != nil {
		s.list.SetTokens(tokens)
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
	out := make([]ui.Component, 0, 6)
	if s.back != nil {
		out = append(out, s.back)
	}
	if s.filter != nil {
		out = append(out, s.filter)
	}
	if s.list != nil {
		out = append(out, s.list)
		for _, sec := range s.list.sections {
			out = append(out, sec.scrollbar)
		}
		// Bodies follow the list, so they paint over its rows and take the
		// pointer there.
		for _, sec := range s.list.sections {
			if sec.body != nil && sec.open {
				out = append(out, sec.body)
			}
		}
	}
	if s.divider != nil {
		out = append(out, s.divider)
	}
	if s.progress != nil {
		out = append(out, s.progress)
	}
	if s.toolbar != nil {
		out = append(out, s.toolbar)
	}
	if s.selection != nil {
		out = append(out, s.selection)
	}
	return out
}

// SetSelectionBar gives marked rows joined group actions on the search row,
// as the other Workspace pages do. actions names the buttons for the marked
// rows in display order; the bar's own Clear button ends them.
func (s *Screen) SetSelectionBar(bar *ui.ActionBar, actions func([]ui.ListItem) []ui.ActionBarButton) {
	s.selection, s.selectionActions = bar, actions
}

// MarkedItems returns the checked rows in display order, never the cursor.
func (s *Screen) MarkedItems() []ui.ListItem {
	var out []ui.ListItem
	for _, sec := range s.list.sections {
		marks := sec.list.Marks()
		if marks.Count() == 0 {
			continue
		}
		for _, row := range sec.list.Items() {
			if marks.Has(row.ID) {
				if item, ok := row.Payload.(ui.ListItem); ok {
					out = append(out, item)
				}
			}
		}
	}
	return out
}

// ClearMarks releases every check and returns the keyboard to the rows.
func (s *Screen) ClearMarks() ui.EventResult {
	for _, sec := range s.list.sections {
		sec.list.Marks().Clear()
	}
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

// All open sections share one edge, including the header and command rows.
// A phone's scrollbar stands in the margin beside the rows.
func (s *Screen) listWidth(r ui.Rect) int {
	if s.phone {
		return s.contentWidth(r)
	}
	for _, sec := range s.list.sections {
		if sec.open && sec.bodyH > 0 && sec.scrollbar.NeededForViewport(sec.bodyH) {
			width := panelchrome.BodyWidth(s.contentWidth(r), true)
			if s.flush {
				width-- // its rows have no margin of their own before the scrollbar
			}
			return max(0, width)
		}
	}
	return s.contentWidth(r)
}

func (s *Screen) listTopRow(r ui.Rect) int {
	top := listTop
	if s.phone {
		// A blank row, the search bar, then one row that shows progress
		// while loading.
		top = s.headerTop() + s.headerTitle().Rows() + 1
	}
	if s.back != nil && !s.phone && r.H < top+2*len(s.list.sections) {
		// Prefer a visible choice under each heading to the header rule.
		top = panelchrome.HeaderRows
	}
	if s.toolbar != nil {
		top += s.toolbarRows()
	}
	return min(top, max(0, r.H))
}

// Layout aligns the header and open sections with their shared content edge.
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
	if tight := !s.keepGroupSpacing && s.overflows(listH); tight != s.tight {
		s.tight = tight
		s.applyFilter()
	}
	s.list.place(contentW+2*bleed, listH)
	listW := s.listWidth(r)
	if listW != contentW {
		// A scrollbar beside another section narrows every body.
		s.list.place(listW+2*bleed, listH)
	}
	if s.filter != nil {
		field := s.headerTitle().FieldRect(listW)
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
	}
	_, rule := s.selectionRow(listW, listY)
	if s.phone && !s.progress.Active() {
		rule = ui.Rect{} // a phone shows the rule only while it loads
	}
	if ctx.DockInset > 0 && !rule.Empty() {
		if rule.X == 0 {
			rule.X = -ctx.DockInset
		}
		rule.W = r.W + ctx.DockInset - rule.X
	}
	s.progress.Layout(ctx, rule)
	if s.toolbar != nil {
		width := max(0, listW-2*panelchrome.PadLeft)
		bar := ui.Rect{X: panelchrome.PadLeft, Y: listTop, W: width, H: min(1, max(0, r.H-listTop))}
		if s.phone {
			// A phone puts the toolbar below its search bar, one touch
			// target high on the phone margins.
			y := s.headerTop() + s.headerTitle().Rows() + 1
			bar = ui.Rect{X: ui.PhoneMargin, Y: y, W: max(0, listW-2*ui.PhoneMargin), H: min(ui.PhoneTargetRows, max(0, r.H-y))}
		}
		s.toolbar.Layout(ctx, bar)
	}
	if s.list != nil {
		s.list.loading = s.progress.NeedsFrame()
		s.list.Layout(ctx, ui.Rect{X: -bleed, Y: listY, W: listW + 2*bleed, H: listH})
		// Each open body has its own scrollbar beside it.
		for _, sec := range s.list.sections {
			if !sec.open || sec.bodyH <= 0 || contentW < 1 || !sec.scrollbar.NeededForViewport(sec.bodyH) {
				sec.scrollbar.Layout(ctx, ui.Rect{})
				continue
			}
			barW := contentW - panelchrome.BodyWidth(contentW, true)
			if s.phone {
				barW = 1
			}
			sec.scrollbar.Layout(ctx, ui.Rect{X: contentW - barW, Y: listY + sec.bodyY, W: barW, H: sec.bodyH})
		}
		for _, sec := range s.list.sections {
			if sec.body != nil && sec.open {
				sec.body.Layout(ctx, ui.Rect{Y: listY + sec.bodyY, W: listW, H: max(0, sec.bodyH)})
			}
		}
	}
	if s.phone && s.divider != nil {
		s.divider.Layout(ctx, ui.Rect{})
	} else if s.divider != nil && r.W > 0 {
		if s.split != nil && !s.split.Dragging() {
			s.split.SetFirstSize(r.W - 1)
		}
		s.divider.SetCurrentFirst(r.W - 1)
		s.divider.Layout(ctx, ui.Rect{X: r.W - 1, Y: 0, W: 1, H: r.H})
	}
}

// overflows reports whether a plain list needs more than height with a blank
// row between its groups. The answer does not depend on what it shows now.
func (s *Screen) overflows(height int) bool {
	if s.phone || s.list.accordion() {
		return false
	}
	rows, gaps := 0, 0
	for _, sec := range s.list.sections {
		for _, item := range sec.source {
			rows++
			switch {
			case item.Spacer:
				gaps++
			case item.Subtitle != "":
				rows++
			}
		}
	}
	return gaps > 0 && rows > height
}

func (s *Screen) selectionRow(width, top int) (ui.Rect, ui.Rect) {
	rows := s.headerTitle().Rows()
	if s.phone {
		rows += s.headerTop()
	}
	row := ui.Rect{Y: rows, W: width, H: min(1, max(0, top-rows))}
	if !s.list.rowActions || s.list.accordion() || s.list.inner.Marks().Count() == 0 {
		return ui.Rect{}, row
	}
	if !s.phone {
		row.X, row.W = s.list.inset, row.W-s.list.inset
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
	body := ui.Rect{X: r.X, Y: r.Y, W: s.list.Bounds().W, H: r.H}
	if s.phone {
		body.Y, body.H = body.Y+s.headerTop(), max(0, body.H-s.headerTop())
	}
	panelchrome.PaintTitle(buf, ox, oy, body, s.tokens, s.headerTitle())
	if head, _ := s.selectionRow(body.W, s.list.Bounds().Y); !head.Empty() {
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
// section headers, scrollbar, and empty rows return false.
func (s *Screen) ItemAtLocalY(localY int) (ui.ListItem, bool) {
	if s == nil || s.list == nil {
		return ui.ListItem{}, false
	}
	_, item, ok := s.list.rowAt(localY - s.listTopRow(s.Bounds()))
	if !ok || item.Disabled {
		return ui.ListItem{}, false
	}
	value, ok := item.Payload.(ui.ListItem)
	return value, ok
}

// SectionAtLocalY resolves a panel-local row to the section whose header it
// is, if any.
func (s *Screen) SectionAtLocalY(localY int) (string, bool) {
	if s == nil || s.list == nil {
		return "", false
	}
	index, header := s.list.hitAt(localY - s.listTopRow(s.Bounds()))
	if index < 0 || !header {
		return "", false
	}
	return s.list.sections[index].id, true
}

// SelectedItem returns the item under the keyboard cursor.
func (s *Screen) SelectedItem() (ui.ListItem, bool) {
	if s == nil || s.list == nil || s.list.onHeader {
		return ui.ListItem{}, false
	}
	item, ok := s.list.active().list.Selected()
	if !ok {
		return ui.ListItem{}, false
	}
	value, ok := item.Payload.(ui.ListItem)
	return value, ok
}

// Handle catches pointer events that miss every child. Wheel anywhere in the
// pane scrolls the list; scrollbar hit slop and capture stay Host-owned.
func (s *Screen) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if s.back != nil && evt.IsKey() && evt.Key.Code == tea.KeyEsc && evt.Key.Mod == 0 {
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: ActionBack}}
	}
	r := s.Bounds()
	listY := s.listTopRow(r)
	if s.list.rowActions && evt.IsKey() && evt.Key.Code == tea.KeyEsc && evt.Key.Mod == 0 {
		for _, sec := range s.list.sections {
			if sec.list.Marks().Count() > 0 {
				return s.ClearMarks()
			}
		}
	}
	if evt.Kind == ui.EventMouseClick {
		head, _ := s.selectionRow(s.list.Bounds().W, listY)
		if !head.Empty() {
			if result := s.list.inner.SelectionHeader().Handle(ctx, evt, head); result.Handled {
				return result
			}
		}
	}
	switch evt.Kind {
	case ui.EventMouseWheel:
		if s.list == nil {
			return ui.EventResult{}
		}
		child := ctx
		child.LocalY = ctx.LocalY - listY
		return s.list.Handle(child, evt)
	case ui.EventMouseClick:
		if evt.MouseClick.Button == tea.MouseLeft {
			return ui.EventResult{Handled: true}
		}
	}
	return ui.EventResult{}
}

// HandleAction returns the keyboard from a section body to the list.
func (s *Screen) HandleAction(_ ui.EventContext, action ui.Action) ui.EventResult {
	leave, ok := action.Payload.(LeaveBody)
	if action.ID != ActionLeaveBody || !ok || s.list == nil || !s.list.leaveBody(leave) {
		return ui.EventResult{}
	}
	return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint | ui.InvalidateFocus, Action: &ui.Action{ID: "ui.focus", Payload: s.list.ID()}}
}

// FocusSectionHeader puts the keyboard cursor on the header of section id.
// The caller moves keyboard focus to the list.
func (s *Screen) FocusSectionHeader(id string) bool {
	for index, sec := range s.list.sections {
		if sec.id == id && sec.titled() {
			s.list.pointerHeader = false
			s.list.cursor, s.list.onHeader = index, true
			return true
		}
	}
	return false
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
	for _, sec := range s.list.sections {
		sec.list.SetRowActions(action)
	}
}

// ActionRows resolves the exact source section, never another accordion.
func (s *Screen) ActionRows(id string) ([]ui.ListItem, []ui.ContextMenuItem) {
	for _, sec := range s.list.sections {
		rows := sec.list.ActionRows(id)
		if len(rows) == 0 {
			continue
		}
		items := make([]ui.ListItem, 0, len(rows))
		for _, row := range rows {
			items = append(items, row.Payload.(ui.ListItem))
		}
		return items, sec.list.SelectionItems(id)
	}
	return nil, nil
}
