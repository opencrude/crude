package settingspages

import (
	"slices"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/text/textsearch"
	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
	captypes "crude/types/capability"
)

// Browse shows what the sources offer. A search result needs its description
// to be chosen, so the store lists cards and not table rows.

// show makes one segment the page's collection. The search text stays, so a
// name that is not installed can be looked up in the sources at once.
func (c *capabilityCatalog) show(scope *scopeFilter) ui.EventResult {
	if c.inItem() || c.kind == kindSource {
		return c.changed()
	}
	c.saveListState()
	key := c.viewKey()
	state := c.views[key]
	state.show = mapState(scope == c.browse, showBrowse, showInstalled)
	state.selected, state.offset = "", 0
	c.views[key] = state
	c.setMessage("", ui.ColorMuted)
	c.syncRows()
	c.owner.focusID(scope.ID())
	c.searchArmed = true
	return c.withLiveSearch(c.changed())
}

// syncStore projects the results of the current search. Until the sources
// answer a changed search, the earlier results that match it stay visible.
func (c *capabilityCatalog) syncStore(state capabilityListState) {
	c.storeSources = c.enabledStoreSources()
	if state.source != "" && !slices.Contains(c.storeSources, state.source) {
		state.source = ""
		c.views[c.viewKey()] = state
	}
	entries := c.storeEntries(state)
	items := make([]ui.VirtItem, 0, len(entries))
	for _, entry := range entries {
		items = append(items, c.storeItem(entry))
	}
	offset := c.store.Scroll().Offset()
	c.store.SetItems(items)
	for i, item := range items {
		if item.ID == state.selected {
			c.store.SelectIndex(i)
			offset = state.offset
			break
		}
	}
	c.store.Scroll().ScrollTo(offset)
	c.syncStoreFilters(state)
}

func (c *capabilityCatalog) storeEntries(state capabilityListState) []captypes.Entry {
	query := strings.TrimSpace(state.query)
	if query == "" {
		return nil
	}
	installed := make(map[string]captypes.Entry)
	for _, entry := range c.installedEntries() {
		installed[entry.ID] = entry
	}
	// The sources own relevance for their exact search, including fuzzy matches.
	current, match := c.discoveryCurrent(state), textsearch.CompileFilter(query)
	var entries []captypes.Entry
	for _, entry := range c.model.capabilityDiscovery[c.kind] {
		if have, ok := installed[entry.ID]; ok {
			entry = withListing(have, entry)
		}
		if state.source != "" && entry.Source != state.source ||
			!current && !match.MatchRow(entry.Name, entry.ID, entry.Publisher, entry.Description) {
			continue
		}
		entries = append(entries, entry)
	}
	byName := func(i, j int) bool {
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	}
	switch state.sort {
	case "popular":
		sort.SliceStable(entries, func(i, j int) bool {
			if entries[i].Popularity != entries[j].Popularity {
				return entries[i].Popularity > entries[j].Popularity
			}
			return byName(i, j)
		})
	case "name":
		sort.SliceStable(entries, byName)
	}
	return entries
}

func (c *capabilityCatalog) syncStoreFilters(state capabilityListState) {
	chevron := ui.DropdownChevron(c.tokens)
	button := func(label, operation string) ui.ActionBarButton {
		b := capabilityButton(label+" "+chevron, operation)
		b.Variant = ui.VariantGhost
		return b
	}
	c.storeFilters.SetButtons(
		button(c.sourceFilterLabel(state.source), "filter-source"),
		button(storeSortLabel(state.sort), "filter-sort"))
}

func storeSortLabel(value string) string {
	switch value {
	case "name":
		return "Name A–Z"
	case "popular":
		return "Most installed"
	}
	return "Most relevant"
}

func (c *capabilityCatalog) sourceFilterLabel(id string) string {
	if id == "" {
		return "All sources"
	}
	return rendering.TruncateVisual(mapDefault(c.model.capabilities.Sources[id].Name, id), 24, "…")
}

func (c *capabilityCatalog) enabledStoreSources() []string {
	var ids []string
	for id, source := range c.model.capabilities.Sources {
		if !source.Disabled && (source.Kind == "registry") == (c.kind == captypes.KindMCP) {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(a, b int) bool { return c.sourceFilterLabel(ids[a]) < c.sourceFilterLabel(ids[b]) })
	return ids
}

// discoveryCurrent reports that the results answer this search.
func (c *capabilityCatalog) discoveryCurrent(state capabilityListState) bool {
	search, ok := c.model.capabilityDiscoveryQuery[c.kind]
	return ok && strings.EqualFold(strings.TrimSpace(search.Query), strings.TrimSpace(state.query)) &&
		(search.Arguments["source_id"] == "" || search.Arguments["source_id"] == state.source)
}

// layoutStore places the line above the results, with the filters at its end,
// and the results. Without a search it offers a few to start with.
func (c *capabilityCatalog) layoutStore(ctx ui.LayoutContext, r ui.Rect) {
	filtersW := min(r.W, c.storeFilters.Measure(ctx, ui.Loose(1024, 1)).W)
	c.place(ctx, c.storeFilters, ui.Rect{X: r.W - filtersW, Y: r.Y, W: filtersW, H: min(1, r.H)})
	list := ui.Rect{Y: r.Y + 2, W: r.W, H: max(0, r.H-2)}
	c.measureCards(ctx, r.W-ui.ScrollbarWidth-1)
	c.scrolled(ctx, c.store, c.storeScroll, list, 0, c.storeScroll.NeededForViewport(list.H))
	if strings.TrimSpace(c.filter.Value()) == "" {
		c.layoutIdeas(ctx, list)
	}
}

// emptyStore is what the store says while it has no results.
func (c *capabilityCatalog) emptyStore() ui.EmptyState {
	state := c.views[c.viewKey()]
	switch {
	case len(c.storeSources) == 0:
		return ui.EmptyState{Icon: c.kindIcon(), Title: "Every source is off", Hint: "Open Sources and turn one on to search it."}
	case strings.TrimSpace(state.query) == "":
		title := "Find a skill"
		if c.kind == captypes.KindMCP {
			title = "Find a server"
		}
		return ui.EmptyState{Icon: c.kindIcon(), Title: title, Hint: "Type what you need, or start with one of these.", Accent: true}
	case !c.discoveryCurrent(state):
		return ui.EmptyState{Icon: ui.NoMatches.Icon, Title: "Searching…"}
	}
	return ui.EmptyState{Icon: ui.NoMatches.Icon, Title: "No matches", Hint: "Try another word, or add a source with more."}
}

// storeIdeas are searches to start with. They are words for a search and
// nothing else: a source decides what they find.
func (c *capabilityCatalog) storeIdeas() []string {
	if c.kind == captypes.KindSkill {
		return []string{"code review", "testing", "security", "documentation", "design", "release"}
	}
	return []string{"browser", "database", "github", "files", "calendar", "design"}
}

// layoutIdeas centers the searches that fit below the empty state in r. A
// phone wraps them to more rows.
func (c *capabilityCatalog) layoutIdeas(ctx ui.LayoutContext, r ui.Rect) {
	if len(c.storeSources) == 0 {
		return
	}
	var buttons []ui.ActionBarButton
	used := 0
	for _, idea := range c.storeIdeas() {
		w := ui.ButtonWidth(idea) + c.tokens.ButtonGap()
		if used+w > r.W && !c.owner.finger {
			break
		}
		used += w
		button := capabilityButton(idea, "idea/"+idea)
		button.Variant = ui.VariantSecondary
		buttons = append(buttons, button)
	}
	c.ideas.SetButtons(buttons...)
	w, h := min(r.W, c.ideas.Measure(ctx, ui.Loose(r.W, 1)).W), 1
	if c.owner.finger {
		w, h = r.W, c.ideas.Measure(ctx, ui.Loose(r.W, r.H)).H
	}
	empty := c.emptyStore()
	rows := empty.Rows(r.W, c.owner.finger)
	y := empty.Top(r.H, rows+1+h) + rows + 1
	if w == 0 || y+h > r.H {
		return
	}
	c.place(ctx, c.ideas, ui.Rect{X: r.X + (r.W-w)/2, Y: r.Y + y, W: w, H: h})
}

// paintStoreHeader paints the line above the results, or why there are none.
func (c *capabilityCatalog) paintStoreHeader(buf *surface.CellBuffer, x, y int, bg cell.Color) {
	list := c.store.Bounds()
	if list.Empty() {
		return
	}
	if len(c.store.Items()) == 0 {
		empty := c.emptyStore()
		rect := ui.Rect{X: list.X, Y: list.Y, W: list.W, H: list.H}
		if ideas := c.ideas.Bounds(); !ideas.Empty() {
			rows := empty.Rows(list.W, c.owner.finger)
			rect.Y, rect.H = ideas.Y-1-rows, rows
		}
		empty.Paint(buf, x, y, rect, c.tokens, bg, c.owner.finger)
		return
	}
	if filters := c.storeFilters.Bounds(); !filters.Empty() && c.discoveryCurrent(c.views[c.viewKey()]) {
		text := countLabel("1 result", "%d results", len(c.store.Items()))
		buf.WriteString(x, y+filters.Y, rendering.TruncateVisual(text, max(0, filters.X-1), "…"), c.tokens.Color(ui.ColorMuted), bg, 0)
	}
}

const (
	storeCardText = 5 // from the edge of a card to its text: the edge, the icon and a space
	storeCardEdge = storeCardText + 1
)

func (c *capabilityCatalog) paintStoreRow(buf *surface.CellBuffer, x, y, width int, item ui.VirtItem, localRow int, state ui.ControlState, ctx ui.PaintContext, tokens *ui.TokenSet) {
	card, ok := item.Payload.(storeCard)
	if !ok || width <= 1 || localRow == item.Height-1 {
		return // the gap belongs to the collection, not to a card
	}
	if c.owner.finger {
		c.paintPhoneCard(buf, x, y, width, card, localRow, tokens)
		return
	}
	// Selection is a quiet surface with an accent edge, never a solid slab
	// that would swallow the card's own Install button.
	active := state == ui.StateFocused || state == ui.StateSelected
	fg, bg := tokens.Color(ui.ColorFg), tokens.Color(pageSurface)
	switch {
	case active:
		bg = tokens.Color(ui.ColorSelection)
	case state == ui.StateHovered:
		bg = tokens.Color(ui.ColorHover)
	}
	ui.FillRect(buf, 0, 0, ui.Rect{X: x, Y: y, W: width, H: 1}, cell.BlankCell(bg))
	if active {
		edge := mapInk(state == ui.StateFocused, ui.ColorAccent, ui.ColorMuted)
		buf.WriteString(x, y, tokens.Glyphs().FocusEdge, tokens.Color(edge), bg, 0)
	}
	left, room := x+storeCardText, max(0, width-storeCardEdge)
	if localRow > 0 {
		c.paintCardLine(buf, left, y, room, card, localRow, bg, tokens)
		return
	}
	buf.WriteString(x+2, y, c.kindIcon().ForFont(tokens.NerdFont()), tokens.Color(ui.ColorMuted), bg, 0)
	button, view := c.storeButton(card.entry, width), c.store
	hovered := false
	if ctx.Hovered && view.pointerKnown && button.Contains(view.pointerX-view.RowGutters().Left, 0) {
		_, under, row, ok := view.rowAt(view.pointerY)
		hovered = ok && row == 0 && under.ID == item.ID
	}
	button.Paint(buf, x, y, tokens, bg, ui.ResolveControlState(button.Disabled, ctx.Focused && active && view.actionFocus, false, false, hovered))
	buf.WriteString(left, y, rendering.TruncateVisual(card.lines[0], max(0, room-button.W-2), "…"), fg, bg, cell.AttrBold)
}

func mapInk(condition bool, first, second ui.SemanticColor) ui.SemanticColor {
	if condition {
		return first
	}
	return second
}

// paintCardLine uses the exact rows that determined the card height.
func (c *capabilityCatalog) paintCardLine(buf *surface.CellBuffer, x, y, width int, card storeCard, line int, bg cell.Color, tokens *ui.TokenSet) {
	if line >= len(card.lines) {
		return
	}
	ink, attr := ui.ColorMuted, cell.Attrs(0)
	if line < card.facts {
		ink, attr = ui.ColorFg, cell.AttrBold
	} else if line >= card.description {
		ink = ui.ColorFg
	}
	buf.WriteString(x, y, rendering.TruncateVisual(card.lines[line], width, "…"), tokens.Color(ink), bg, attr)
	if line != card.facts {
		return
	}
	entry := card.entry
	word := ""
	if standing := captypes.StandingOf(entry); entry.Installed {
		word, ink = "Installed", ui.ColorSuccess
	} else if standing.Word != "" {
		word, ink = standing.Word, standingInk(standing)
	}
	if word != "" && strings.HasPrefix(card.lines[line], word) {
		buf.WriteString(x, y, word, tokens.Color(ink), bg, 0)
	}
}

// cardMeta is the line of facts under a card's name.
func (c *capabilityCatalog) cardMeta(entry captypes.Entry) string {
	var parts []string
	add := func(text string) {
		if text != "" && !slices.Contains(parts, text) {
			parts = append(parts, text)
		}
	}
	if entry.Installed {
		add("Installed")
	} else {
		add(captypes.StandingOf(entry).Word)
	}
	add(installCount(entry.Popularity))
	add(starCount(entry.Stars))
	add(mapDefault(captypes.PublisherName(entry), c.sourceName(entry)))
	if c.kind == captypes.KindMCP {
		add(mapState(runsOn(entry) == "This computer" && !c.owner.finger, "Runs on this computer", runsOn(entry)))
	}
	return strings.Join(parts, " · ")
}

func installCount(value int64) string {
	switch {
	case value <= 0:
		return ""
	case value == 1:
		return "1 install"
	}
	return rendering.FormatCount(int(value)) + " installs"
}

// storeCard retains the wrapped text at the list width. Paint and hit testing
// use one set of row boundaries; moving the mouse never reflows a card.
type storeCard struct {
	entry              captypes.Entry
	lines              []string
	facts, description int
}

func (c *capabilityCatalog) storeItem(entry captypes.Entry) ui.VirtItem {
	width, gap := c.cardW-storeCardEdge, 1
	if c.owner.finger {
		width, gap = c.cardW, ui.PhoneGroupGap
	}
	// The full source text stays on the detail page. Bound work for a
	// malformed or unusually long result, even in a one-column pane.
	width = max(1, width)
	titleWidth := max(1, width-c.storeButton(entry, c.cardW).W-2)
	wrap := func(text string, w, rows int) []string {
		text = rendering.TruncateVisual(rendering.SanitizeForTerminal(text), w*rows, "…")
		lines := rendering.WordWrap(strings.Join(strings.Fields(text), " "), w)
		if len(lines) > rows {
			lines[rows-1] = rendering.TruncateVisual(strings.Join(lines[rows-1:], " "), w, "…")
			lines = lines[:rows]
		}
		return lines
	}
	card := storeCard{entry: entry, lines: wrap(entry.Name, titleWidth, 4)}
	card.facts = len(card.lines)
	metaW := width
	if c.owner.finger && card.facts < ui.PhoneTargetRows {
		metaW = titleWidth
	}
	card.lines = append(card.lines, wrapFacts(rendering.TruncateVisual(c.cardMeta(entry), 6*metaW, "…"), metaW)...)
	card.description = len(card.lines)
	text := entry.Description
	if entry.State == "unsupported" || text == "" {
		text = mapDefault(entry.Reason, text)
	}
	if text != "" {
		if c.owner.finger && card.description < ui.PhoneTargetRows {
			width = titleWidth
		}
		card.lines = append(card.lines, wrap(text, width, 4)...)
	}
	return ui.VirtItem{ID: entry.ID, Height: len(card.lines) + gap, Label: entry.Name, Detail: entry.Description, Payload: card}
}

// Keep a number with its unit. Put a whole fact on the next line instead
// of leaving a separator or the first half of a domain at the edge.
func wrapFacts(text string, width int) []string {
	var rows []string
	for part := range strings.SplitSeq(rendering.SanitizeForTerminal(text), " · ") {
		if part == "" {
			continue
		}
		if i := len(rows) - 1; i >= 0 && rendering.VisibleWidth(rows[i]+" · "+part) <= width {
			rows[i] += " · " + part
		} else {
			rows = append(rows, rendering.WordWrap(part, width)...)
		}
	}
	return rows
}

func (c *capabilityCatalog) measureCards(ctx ui.LayoutContext, width int) {
	g := ui.ResourceGutters(c.tokens, width, true, c.store.Marks(), ctx.Compact && !ctx.Touch)
	width = max(1, width-g.Left-g.Right)
	if c.cardW == width && c.touchRows == c.owner.finger {
		return
	}
	c.cardW, c.touchRows = width, c.owner.finger
	items := c.store.Items()
	for i, item := range items {
		if card, ok := item.Payload.(storeCard); ok {
			items[i] = c.storeItem(card.entry)
		}
	}
	c.store.SetItems(items)
}

func (c *capabilityCatalog) storeButton(entry captypes.Entry, width int) ui.RowButton {
	action, label, variant := "settings.capability.inspect", "Open", ui.VariantSecondary
	if !entry.Installed && entry.State != "unsupported" {
		action, label, variant = "settings.capability.install", "Install", ui.VariantPrimary
	}
	disabled := variant == ui.VariantPrimary && c.slowRequest() != nil
	if c.owner.finger {
		if variant != ui.VariantPrimary {
			return ui.RowButton{} // a tap on the card does this
		}
		w := min(width, rendering.VisibleWidth(label)+2*ui.PhoneMargin)
		return ui.RowButton{X: width - w, W: w, H: 1, Label: label, Action: action, Variant: variant, Disabled: disabled, Touch: true}
	}
	w := min(max(0, width-2), ui.ButtonWidth(label))
	return ui.RowButton{X: max(0, width-1-w), W: w, H: 1, Label: label, Action: action, Variant: variant, Disabled: disabled}
}

// capabilityStoreView keeps the selection and scroll of the list and adds the
// button of each card. Only the owning card can install its item.
type capabilityStoreView struct {
	*ui.VirtualList
	owner              *capabilityCatalog
	actionFocus        bool
	pointerX, pointerY int
	pointerKnown       bool
}

func (view *capabilityStoreView) Handle(ctx ui.EventContext, event ui.Event) ui.EventResult {
	c := view.owner
	if event.IsKey() {
		switch event.Key.Code {
		case tea.KeyRight, tea.KeyLeft:
			view.actionFocus = event.Key.Code == tea.KeyRight
			return c.changed()
		case tea.KeyEnter:
			if entry, ok := c.selectedEntry(); ok && view.actionFocus && !view.Marks().Has(entry.ID) {
				return view.activate(entry)
			}
		}
	}
	if event.Kind == ui.EventMouseClick && event.MouseClick.Button == tea.MouseLeft {
		index, item, localRow, ok := view.rowAt(ctx.LocalY)
		if !ok {
			return ui.EventResult{}
		}
		card, ok := item.Payload.(storeCard)
		if !ok || localRow == item.Height-1 {
			return ui.EventResult{Handled: true}
		}
		if result, handled := view.HandleGroup(ctx, event); handled {
			return result
		}
		entry := card.entry
		view.SelectIndex(index)
		buttonRows := 1
		if c.owner.finger {
			buttonRows = ui.PhoneTargetRows // the pill alone is too small for a finger
		}
		g := view.RowGutters()
		view.actionFocus = localRow < buttonRows && c.storeButton(entry, view.Bounds().W-g.Left-g.Right).Contains(ctx.LocalX-g.Left, 0)
		if view.actionFocus {
			return view.activate(entry)
		}
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: "settings.capability.inspect", Payload: item}, Invalidate: ui.InvalidatePaint | ui.InvalidateFocus}
	}
	result := view.VirtualList.Handle(ctx, event)
	if event.Kind == ui.EventMouseMotion || event.Kind == ui.EventMouseWheel {
		if !view.pointerKnown || view.pointerX != ctx.LocalX || view.pointerY != ctx.LocalY {
			view.pointerKnown, view.pointerX, view.pointerY = true, ctx.LocalX, ctx.LocalY
			result.Invalidate |= ui.InvalidatePaint
		}
	}
	if event.IsKey() && result.Handled && event.Key.Code != tea.KeyEnter {
		view.EnsureSelectedVisible()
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

func (view *capabilityStoreView) activate(entry captypes.Entry) ui.EventResult {
	button := view.owner.storeButton(entry, view.Bounds().W)
	result := ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
	if !button.Disabled {
		result.Action = &ui.Action{ID: button.Action}
	}
	return result
}

// A menu addresses the checked results in display order, or one unmarked
// card. Recheck the entries, not the wrapped lines, when the action runs.
func (view *capabilityStoreView) targets(id string) []captypes.Entry {
	rows := view.ActionRows(id)
	entries := make([]captypes.Entry, 0, len(rows))
	for _, row := range rows {
		card, ok := row.Payload.(storeCard)
		if !ok {
			return nil
		}
		entries = append(entries, card.entry)
	}
	return entries
}

func (s *WorkspaceSettingsSurface) storeMenu(msg RowMenuMsg, apply func(ui.EventResult), copyText func(string) tea.Cmd) *ui.ContextMenuState {
	c := s.capCatalog
	view := c.store
	entries := view.targets(msg.ID)
	if len(entries) == 0 {
		return nil
	}
	item := func(label string, run func() ui.EventResult) ui.ContextMenuItem {
		return ui.ContextMenuItem{Label: label, Action: func() {
			if s.current(msg) && !s.Busy() && slices.Equal(entries, view.targets(msg.ID)) {
				apply(run())
			}
		}}
	}
	menu := &ui.ContextMenuState{}
	if len(entries) == 1 {
		entry := entries[0]
		menu.Title = entry.Name
		open := func(op string) ui.EventResult {
			view.SelectIndex(slices.IndexFunc(view.Items(), func(row ui.VirtItem) bool { return row.ID == msg.ID }))
			return c.operate(op, nil)
		}
		first := []ui.ContextMenuItem{item("Open details", func() ui.EventResult { return open("inspect") })}
		if button := c.storeButton(entry, view.Bounds().W); button.Variant == ui.VariantPrimary && !button.Disabled && button.W > 0 {
			first = append(first, item("Install…", func() ui.EventResult { return open("install") }))
		}
		menu.Sections = append(menu.Sections, ui.ContextMenuSection{Items: first})
	} else {
		menu.Title = countLabel("", "%d selected", len(entries))
	}
	var names, ids []string
	for _, entry := range entries {
		names = append(names, entry.Name)
		ids = append(ids, entry.ID)
	}
	menu.Sections = append(menu.Sections, ui.ContextMenuSection{Items: []ui.ContextMenuItem{
		item(countLabel("Copy name", "Copy %d names", len(entries)), func() ui.EventResult { return ui.EventResult{Cmd: copyText(strings.Join(names, "\n"))} }),
		item(countLabel("Copy ID", "Copy %d IDs", len(entries)), func() ui.EventResult { return ui.EventResult{Cmd: copyText(strings.Join(ids, "\n"))} }),
	}})
	selection := view.SelectionItems(msg.ID)
	for i, command := range selection {
		selection[i].Action = item(command.Label, func() ui.EventResult { command.Action(); return c.changed() }).Action
	}
	menu.Sections = append(menu.Sections, ui.ContextMenuSection{Items: selection})
	return menu
}

// capabilitySearchInput is the search of the page. In Browse, typing arms a
// live search: after a short quiet period the page asks the enabled sources,
// so results follow the text without a Search command.
type capabilitySearchInput struct {
	*ui.FilterField
	owner *capabilityCatalog
}

// capabilityLiveSearchDelay is the typing pause before a live search starts.
const capabilityLiveSearchDelay = 350 * time.Millisecond

func (input *capabilitySearchInput) Handle(ctx ui.EventContext, event ui.Event) ui.EventResult {
	c := input.owner
	if event.IsKey() && (event.Key.Code == tea.KeyTab || event.Key.Code == tea.KeyDown) {
		switch {
		case event.Key.Mod.Contains(tea.ModShift):
			c.beforeContent()
		case c.detail:
			c.owner.focusID(c.items.ID())
		case event.Key.Code == tea.KeyTab && c.kind != kindSource:
			c.scope.focus()
		default:
			c.owner.focusID(c.rowsID())
		}
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	}
	return c.withLiveSearch(input.FilterField.Handle(ctx, event))
}

// liveSearchable reports whether the store has no answer yet for its search.
func (c *capabilityCatalog) liveSearchable() bool {
	state := c.views[c.viewKey()]
	return c.browsing() && strings.TrimSpace(state.query) != "" && !c.discoveryCurrent(state)
}

// withLiveSearch attaches the debounced search to an event that changed the
// search or a filter.
func (c *capabilityCatalog) withLiveSearch(result ui.EventResult) ui.EventResult {
	if !c.searchArmed {
		return result
	}
	c.searchArmed = false
	if !c.liveSearchable() {
		return result
	}
	c.searchGeneration++
	generation, target := c.searchGeneration, c.model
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
	c := s.capCatalog
	if s.model == nil || msg.Target != s.model || msg.Generation != c.searchGeneration || !s.capabilitiesOpen() || !c.liveSearchable() {
		return nil
	}
	return c.searchStore().Cmd
}

// searching reports a store search in flight.
func (c *capabilityCatalog) searching() bool {
	pending := c.model.capabilityPending
	return c.browsing() && pending != nil && pending.Operation == "discover" && pending.Kind == c.kind
}

func (c *capabilityCatalog) searchStore() ui.EventResult {
	if strings.TrimSpace(c.filter.Value()) == "" {
		return c.changed()
	}
	c.saveListState()
	source := c.views[c.viewKey()].source
	return c.submit(captypes.Action{Operation: "discover", Kind: c.kind, Query: c.filter.Value(), Arguments: map[string]string{"source_id": source}})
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

func (c *capabilityCatalog) openStoreFilter(operation string) ui.EventResult {
	c.saveListState()
	state := c.views[c.viewKey()]
	msg := ListMenuMsg{Page: c.owner, Control: c.storeFilters.ID()}
	msg.At, _ = c.storeFilters.ButtonBounds("settings.capability." + operation)
	selected := ""
	add := func(label, value string) {
		msg.Choices = append(msg.Choices, ui.ActionBarButton{Label: label, Action: "settings.capability." + chooseAction + operation + "/" + value, Enabled: true, On: value == selected})
	}
	if operation == "filter-source" {
		msg.Title, selected = "Source", state.source
		add("All sources", "")
		for _, id := range c.enabledStoreSources() {
			add(mapDefault(c.model.capabilities.Sources[id].Name, id), id)
		}
	} else {
		msg.Title, selected = "Sort by", mapDefault(state.sort, "relevance")
		for _, id := range []string{"relevance", "popular", "name"} {
			if id == "popular" && !slices.ContainsFunc(c.model.capabilityDiscovery[c.kind], func(entry captypes.Entry) bool { return entry.Popularity > 0 }) {
				continue
			}
			add(storeSortLabel(id), id)
		}
	}
	return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return msg }}
}

func (c *capabilityCatalog) chooseStoreFilter(choice string) ui.EventResult {
	filter, value, _ := strings.Cut(choice, "/")
	key := c.viewKey()
	state := c.views[key]
	switch filter {
	case "filter-source":
		state.source = value
	case "filter-sort":
		state.sort = value
	}
	state.selected, state.offset = "", 0
	c.views[key] = state
	c.syncRows()
	if !c.owner.finger {
		c.owner.focusID(c.storeFilters.ID())
	}
	c.searchArmed = true
	return c.withLiveSearch(c.changed())
}

// attention counts the installed items that wait for the person. The text of
// the selected row says what to do.
func (c *capabilityCatalog) attention() string {
	count := 0
	for _, row := range c.table.Rows() {
		if entry, ok := row.Payload.(captypes.Entry); ok && c.kind != kindSource {
			if standing := c.standing(entry); standing.Attention || standing.Failed {
				count++
			}
		}
	}
	noun := mapState(c.kind == captypes.KindSkill, "skill", "server")
	if count == 0 {
		return ""
	}
	return countLabel("1 "+noun+" needs your attention.", "%d "+noun+"s need your attention.", count)
}
