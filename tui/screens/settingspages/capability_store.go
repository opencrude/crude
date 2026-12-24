package settingspages

import (
	"crude/text/textsearch"
	"slices"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
	captypes "crude/types/capability"
)

func (catalog *capabilityCatalog) selectedStoreEntry() (captypes.Entry, bool) {
	item, ok := catalog.store.Selected()
	if !ok {
		return captypes.Entry{}, false
	}
	entry, ok := item.Payload.(captypes.Entry)
	return entry, ok
}

func (catalog *capabilityCatalog) filteredStoreEntries(entries []captypes.Entry, state capabilityListState) ([]captypes.Entry, capabilityListState) {
	catalog.storeSources = catalog.enabledStoreSources()
	catalog.storeTypes = uniqueStoreValues(entries, catalog.storeEntryType)
	if state.show == "" {
		state.show = "all"
	}
	if state.sort == "" {
		state.sort = "relevance"
	}
	if state.source != "" && !slicesContain(catalog.storeSources, state.source) {
		state.source = ""
	}
	if state.entryType != "" && !slicesContain(catalog.storeTypes, state.entryType) {
		state.entryType = ""
	}
	query := strings.TrimSpace(state.query)
	match := textsearch.CompileFilter(query)
	filtered := make([]captypes.Entry, 0, len(entries))
	for _, entry := range entries {
		// A registry owns relevance for its exact query (including fuzzy matches).
		// Locally filter installed rows and old results, not the accepted search.
		remoteMatch := !entry.Installed && catalog.discoveryCurrent(state)
		if !remoteMatch && !match.MatchRow(
			entry.Name, entry.ID, entry.Source, entry.Publisher, entry.Description,
			entry.State, entry.Reason, entry.Transport, entry.PackageType,
			entry.Repository, entry.Website,
		) {
			continue
		}
		if state.source != "" && entry.Source != state.source {
			continue
		}
		if state.entryType != "" && catalog.storeEntryType(entry) != state.entryType {
			continue
		}
		if !storeShowMatches(state.show, entry) {
			continue
		}
		filtered = append(filtered, entry)
	}
	switch state.sort {
	case "popular":
		sort.SliceStable(filtered, func(first, second int) bool {
			if filtered[first].Popularity == filtered[second].Popularity {
				return strings.ToLower(filtered[first].Name) < strings.ToLower(filtered[second].Name)
			}
			return filtered[first].Popularity > filtered[second].Popularity
		})
	case "name":
		sort.SliceStable(filtered, func(first, second int) bool {
			return strings.ToLower(filtered[first].Name) < strings.ToLower(filtered[second].Name)
		})
	}
	return filtered, state
}

func uniqueStoreValues(entries []captypes.Entry, value func(captypes.Entry) string) []string {
	seen := make(map[string]struct{})
	var values []string
	for _, entry := range entries {
		current := value(entry)
		if current == "" {
			continue
		}
		if _, exists := seen[current]; exists {
			continue
		}
		seen[current] = struct{}{}
		values = append(values, current)
	}
	sort.Slice(values, func(first, second int) bool {
		return strings.ToLower(values[first]) < strings.ToLower(values[second])
	})
	return values
}

func slicesContain(values []string, wanted string) bool {
	return slices.Contains(values, wanted)
}

func storeShowMatches(show string, entry captypes.Entry) bool {
	return show != "installed" || entry.Installed
}

func (catalog *capabilityCatalog) storeEntryType(entry captypes.Entry) string {
	switch catalog.kind {
	case captypes.KindMCP:
		if entry.PackageType != "" || entry.Transport == "local package" || entry.Transport == "stdio" {
			return "package"
		}
		if entry.Transport == "remote" || entry.Transport == "http" || entry.Transport == captypes.TransportSSE {
			return "remote"
		}
		if entry.Transport == captypes.TransportBuiltin {
			return "built-in"
		}
		return "custom"
	case captypes.KindSkill:
		if entry.Source == captypes.SkillsDirectorySourceID || entry.Repository != "" && !entry.Installed {
			return "community"
		}
		if entry.Managed {
			return "managed"
		}
		return "local"
	default:
		return mapDefault(entry.Transport, "custom")
	}
}

func (catalog *capabilityCatalog) syncStoreFilters(_ []captypes.Entry, state capabilityListState) {
	button := func(label, action string, variant ui.ButtonVariant) ui.ActionBarButton {
		return ui.ActionBarButton{
			ID: ui.NewID(catalog.storeFilters.ID(), action), Label: label,
			Action: "settings.capability." + action, Variant: variant, Enabled: true,
		}
	}
	sources := "All sources"
	if state.source != "" {
		sources = catalog.sourceFilterLabel(state.source)
	}
	switch catalog.kind {
	case captypes.KindSkill:
		catalog.filter.SetPlaceholder("Search skills")
	case captypes.KindMCP:
		catalog.filter.SetPlaceholder("Search MCP servers")
	default:
		catalog.filter.SetPlaceholder("Search sources")
	}
	chevron := ui.DropdownChevron(catalog.tokens)
	buttons := []ui.ActionBarButton{
		button(sources+" "+chevron, "filter-source", ui.VariantGhost),
		button(storeFilterLabel(state.sort)+" "+chevron, "filter-sort", ui.VariantGhost),
	}
	if catalog.kind == "source" {
		types := "All types"
		if state.entryType != "" {
			types = storeFilterLabel(state.entryType)
		}
		buttons = []ui.ActionBarButton{button(types+" "+chevron, "filter-type", ui.VariantGhost)}
	}
	catalog.storeFilters.SetButtons(buttons...)
	catalog.installed.SetChecked(state.show == "installed")
}

func storeFilterLabel(value string) string {
	switch value {
	case "", "all":
		return "All"
	case "setup":
		return "Needs setup"
	case "installed":
		return "Installed"
	case "ready":
		return "Ready"
	case "name":
		return "Name A–Z"
	case "popular":
		return "Most installed"
	case "relevance":
		return "Most relevant"
	default:
		if len(value) == 1 {
			return strings.ToUpper(value)
		}
		return strings.ToUpper(value[:1]) + value[1:]
	}
}

func (catalog *capabilityCatalog) sourceFilterLabel(sourceID string) string {
	if sourceID == "" {
		return "All"
	}
	if source, exists := catalog.owner.model.capabilities.Sources[sourceID]; exists && source.Name != "" {
		return rendering.TruncateVisual(source.Name, 18, "…")
	}
	return rendering.TruncateVisual(sourceID, 18, "…")
}

func (catalog *capabilityCatalog) layoutStore(ctx ui.LayoutContext, rect ui.Rect) {
	catalog.storeScroll.SetPointerTargetSize(ui.ScrollbarWidth)
	barWidth, stroke := 0, 0
	if catalog.storeScroll.NeededForViewport(rect.H) {
		barWidth = min(ui.ScrollbarWidth+1, rect.W)
		stroke = min(ui.ScrollbarWidth, barWidth)
	}
	catalog.store.Layout(ctx, ui.Rect{X: rect.X, Y: rect.Y, W: max(0, rect.W-barWidth), H: rect.H})
	catalog.storeScroll.Layout(ctx, ui.Rect{X: rect.X + rect.W - stroke, Y: rect.Y, W: stroke, H: rect.H})
}

func (catalog *capabilityCatalog) paintStoreRow(buffer *surface.CellBuffer, x, y, width int, item ui.VirtItem, localRow int, state ui.ControlState, ctx ui.PaintContext, tokens *ui.TokenSet) {
	entry, ok := item.Payload.(captypes.Entry)
	if !ok || width <= 1 {
		return
	}
	if localRow == item.Height-1 {
		return // The quiet gap belongs to the collection, not the card highlight.
	}
	if catalog.owner.finger {
		catalog.paintPhoneCard(buffer, x, y, width, entry, localRow, tokens)
		return
	}
	// Cards stay readable in every state: selection is a quiet surface with
	// an accent edge and accent title, never a solid accent slab that would
	// swallow the card's own Install button.
	active := state == ui.StateFocused || state == ui.StateSelected
	fg, bg := tokens.Color(ui.ColorFg), tokens.Color(pageSurface)
	switch {
	case active:
		bg = tokens.Color(ui.ColorSelection)
	case state == ui.StateHovered:
		bg = tokens.Color(ui.ColorHover)
	}
	ui.FillRect(buffer, 0, 0, ui.Rect{X: x, Y: y, W: width, H: 1}, cell.BlankCell(bg))
	if active {
		edge := tokens.Color(ui.ColorAccent)
		if state != ui.StateFocused {
			edge = tokens.Color(ui.ColorMuted)
		}
		buffer.WriteString(x, y, tokens.Glyphs().FocusEdge, edge, bg, 0)
	}
	left := x + storeCardText
	available := max(0, width-storeCardEdge)
	if localRow > 0 {
		catalog.paintCardLine(buffer, left, y, available, entry, localRow-1, bg, tokens)
		return
	}
	// The check boxes come with a selection. Before that the icon says what
	// the row is.
	marked := catalog.store.marks.Has(entry.ID)
	switch icon := catalog.kindIcon().ForFont(tokens.NerdFont()); {
	case catalog.store.marks.Count() > 0:
		role := ui.ColorMuted
		if marked {
			role = ui.ColorAccent
		}
		ui.RowCheckbox{X: 1, W: ui.CheckboxWidth, H: 1, Checked: marked}.Paint(buffer, x, y, tokens, bg, role, ui.StateDefault)
	default:
		buffer.WriteString(x+2, y, icon, tokens.Color(ui.ColorMuted), bg, 0)
	}
	button := catalog.storeButton(entry, width)
	view := catalog.store
	hovered := false
	if ctx.Hovered && view.pointerKnown && button.Contains(view.pointerX, 0) {
		_, hoveredItem, row, ok := view.rowAt(view.pointerY)
		hovered = ok && row == 0 && hoveredItem.ID == item.ID
	}
	button.Paint(buffer, x, y, tokens, bg, ui.ResolveControlState(button.Disabled, ctx.Focused && active && view.actionFocus, false, false, hovered))
	buffer.WriteString(left, y, rendering.TruncateVisual(entry.Name, max(0, available-button.W-2), "…"), fg, bg, cell.AttrBold)
}

const (
	storeCardText = 5 // from the edge of a card to its text: the edge, the icon or check box, a space
	storeCardEdge = storeCardText + 1
)

func (catalog *capabilityCatalog) kindIcon() ui.ActionIcon {
	switch catalog.kind {
	case captypes.KindSkill:
		return ui.ActionIcon{Text: "*", Nerd: pageIcons[PageSkills]}
	case captypes.KindMCP:
		return ui.ActionIcon{Text: "*", Nerd: pageIcons[PageMCP]}
	}
	return ui.ActionIcon{Text: "*", Nerd: pageIcons[PageSources]}
}

// paintCardLine paints one line under a card's name. The first one starts with
// the state, in the color of that state.
func (catalog *capabilityCatalog) paintCardLine(buffer *surface.CellBuffer, x, y, width int, entry captypes.Entry, line int, bg cell.Color, tokens *ui.TokenSet) {
	lines := catalog.cardLines(entry, width)
	if line >= len(lines) {
		return
	}
	muted := tokens.Color(ui.ColorMuted)
	buffer.WriteString(x, y, rendering.TruncateVisual(lines[line], width, "…"), muted, bg, 0)
	standing := captypes.StandingOf(entry)
	if line > 0 || standing.Word == "" || catalog.kind == "source" {
		return
	}
	role := ui.ColorMuted
	switch {
	case standing.Attention:
		role = ui.ColorWarning
	case standing.Failed:
		role = ui.ColorError
	case standing.Live:
		role = ui.ColorSuccess
	}
	buffer.WriteString(x, y, rendering.TruncateVisual(standing.Word, width, "…"), tokens.Color(role), bg, 0)
}

// capabilityStoreView retains VirtualList's selection/scroll authority while
// composing native row actions. Only the owning card can install its identity.
type capabilityStoreView struct {
	marks ui.RowMarks
	*ui.VirtualList
	owner              *capabilityCatalog
	actionFocus        bool
	pointerX, pointerY int
	pointerKnown       bool
}

// capabilitySearchInput is the store's query field. Typing arms a live
// search: after a short quiet period the catalog queries enabled sources,
// so results follow the query without an explicit Search command.
type capabilitySearchInput struct {
	*ui.FilterField
	owner *capabilityCatalog
}

// capabilityLiveSearchDelay is the typing pause before a live search starts.
const capabilityLiveSearchDelay = 350 * time.Millisecond

func (input *capabilitySearchInput) Handle(ctx ui.EventContext, event ui.Event) ui.EventResult {
	result := input.FilterField.Handle(ctx, event)
	return input.owner.withLiveSearch(result)
}

// liveSearchable reports whether the current store view queries sources as
// the user types: Skills and MCP browsing a non-empty query, not limited to
// installed items.
func (catalog *capabilityCatalog) liveSearchable() bool {
	if catalog.kind == "source" || catalog.detail || catalog.edit != "" {
		return false
	}
	state := catalog.views[catalog.viewKey()]
	return state.show != "installed" && strings.TrimSpace(state.query) != "" && !catalog.discoveryCurrent(state)
}

// withLiveSearch attaches the debounced search tick to an event result when
// the query (or a filter that scopes it) changed.
func (catalog *capabilityCatalog) withLiveSearch(result ui.EventResult) ui.EventResult {
	if !catalog.searchArmed {
		return result
	}
	catalog.searchArmed = false
	if !catalog.liveSearchable() {
		return result
	}
	catalog.searchGeneration++
	generation, target := catalog.searchGeneration, catalog.owner.model
	tick := tea.Tick(capabilityLiveSearchDelay, func(time.Time) tea.Msg {
		return CapabilitySearchTickMsg{Target: target, Generation: generation}
	})
	result.Handled = true
	result.Cmd = tea.Batch(result.Cmd, tick)
	return result
}

// CapabilitySearchTick starts the live search when its quiet period still
// names the newest query.
func (s *WorkspaceSettingsSurface) CapabilitySearchTick(msg CapabilitySearchTickMsg) tea.Cmd {
	catalog := s.capCatalog
	if s.model == nil || msg.Target != s.model || msg.Generation != catalog.searchGeneration || !s.capabilitiesOpen() || !catalog.liveSearchable() {
		return nil
	}
	return catalog.searchStore().Cmd
}

// searching reports a live store search in flight.
func (catalog *capabilityCatalog) searching() bool {
	pending := catalog.owner.model.capabilityPending
	return pending != nil && pending.Operation == "discover" && pending.Kind == catalog.kind
}

type capabilityInstalledFilter struct {
	*ui.ToggleButton
	owner *capabilityCatalog
}

func (filter *capabilityInstalledFilter) Handle(ctx ui.EventContext, event ui.Event) ui.EventResult {
	if event.IsKey() && event.Key.Code == tea.KeyTab {
		target := filter.owner.storeFilters.ID()
		if event.Key.Mod.Contains(tea.ModShift) {
			target = filter.owner.filter.ID()
		}
		filter.owner.owner.focusID(target)
		return filter.owner.changed()
	}
	return filter.ToggleButton.Handle(ctx, event)
}

func (view *capabilityStoreView) Handle(ctx ui.EventContext, event ui.Event) ui.EventResult {
	if event.IsKey() {
		if item, ok := view.Selected(); ok {
			switch {
			case event.Key.Code == tea.KeyF10 && event.Key.Mod == tea.ModShift || event.Key.Code == tea.KeyEnter && view.marks.Has(item.ID):
				return view.owner.owner.requestRowMenu(item.ID)
			case event.Key.Code == tea.KeyEsc && view.marks.Count() > 0:
				view.marks.Clear()
				return view.owner.changed()
			case event.Key.Code == tea.KeySpace:
				view.marks.Toggle(item.ID)
				return view.owner.changed()
			case event.Key.Code == 'a' && event.Key.Mod == tea.ModCtrl:
				view.marks.SelectAll(len(view.Items()), view.rowID)
				return view.owner.changed()
			}
		}
		switch event.Key.Code {
		case tea.KeyRight:
			view.actionFocus = true
			return view.owner.changed()
		case tea.KeyLeft:
			view.actionFocus = false
			return view.owner.changed()
		case tea.KeyEnter:
			if view.actionFocus {
				if entry, ok := view.owner.selectedStoreEntry(); ok {
					return view.activateEntry(entry)
				}
			}
		case tea.KeyTab:
			if event.Key.Mod.Contains(tea.ModShift) {
				view.owner.owner.focusID(view.owner.storeFilters.ID())
			} else if !view.actionFocus {
				view.actionFocus = true
				return view.owner.changed()
			} else {
				view.actionFocus = false
				next := view.owner.bar.ID()
				if !view.owner.ideas.Bounds().Empty() {
					next = view.owner.ideas.ID()
				}
				view.owner.owner.focusID(next)
			}
			return view.owner.changed()
		}
	}
	if event.Kind == ui.EventMouseClick && event.MouseClick.Button == tea.MouseLeft {
		index, item, localRow, ok := view.rowAt(ctx.LocalY)
		if !ok {
			return ui.EventResult{}
		}
		if localRow == item.Height-1 {
			return ui.EventResult{Handled: true}
		}
		finger := view.owner.owner.finger
		// While there is a selection, its check boxes, or a tap anywhere on a
		// phone's card, add to it or remove from it.
		hit := view.marks.Count() > 0 && (finger || localRow == 0 && ctx.LocalX < storeCardText)
		if event.MouseClick.Mod.Contains(tea.ModShift) {
			view.marks.Extend(len(view.Items()), view.SelectedIndex(), index, view.rowID)
			view.SelectIndex(index)
			return view.owner.changed()
		}
		view.SelectIndex(index)
		if hit || event.MouseClick.Mod.Contains(tea.ModCtrl) {
			view.marks.Toggle(item.ID)
			return view.owner.changed()
		}
		// A plain click keeps checked rows; only Esc, Clear selection or
		// rows leaving the list release them.
		entry, ok := item.Payload.(captypes.Entry)
		if !ok {
			return ui.EventResult{}
		}
		buttonRows := 1
		if finger {
			buttonRows = ui.PhoneTargetRows // the pill alone is too small for a finger
		}
		if button := view.owner.storeButton(entry, view.Bounds().W); localRow < buttonRows && button.Contains(ctx.LocalX, 0) {
			view.actionFocus = true
			return view.activateEntry(entry)
		}
		view.actionFocus = false
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: "settings.capability.inspect", Payload: item}, Invalidate: ui.InvalidatePaint | ui.InvalidateFocus}
	}
	before := view.SelectedIndex()
	result := view.VirtualList.Handle(ctx, event)
	if event.IsKey() && event.Key.Mod.Contains(tea.ModShift) && before != view.SelectedIndex() {
		view.marks.Extend(len(view.Items()), before, view.SelectedIndex(), view.rowID)
	}
	if event.Kind == ui.EventMouseMotion || event.Kind == ui.EventMouseWheel {
		if !view.pointerKnown || view.pointerX != ctx.LocalX || view.pointerY != ctx.LocalY {
			view.pointerKnown, view.pointerX, view.pointerY = true, ctx.LocalX, ctx.LocalY
			result.Invalidate |= ui.InvalidatePaint
		}
	}
	if event.IsKey() && result.Handled && event.Key.Code != tea.KeyEnter {
		view.EnsureSelectedVisible()
	}
	if result.Handled {
		view.owner.saveListState()
	}
	return result
}

func (view *capabilityStoreView) rowAt(y int) (int, ui.VirtItem, int, bool) {
	row := view.Scroll().Offset() + y
	index := view.ItemIndexAtRow(row)
	if y < 0 || y >= view.Scroll().Viewport() || index < 0 {
		return 0, ui.VirtItem{}, 0, false
	}
	return index, view.Items()[index], row - view.ItemStartRow(index), true
}

func (view *capabilityStoreView) activateEntry(entry captypes.Entry) ui.EventResult {
	button := view.owner.storeButton(entry, view.Bounds().W)
	result := ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
	if !button.Disabled {
		view.owner.id = entry.ID
		result.Action = &ui.Action{ID: button.Action}
	}
	return result
}

func (catalog *capabilityCatalog) storeButton(entry captypes.Entry, width int) ui.RowButton {
	action, label := "settings.capability.inspect", "Install"
	variant, disabled := ui.VariantSecondary, false
	switch {
	case entry.State == "unsupported":
		label = "Details"
	case catalog.kind == "source":
		label = "Edit"
	case entry.Installed:
		label = "Manage"
	default:
		action, variant = "settings.capability.install", ui.VariantPrimary
		disabled = catalog.owner.model.capabilityPending != nil
	}
	if catalog.owner.finger {
		if action == "settings.capability.inspect" {
			return ui.RowButton{} // a tap on the card does this
		}
		w := min(width, rendering.VisibleWidth(label)+2*ui.PhoneMargin)
		return ui.RowButton{X: width - w, W: w, H: 1, Label: label, Action: action, Variant: variant, Disabled: disabled, Touch: true}
	}
	w := min(max(0, width-2), ui.ButtonWidth(label))
	return ui.RowButton{X: max(0, width-1-w), W: w, H: 1, Label: label, Action: action, Variant: variant, Disabled: disabled}
}

func (catalog *capabilityCatalog) enabledStoreSources() []string {
	var ids []string
	for id, source := range catalog.owner.model.capabilities.Sources {
		if source.Disabled || catalog.kind == captypes.KindMCP && source.Kind != "registry" || catalog.kind == captypes.KindSkill && source.Kind == "registry" {
			continue
		}
		ids = append(ids, id)
	}
	sort.Slice(ids, func(a, b int) bool { return catalog.sourceFilterLabel(ids[a]) < catalog.sourceFilterLabel(ids[b]) })
	return ids
}

func (catalog *capabilityCatalog) discoveryCurrent(state capabilityListState) bool {
	search, ok := catalog.owner.model.capabilityDiscoveryQuery[catalog.kind]
	return ok && strings.EqualFold(strings.TrimSpace(search.Query), strings.TrimSpace(state.query)) &&
		(search.Arguments["source_id"] == "" || search.Arguments["source_id"] == state.source)
}

func (catalog *capabilityCatalog) mergeStoreDiscovery(installed []captypes.Entry, state capabilityListState) []captypes.Entry {
	positions := make(map[string]int, len(installed))
	for index, entry := range installed {
		positions[entry.ID] = index
	}
	if !catalog.discoveryCurrent(state) {
		return installed
	}
	for _, entry := range catalog.owner.model.capabilityDiscovery[catalog.kind] {
		if index, exists := positions[entry.ID]; exists {
			if installed[index].Description == "" {
				installed[index].Description = entry.Description
			}
			installed[index].Popularity = entry.Popularity
			continue
		}
		positions[entry.ID] = len(installed)
		installed = append(installed, entry)
	}
	return installed
}

func (catalog *capabilityCatalog) searchStore() ui.EventResult {
	state := catalog.views[catalog.viewKey()]
	if catalog.kind == "source" || state.show == "installed" {
		catalog.owner.focusID(catalog.store.ID())
		return catalog.changed()
	}
	if strings.TrimSpace(catalog.filter.Value()) == "" {
		return catalog.changed()
	}
	catalog.saveListState()
	return catalog.submit(captypes.Action{Operation: "discover", Kind: catalog.kind, Query: catalog.filter.Value(), Arguments: map[string]string{"source_id": state.source}})
}

// ListMenuMsg asks the shell for a menu of choices for the list of a page,
// beside the control that they belong to. A phone shows them as a sheet.
// HandleAction runs the choice.
type ListMenuMsg struct {
	Page    *WorkspaceSettingsSurface
	Control ui.ComponentID
	At      ui.Rect // the part of Control that opened the menu
	Title   string
	Choices []ui.ActionBarButton
}

const chooseAction = "choose/"

func (catalog *capabilityCatalog) openStoreFilter(operation string) ui.EventResult {
	catalog.saveListState()
	state := catalog.views[catalog.viewKey()]
	msg := ListMenuMsg{Page: catalog.owner, Control: catalog.storeFilters.ID()}
	msg.At, _ = catalog.storeFilters.ButtonBounds("settings.capability." + operation)
	selected := ""
	add := func(label, value string) {
		msg.Choices = append(msg.Choices, ui.ActionBarButton{Label: label, Action: "settings.capability." + chooseAction + operation + "/" + value, Enabled: true, On: value == selected})
	}
	switch operation {
	case "filter-source":
		msg.Title, selected = "Source", state.source
		add("All sources", "")
		for _, id := range catalog.enabledStoreSources() {
			add(mapDefault(catalog.owner.model.capabilities.Sources[id].Name, id), id)
		}
	case "filter-sort":
		msg.Title, selected = "Sort by", mapDefault(state.sort, "relevance")
		for _, id := range []string{"relevance", "popular", "name"} {
			add(storeFilterLabel(id), id)
		}
	case "filter-type":
		msg.Title, selected = "Type", state.entryType
		add("All types", "")
		for _, id := range catalog.storeTypes {
			add(storeFilterLabel(id), id)
		}
	}
	return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return msg }}
}

func (catalog *capabilityCatalog) chooseStoreFilter(choice string) ui.EventResult {
	filter, value, _ := strings.Cut(choice, "/")
	state := catalog.views[catalog.viewKey()]
	switch filter {
	case "filter-source":
		state.source = value
	case "filter-sort":
		state.sort = value
	case "filter-type":
		state.entryType = value
	}
	state.selected, state.offset = "", 0
	catalog.views[catalog.viewKey()] = state
	catalog.syncRows()
	if !catalog.owner.finger {
		catalog.owner.focusID(catalog.storeFilters.ID())
	}
	catalog.searchArmed = true
	return catalog.withLiveSearch(catalog.changed())
}

func (catalog *capabilityCatalog) layoutStoreBrowse(ctx ui.LayoutContext, top, height int) {
	width := catalog.Bounds().W
	catalog.measureCards(width - storeCardEdge)
	catalog.syncStoreFilters(nil, catalog.views[catalog.viewKey()])
	// One toolbar: query first, then the filters that scope it. Wide panes
	// keep everything on the search row; narrow panes wrap the filters below.
	installedW := 0
	if catalog.kind != "source" {
		installedW = catalog.installed.Measure(ctx, ui.Loose(width, 1)).W
	}
	filtersW := catalog.storeFilters.Measure(ctx, ui.Loose(1024, 1)).W
	controlsW := filtersW + mapStateInt(installedW > 0, installedW+2, 0)
	row := top
	if width-controlsW-2 >= 28 {
		searchW := width - controlsW - 2
		catalog.filter.Layout(ctx, ui.Rect{Y: row, W: searchW, H: min(1, height)})
		x := searchW + 2
		catalog.installed.Layout(ctx, ui.Rect{X: x, Y: row, W: installedW, H: min(1, height)})
		x += mapStateInt(installedW > 0, installedW+2, 0)
		catalog.storeFilters.Layout(ctx, ui.Rect{X: x, Y: row, W: max(0, width-x), H: min(1, height)})
		row++
	} else {
		catalog.filter.Layout(ctx, ui.Rect{Y: row, W: width, H: min(1, height)})
		row++
		catalog.installed.Layout(ctx, ui.Rect{Y: row, W: min(width, installedW), H: min(1, max(0, height-1))})
		x := mapStateInt(installedW > 0, installedW+2, 0)
		if filtersW > width-x {
			catalog.storeFilters.SetButtons(
				ui.ActionBarButton{Label: "Source", Action: "settings.capability.filter-source", Variant: ui.VariantGhost, Enabled: true},
				ui.ActionBarButton{Label: "Sort", Action: "settings.capability.filter-sort", Variant: ui.VariantGhost, Enabled: true})
		}
		catalog.storeFilters.Layout(ctx, ui.Rect{X: x, Y: row, W: max(0, width-x), H: min(1, max(0, height-1))})
		row++
	}
	// The rule separates the toolbar from results and carries search motion.
	catalog.searchRule.SetActive(catalog.searching())
	catalog.searchRule.Layout(ctx, ui.Rect{Y: row, W: width, H: 1})
	row++
	// One breathing row follows the rule. The catalog sets the bottom edge.
	catalog.layoutStore(ctx, ui.Rect{Y: row + 1, W: width, H: max(0, top+height-row-1)})
}

func mapStateInt(condition bool, first, second int) int {
	if condition {
		return first
	}
	return second
}

func (catalog *capabilityCatalog) paintStoreEmpty(buffer *surface.CellBuffer, x, y int) {
	if len(catalog.store.Items()) > 0 || catalog.store.Bounds().Empty() {
		return
	}
	bounds := catalog.store.Bounds()
	state := catalog.views[catalog.viewKey()]
	title, body := "No skills yet", "A skill teaches agents a task. Search for one, or make your own."
	if catalog.kind == captypes.KindMCP {
		title, body = "No servers yet", "A server gives agents tools, such as a browser or a database. Search for one, or connect your own."
	}
	switch {
	case catalog.kind == "source":
		title, body = "No matching sources", "Clear the search, or add a source."
	case catalog.searching():
		title, body = "Searching…", ""
	case state.show == "installed":
		title, body = "Nothing installed matches", "Clear the search, or turn off Installed only."
	case catalog.discoveryCurrent(state):
		title, body = "No matches", "Try another word, or add a source with more."
	}
	catalog.owner.paintEmptyState(buffer, x+bounds.X, y+bounds.Y, bounds.W, bounds.H, title, body, catalog.tokens.Color(pageSurface))
}

func (catalog *capabilityCatalog) sourceCoverage(kind string) string {
	switch kind {
	case "repository":
		return "Skills from a Git repository"
	case "skill-registry":
		return "Skills that people share"
	case "registry":
		return "MCP servers that people share"
	case "local":
		return "Skills in folders on this computer"
	default:
		return kind
	}
}

// storeIdeas are searches to start with. They are words for a search and
// nothing else: a source decides what they find.
func (catalog *capabilityCatalog) storeIdeas() []string {
	switch catalog.kind {
	case captypes.KindSkill:
		return []string{"code review", "testing", "security", "documentation", "design", "release"}
	case captypes.KindMCP:
		return []string{"browser", "database", "github", "files", "calendar", "design"}
	}
	return nil
}

// ideasLead is the space for the word before the ideas.
const ideasLead = len("Try  ")

// layoutIdeas offers the searches that fit in r, while there is no query.
func (catalog *capabilityCatalog) layoutIdeas(ctx ui.LayoutContext, r ui.Rect) {
	if catalog.detail || catalog.edit != "" || strings.TrimSpace(catalog.filter.Value()) != "" || catalog.views[catalog.viewKey()].show == "installed" {
		return
	}
	var buttons []ui.ActionBarButton
	used := ideasLead
	for _, idea := range catalog.storeIdeas() {
		w := ui.ButtonWidth(idea) + 2
		if used+w > r.W {
			break
		}
		used += w
		buttons = append(buttons, ui.ActionBarButton{ID: ui.NewID(catalog.ideas.ID(), idea), Label: idea, Action: "settings.capability.idea/" + idea, Variant: ui.VariantSecondary, Enabled: true})
	}
	if len(buttons) == 0 {
		return
	}
	catalog.ideas.SetButtons(buttons...)
	catalog.ideas.Layout(ctx, ui.Rect{X: r.X + ideasLead, Y: r.Y, W: r.W - ideasLead, H: r.H})
}

func (catalog *capabilityCatalog) moveBrowseFocus(backward bool) {
	if catalog.detail || catalog.edit != "" {
		catalog.owner.FocusActions()
		return
	}
	if backward {
		catalog.owner.focusBeforeContent()
	} else {
		catalog.owner.focusID(catalog.installed.ID())
		if catalog.kind == "source" {
			catalog.owner.focusID(catalog.storeFilters.ID())
		}
	}
}

// storeEntryMeta is the line of facts under a card's name: its state first,
// then where it comes from and how it runs.
func (catalog *capabilityCatalog) storeEntryMeta(entry captypes.Entry) string {
	var parts []string
	add := func(text string) {
		if text != "" && !slices.Contains(parts, text) {
			parts = append(parts, text)
		}
	}
	add(captypes.StandingOf(entry).Word)
	if entry.Popularity > 0 {
		add(formatStorePopularity(entry.Popularity))
	}
	if entry.Transport == captypes.TransportBuiltin {
		add("Built in")
	} else {
		add(mapDefault(entry.Publisher, catalog.sourceFilterLabel(entry.Source)))
	}
	if catalog.kind == captypes.KindMCP {
		switch catalog.storeEntryType(entry) {
		case "package":
			add("Runs on this computer")
		case "remote":
			add("Online")
		}
	}
	if entry.Origin == captypes.ScopeWorkspace {
		add("This workspace only")
	}
	return strings.Join(parts, " · ")
}

func formatStorePopularity(value int64) string {
	if value == 1 {
		return "1 install"
	}
	return rendering.FormatCount(int(value)) + " installs"
}
