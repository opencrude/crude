package settingspages

import (
	"reflect"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
	captypes "crude/types/capability"
)

const capabilityCatalogID ui.ComponentID = "settings/capabilities"
const capabilityFilterID ui.ComponentID = "settings/capabilities/filter"
const capabilityStoreID ui.ComponentID = "settings/capabilities/store"
const capabilityFormID ui.ComponentID = "settings/capabilities/form"
const capabilityTabsID ui.ComponentID = "settings/capabilities/tabs"

// kindSource lists the places that Skills and MCP search.
const kindSource captypes.Kind = "source"

// The pages of one skill or server. The IDs are stable: a deep link and the
// retained list state use them.
const (
	pageOverview     = "overview"
	pageReview       = "acquisition"
	pageInstructions = "instructions"
	pageFiles        = "files"
	pageTools        = "tools"
	pageResources    = "resources"
	pagePrompts      = "prompts"
	pageLog          = "activity"
)

// capabilityCatalog is the Skills, MCP and Sources pages. They have one
// anatomy: a table of what is installed, the store that the sources offer
// (Browse), and an item that opens in place as a short settings form.
type capabilityCatalog struct {
	ui.Base
	owner  *WorkspaceSettingsSurface
	model  *Model
	tokens *ui.TokenSet
	kind   captypes.Kind

	// The collection: its search, what it lists and its rows.
	filter           *capabilitySearchInput
	scope            *scopeStrip // Installed or Browse
	installed        *scopeFilter
	browse           *scopeFilter
	searchRule       *ui.ProgressRule
	table            *ui.Table
	tableScroll      *ui.ScrollbarControl
	caption          capabilityCaption
	tableW           int  // the width that the columns fit; 0 before a layout and on a phone
	touchRows        bool // the rows are written for a phone
	store            *capabilityStoreView
	storeScroll      *ui.ScrollbarControl
	storeFilters     *ui.ActionBar
	storeSources     []string
	phoneFilter      *ui.Button    // opens PhoneFilters
	ideas            *ui.ActionBar // searches to start with
	cardW            int           // the width that the text of the cards is measured for
	searchGeneration uint64
	searchArmed      bool

	// One item: its tabs over a form, a table, its files or a text.
	id           string
	detail       bool
	detailPage   string
	item         string // the resource or prompt that is open below its tab
	tabs         *ui.Tabs
	items        *ui.Table
	itemsScroll  *ui.ScrollbarControl
	tree         *capabilityTree
	treeScroll   *ui.ScrollbarControl
	form         *ui.Form
	formScroll   *ui.ScrollbarControl
	reader       *ui.TextArea
	readerScroll *ui.ScrollbarControl
	readerKey    string
	document     *catalogDocument
	publicDetail captypes.Entry   // only the last opened result retains its document and picture
	facts        []*ui.FieldState // the fields of the overview or review in form

	// An editor covers its item or the collection until Save or Cancel.
	edit            string
	tool            captypes.Tool // the tool that the grant editor shows
	baseline        []byte
	draftOriginal   captypes.Action
	webRoute        captypes.WebSearchRoute
	webRouteAccount string

	// bar holds the commands of the open page at its bottom left; status is
	// the row for its notice.
	bar    *ui.ActionBar
	status ui.Rect
	placed []ui.Component

	views    map[string]capabilityListState
	forms    map[string]*ui.FormModel // the inputs of an open resource or prompt
	preview  map[string]capabilityPreview
	files    map[string][]string
	requests map[uint64]capabilityViewRequest
	queue    []queuedCapability

	message                  string
	messageInk               ui.SemanticColor
	seen, resultSeen         uint64
	acquisition              *captypes.AcquisitionPreview
	acquisitionReturnToStore bool
}

// capabilityListState is what a list keeps while the person is elsewhere.
type capabilityListState struct {
	query, selected string
	offset          int
	source          string
	show            string
	sort            string
}

const (
	showInstalled = "installed"
	showBrowse    = "browse"
)

type capabilityNavigation struct {
	kind            captypes.Kind
	query, id, page string
}

func newCapabilityCatalog(owner *WorkspaceSettingsSurface) *capabilityCatalog {
	t := owner.tokens
	c := &capabilityCatalog{Base: ui.NewBase(owner.controlID(capabilityCatalogID)), owner: owner, model: owner.model, tokens: t, kind: captypes.KindSkill,
		views: make(map[string]capabilityListState)}
	c.clearCaches()
	c.filter = &capabilitySearchInput{FilterField: ui.NewFilterField(owner.controlID(capabilityFilterID), t), owner: c}
	c.filter.SetPrompt(ui.SearchGlyphEnd(t))
	c.filter.SetPromptPlacement(ui.PromptEnd)
	c.filter.SetSubmitAction("settings.capability.search")
	c.filter.OnChanged(c.setQuery)
	c.scope = &scopeStrip{page: owner,
		choose: func(scope *scopeFilter) ui.EventResult { return c.show(scope) },
		search: func() ui.ComponentID { return c.filter.ID() },
		rows:   func() ui.ComponentID { return c.rowsID() }}
	c.installed = c.scope.add("settings/capabilities/installed", "Installed", "settings.capability.show-installed")
	c.browse = c.scope.add("settings/capabilities/browse", "Browse", "settings.capability.show-browse")
	c.installed.SetChecked(true)
	c.searchRule = ui.NewProgressRule(owner.controlID("settings/capabilities/search-progress"), t)
	c.caption.rule = ui.NewProgressRule(owner.controlID("settings/capabilities/caption"), t)
	c.table = c.newTable("settings/capabilities/table", "settings.capability.inspect")
	c.items = c.newTable("settings/capabilities/items", "settings.capability.inspect-item")

	c.store = &capabilityStoreView{VirtualList: ui.NewVirtualList(owner.controlID(capabilityStoreID), t), owner: c}
	c.store.SetRowActions(rowMenuAction)
	c.store.SetSelectionAnchorsScroll(false)
	c.store.SetOpaqueRowFill(false)
	c.store.SetActivateAction("settings.capability.inspect")
	c.store.SetRowPainter(c.paintStoreRow)
	c.storeFilters = c.newBar("settings/capabilities/store-filters")
	c.storeFilters.SetAlignEnd(true)
	c.storeFilters.SetExitActions("settings.capability.filters-next", "settings.capability.filters-prev")
	c.phoneFilter = ui.NewButton(owner.controlID("settings/capabilities/filters"), "Filters", "settings.capability.filters")
	c.phoneFilter.SetVariant(ui.VariantSecondary)
	c.phoneFilter.SetIcon(ui.FilterIcon, 0)
	c.ideas = c.newBar("settings/capabilities/ideas")
	c.ideas.SetExitActions("settings.capability.ideas-next", "settings.capability.ideas-prev")

	c.tabs = ui.NewTabs(owner.controlID(capabilityTabsID), t)
	c.tabs.SetChrome(ui.TabsPopup)
	c.tree = &capabilityTree{Tree: ui.NewTree(owner.controlID("settings/capabilities/files"), t), owner: c}
	c.form = newSettingsForm(owner.controlID(capabilityFormID), t)
	c.reader = ui.NewTextArea(owner.controlID("settings/capabilities/reader"), t, true)
	c.reader.SetReadOnly(true)
	c.reader.SetLinks(true)
	c.document = newCatalogDocument(c)
	c.bar = c.newBar("settings/capabilities/actions")
	c.bar.SetWrap(true)
	c.bar.SetExitActions("settings.capability.bar-next", "settings.capability.bar-prev")

	scrollbar := func(id ui.ComponentID, scroll *ui.ScrollModel) *ui.ScrollbarControl {
		bar := ui.NewScrollbarControl(owner.controlID(id), scroll, t)
		bar.SetPointerTargetSize(1)
		onPage(bar)
		return bar
	}
	c.tableScroll = scrollbar("settings/capabilities/table-scroll", c.table.Scroll())
	c.itemsScroll = scrollbar("settings/capabilities/items-scroll", c.items.Scroll())
	c.storeScroll = scrollbar("settings/capabilities/store-scroll", c.store.Scroll())
	c.treeScroll = scrollbar("settings/capabilities/tree-scroll", c.tree.Scroll())
	c.formScroll = scrollbar("settings/capabilities/form-scroll", c.form.Scroll())
	c.readerScroll = scrollbar("settings/capabilities/reader-scroll", c.reader.Scroll())
	onPage(c.tabs, c.searchRule, c.caption.rule, c.tree)
	c.SetTokens(t)
	c.syncRows()
	return c
}

// tableGap is the space between two columns.
const tableGap = 2

func (c *capabilityCatalog) newTable(id ui.ComponentID, activate string) *ui.Table {
	table := ui.NewTable(c.owner.controlID(id), c.tokens)
	table.SetShowHeader(true)
	table.SetRowActions(rowMenuAction)
	table.SetColumnGap(tableGap)
	table.SetActivateAction(activate)
	onPage(table)
	return table
}

func (c *capabilityCatalog) newBar(id ui.ComponentID) *ui.ActionBar {
	bar := ui.NewActionBar(c.owner.controlID(id), c.tokens)
	bar.SetAlignEnd(false)
	bar.SetShowRule(false)
	bar.SetCancelAction("settings.capability.back")
	onPage(bar)
	return bar
}

// clearCaches drops what belongs to one settings model or one version of the
// installed items.
func (c *capabilityCatalog) clearCaches() {
	c.publicDetail = captypes.Entry{}
	c.forms = make(map[string]*ui.FormModel)
	c.preview = make(map[string]capabilityPreview)
	c.files = make(map[string][]string)
	c.requests = make(map[uint64]capabilityViewRequest)
	c.queue = nil
}

func (c *capabilityCatalog) SetTokens(tokens *ui.TokenSet) {
	c.tokens = tokens
	c.scope.setTokens(tokens)
	for _, child := range c.parts() {
		if themed, ok := child.(interface{ SetTokens(*ui.TokenSet) }); ok {
			themed.SetTokens(tokens)
		}
	}
	c.bar.SetTokens(tokens)
	c.filter.SetPrompt(ui.SearchGlyphEnd(tokens))
	if tokens != nil {
		c.phoneFilter.SetSurfaceBackground(tokens.Color(pageSurface))
		c.reader.SetBackgroundColor(tokens.Color(pageSurface))
	}
}

// parts are the children that Layout places or hides. The bar is not one of
// them: the page places the commands of an item in its own footer.
func (c *capabilityCatalog) parts() []ui.Component {
	return []ui.Component{c.tabs, c.filter, c.phoneFilter, c.installed, c.browse, c.searchRule, c.caption.rule, c.storeFilters,
		c.table, c.store, c.ideas, c.items, c.tree, c.form, c.reader, c.document,
		c.tableScroll, c.storeScroll, c.itemsScroll, c.treeScroll, c.formScroll, c.readerScroll}
}

func (c *capabilityCatalog) Children() []ui.Component { return append(c.parts(), c.bar) }

// browsing reports the store: what the sources offer, not what is installed.
func (c *capabilityCatalog) browsing() bool {
	return c.kind != kindSource && !c.inItem() && c.views[c.viewKey()].show == showBrowse
}

// inItem reports a page below the collection: an item or an editor.
func (c *capabilityCatalog) inItem() bool { return c.detail || c.edit != "" }

// collection reports a tab of an item that lists things.
func (c *capabilityCatalog) collection() bool {
	return c.detail && c.edit == "" && c.item == "" && c.kind == captypes.KindMCP &&
		(slices.Contains([]string{pageTools, pageResources, pagePrompts}, c.detailPage) || c.detailPage == webSearchPage && c.builtinWebOpen())
}

// factsPage reports a page whose content is a form of facts and switches.
func (c *capabilityCatalog) factsPage() bool {
	return c.detail && c.edit == "" && c.item == "" && (c.detailPage == pageOverview || c.detailPage == pageReview)
}

// rowsID is the keyboard stop below the search: the rows, or the searches to
// start with while the store has none.
func (c *capabilityCatalog) rowsID() ui.ComponentID {
	if c.browsing() && !c.ideas.Bounds().Empty() {
		return c.ideas.ID()
	}
	if c.browsing() {
		return c.store.ID()
	}
	return c.table.ID()
}

func (c *capabilityCatalog) title() string {
	switch c.kind {
	case captypes.KindSkill:
		return "Skills"
	case captypes.KindMCP:
		return "MCP"
	}
	return "Sources"
}

func (c *capabilityCatalog) kindIcon() ui.ActionIcon {
	page := map[captypes.Kind]Page{captypes.KindSkill: PageSkills, captypes.KindMCP: PageMCP, kindSource: PageSources}[c.kind]
	return ui.ActionIcon{Text: "*", Nerd: pageIcons[page]}
}

// trail is the breadcrumb of the open page. Every part before the last one is
// one step back.
func (c *capabilityCatalog) trail() []string {
	parts := []string{c.title()}
	name := mapDefault(c.entry().Name, c.id)
	if c.id != "" && c.inItem() && (c.detailPage != pageReview || !c.acquisitionReturnToStore || c.edit != "") {
		parts = append(parts, name)
	}
	switch {
	case c.edit == "edit" && c.kind == kindSource:
	case c.edit != "":
		parts = append(parts, c.editTitle())
	case c.item != "":
		parts = append(parts, c.itemName())
	case c.detail && c.detailPage == pageReview && c.acquisitionReturnToStore:
		parts = append(parts, "Install "+name)
	case c.detail && c.detailPage == pageReview:
		parts = append(parts, c.reviewCommand())
	}
	return parts
}

// hint is the page's guidance in the shell footer.
func (c *capabilityCatalog) hint() string {
	switch c.edit {
	case "create-skill":
		return "Crude creates a folder with a SKILL.md file."
	case "add-local":
		return "Choose a folder that contains SKILL.md."
	case "import":
		return "Paste the servers of another app."
	case "make-local-copy":
		return "You can edit the files of your own copy."
	case "grant":
		return "Turn the tool off, or say what it can do."
	case webRouteEditor:
		return "Save the method to use it in new searches."
	case "":
	default:
		return "Changes apply when you choose Save."
	}
	if !c.detail {
		return ""
	}
	switch {
	case c.detailPage == pageReview:
		return "Check the source and the version before you install."
	case c.item != "":
		return "Read it here, or add it to your chat."
	case c.detailPage == pageOverview && !c.entry().Installed:
		if c.entry().State == "unsupported" {
			return "This version does not work here."
		}
		return "Choose Install to use it."
	case c.detailPage == pageOverview:
		return "Switches apply at once."
	case c.detailPage == pageTools:
		return "Enter opens a tool. Shift+F10 opens actions."
	case c.detailPage == pageLog:
		return "What the server reported. Crude hides credentials."
	}
	return ""
}

// actions puts the buttons of the open page in its bar.
func (c *capabilityCatalog) actions() {
	var buttons []ui.ActionBarButton
	switch {
	case c.edit != "":
		buttons = c.editorActions()
	case c.detail:
		buttons = c.detailActions()
	default:
		buttons = c.listActions()
	}
	if pending := c.slowRequest(); pending != nil {
		for i := range buttons {
			if operation := strings.TrimPrefix(buttons[i].Action, "settings.capability."); !slices.Contains([]string{"back", "auth-return", "open-auth-url"}, operation) {
				buttons[i].Enabled = false
			}
		}
		buttons = append(buttons, capabilityButton("Stop", "cancel"))
	}
	if c.owner.finger {
		buttons = c.phoneCommands(buttons)
	}
	c.bar.SetButtons(buttons...)
	if len(buttons) == 0 {
		c.bar.SetBounds(ui.Rect{})
	}
}

func capabilityButton(label, operation string) ui.ActionBarButton {
	return ui.ActionBarButton{ID: ui.NewID("settings/capabilities/action", operation), Label: label, Action: "settings.capability." + operation, Enabled: true, Variant: ui.VariantGhost}
}

func primaryButton(label, operation string) ui.ActionBarButton {
	button := capabilityButton(label, operation)
	button.Variant = ui.VariantPrimary
	return button
}

func dangerButton(label, operation string) ui.ActionBarButton {
	button := capabilityButton(label, operation)
	button.Variant = ui.VariantDanger
	return button
}

func (c *capabilityCatalog) listActions() []ui.ActionBarButton {
	refresh := capabilityButton("Refresh", "snapshot")
	switch c.kind {
	case captypes.KindSkill:
		return []ui.ActionBarButton{primaryButton("Create skill", "create-skill"), capabilityButton("Add a folder", "add-local"), refresh}
	case captypes.KindMCP:
		return []ui.ActionBarButton{primaryButton("Add server", "add"), capabilityButton("Import", "import"), refresh}
	}
	return []ui.ActionBarButton{primaryButton("Add source", "add"), refresh}
}

func (c *capabilityCatalog) Measure(_ ui.LayoutContext, constraints ui.Constraints) ui.Size {
	return constraints.ClampSize(ui.Size{W: constraints.MaxW, H: constraints.MaxH})
}

// prepareLayout publishes the current rows and commands before the page
// measures its footer. A finished request can change both on the same frame.
func (c *capabilityCatalog) prepareLayout() {
	c.consumeResult()
	if c.seen != c.model.capabilityRevision {
		c.refresh()
	}
	c.actions()
}

// refresh projects the current registrations into the open page and keeps the
// person's place and unfinished input.
func (c *capabilityCatalog) refresh() {
	c.seen = c.model.capabilityRevision
	switch {
	case c.edit == webRouteEditor:
		for _, id := range []string{webRouteAccount, webRouteModel} {
			if field := c.form.Field(id); field != nil {
				field.Sync()
				if field.SelectOpen() && field.FieldState().Disabled {
					c.form.CloseOpenSelects()
					c.form.FocusField(webRouteAccount)
				}
			}
		}
	case c.edit != "":
	case c.detail:
		c.saveListState()
		c.syncDetail()
	default:
		c.saveListState()
		c.syncRows()
	}
	c.actions()
}

func (c *capabilityCatalog) place(ctx ui.LayoutContext, child ui.Component, r ui.Rect) {
	child.Layout(ctx, r)
	c.placed = append(c.placed, child)
}

// scrolled places view with its scrollbar at the right edge when overflow
// says that the content is taller than r. header is the rows of view above
// its scrolled part.
func (c *capabilityCatalog) scrolled(ctx ui.LayoutContext, view ui.Component, bar *ui.ScrollbarControl, r ui.Rect, header int, overflow bool) {
	if c.owner.finger {
		c.place(ctx, view, r)
		c.owner.phoneScrollbar(ctx, bar, r)
		c.placed = append(c.placed, bar)
		return
	}
	if !overflow || r.W < ui.ScrollbarWidth+2 {
		c.place(ctx, view, r)
		return
	}
	// Only the painted stroke takes the pointer; the column beside it stays
	// empty, so a click on the content never reaches the scrollbar.
	c.place(ctx, view, ui.Rect{X: r.X, Y: r.Y, W: r.W - ui.ScrollbarWidth - 1, H: r.H})
	c.place(ctx, bar, ui.Rect{X: r.X + r.W - ui.ScrollbarWidth, Y: r.Y + header, W: ui.ScrollbarWidth, H: max(0, r.H-header)})
}

func (c *capabilityCatalog) scrolledTable(ctx ui.LayoutContext, table *ui.Table, bar *ui.ScrollbarControl, r ui.Rect) {
	c.scrolled(ctx, table, bar, r, 1, bar.NeededForViewport(max(0, r.H-1)))
}

func (c *capabilityCatalog) scrolledForm(ctx ui.LayoutContext, r ui.Rect) {
	c.form.Prepare(ctx)
	c.scrolled(ctx, c.form, c.formScroll, r, 0, c.form.PreferredHeightAtWidth(r.W, r.H+1) > r.H)
}

func (c *capabilityCatalog) scrolledReader(ctx ui.LayoutContext, r ui.Rect) {
	if c.markdownFile() || c.detailPage == pageOverview {
		c.place(ctx, c.document, r)
		return
	}
	c.scrolled(ctx, c.reader, c.readerScroll, r, 0, c.reader.VisualLineCount(max(1, r.W)) > r.H)
}

// Layout places the open page. The page around it places an item's commands.
func (c *capabilityCatalog) Layout(ctx ui.LayoutContext, r ui.Rect) {
	c.SetBounds(r)
	c.status, c.caption.text = ui.Rect{}, ui.Rect{}
	c.placed = c.placed[:0]
	switch {
	case r.Empty():
		c.bar.Layout(ctx, ui.Rect{})
	case !c.inItem() && c.owner.finger:
		c.layoutPhoneList(ctx, r)
	case !c.inItem():
		c.layoutList(ctx, r.W, r.H)
	default:
		c.layoutItem(ctx, r.W, r.H)
	}
	for _, child := range c.parts() {
		if !slices.Contains(c.placed, child) {
			child.Layout(ctx, ui.Rect{})
		}
	}
}

// leastListRows is the room that a list page keeps for its search, a line and a
// few rows before it shows the buttons below them.
const leastListRows = 5

func (c *capabilityCatalog) layoutList(ctx ui.LayoutContext, w, h int) {
	barH := min(h, c.bar.PreferredHeightAtWidth(w))
	if h < barH+leastListRows {
		barH = 0
	}
	c.bar.Layout(ctx, ui.Rect{Y: h - barH, W: w, H: barH})
	rows := 1
	if c.kind == kindSource {
		c.place(ctx, c.filter, ui.Rect{W: w, H: 1})
	} else {
		rows = c.scope.toolbar(ctx, c.filter, w)
		c.placed = append(c.placed, c.filter, c.installed, c.browse)
	}
	// The rule is the top edge of the rows and moves during a search.
	c.searchRule.SetActive(c.searching())
	c.place(ctx, c.searchRule, ui.Rect{Y: rows, W: w, H: 1})
	top, bottom := rows+1, h-barH-footerGap
	if text, _ := c.notice(); text != "" && bottom > top+1 {
		bottom--
		c.status = ui.Rect{Y: bottom, W: w, H: 1}
	}
	body := ui.Rect{Y: top, W: w, H: max(0, bottom-top)}
	if c.browsing() {
		c.layoutStore(ctx, body)
		return
	}
	if c.tableW != w || c.touchRows {
		c.tableW = w
		c.syncRows()
	}
	c.captioned(ctx, c.table, c.tableScroll, body)
}

func (c *capabilityCatalog) layoutItem(ctx ui.LayoutContext, w, h int) {
	top := 0
	if c.tabbed() {
		if c.owner.finger {
			layoutPhoneTabs(ctx, c.tabs, w)
			c.placed = append(c.placed, c.tabs)
			top = 1 + ui.StripHeight
		} else {
			c.place(ctx, c.tabs, ui.Rect{W: w, H: min(ui.StripHeight, h)})
			top = ui.StripHeight
		}
		if h > shortPageRows || c.owner.finger {
			top++ // the row that every page has below its tabs
		}
	}
	body := ui.Rect{Y: top, W: w, H: max(0, h-top)}
	switch {
	case c.edit == "" && c.detailPage == pageOverview:
		if len(c.facts) == 0 {
			c.scrolledReader(ctx, body)
		} else {
			c.layoutInputs(ctx, body)
		}
	case c.edit != "" || c.factsPage():
		c.scrolledForm(ctx, body)
	case c.item != "":
		c.layoutInputs(ctx, body)
	case c.collection():
		c.layoutItems(ctx, body)
	case c.detailPage == pageFiles:
		c.layoutFiles(ctx, body)
	default:
		c.scrolledReader(ctx, body)
	}
}

// layoutInputs places controls over a document or a resource's text.
func (c *capabilityCatalog) layoutInputs(ctx ui.LayoutContext, r ui.Rect) {
	c.form.Prepare(ctx)
	room := r.H / 2
	if c.detailPage == pageOverview {
		room = max(room, r.H-6)
	}
	h := min(room, c.form.PreferredHeightAtWidth(r.W, r.H))
	c.scrolledForm(ctx, ui.Rect{Y: r.Y, W: r.W, H: h})
	if h > 0 {
		h++
	}
	c.scrolledReader(ctx, ui.Rect{Y: r.Y + h, W: r.W, H: max(0, r.H-h)})
}

// layoutItems places the search of a tab over its table. Search methods keep
// the last result of the selected method below the rows.
func (c *capabilityCatalog) layoutItems(ctx ui.LayoutContext, r ui.Rect) {
	searchH := 1
	if c.owner.finger {
		searchH = ui.PhoneTargetRows
	}
	c.place(ctx, c.filter, ui.Rect{Y: r.Y, W: r.W, H: min(searchH, r.H)})
	r.Y, r.H = r.Y+searchH+1, max(0, r.H-searchH-1)
	if c.detailPage != webSearchPage {
		c.captioned(ctx, c.items, c.itemsScroll, r)
		return
	}
	rows := max(2, len(c.items.Rows())+1)
	if c.owner.finger {
		rows = max(2, len(c.items.Rows())) * ui.PhoneTargetRows
	}
	tableH := min(max(0, min(3, r.H)), rows)
	tableH = max(tableH, min(rows, r.H/2))
	c.scrolledReader(ctx, ui.Rect{Y: r.Y + tableH + 1, W: r.W, H: max(0, r.H-tableH-1)})
	r.H = tableH
	c.scrolledTable(ctx, c.items, c.itemsScroll, r)
}

// filesBeside is the narrowest page that shows a file beside the list of files.
const filesBeside = 64

func (c *capabilityCatalog) layoutFiles(ctx ui.LayoutContext, r ui.Rect) {
	list, text := r, r
	c.tree.SetPitch(1)
	if c.owner.finger {
		c.tree.SetPitch(ui.PhoneTargetRows)
	}
	if r.W >= filesBeside && !c.owner.finger {
		list.W = min(32, r.W/3)
		text.X, text.W = list.W+2, r.W-list.W-2
	} else {
		list.H = min(max(1, len(c.tree.Items()))*c.tree.Pitch(), 6*c.tree.Pitch(), r.H/3/c.tree.Pitch()*c.tree.Pitch())
		text.Y, text.H = r.Y+list.H+1, max(0, r.H-list.H-1)
	}
	c.scrolled(ctx, c.tree, c.treeScroll, list, 0, c.treeScroll.NeededForViewport(list.H))
	c.scrolledReader(ctx, text)
}

func (c *capabilityCatalog) Paint(buf *surface.CellBuffer, ox, oy int, _ ui.PaintContext) {
	r := c.Bounds()
	if r.Empty() {
		return
	}
	bg := c.tokens.Color(pageSurface)
	ui.FillRect(buf, ox, oy, r, cell.BlankCell(bg))
	x, y := ox+r.X, oy+r.Y
	switch {
	case c.browsing():
		c.paintStoreHeader(buf, x, y, bg)
	case !c.inItem() && len(c.table.Rows()) == 0:
		title, body := c.emptyInstalled()
		table := c.table.Bounds()
		c.owner.paintEmptyState(buf, x+table.X, y+table.Y+1, table.W, table.H-1, title, body, bg)
	case c.collection() && len(c.items.Rows()) == 0:
		title, body := c.emptyItems()
		table := c.items.Bounds()
		c.owner.paintEmptyState(buf, x+table.X, y+table.Y+1, table.W, table.H-1, title, body, bg)
	}
	c.paintCaption(buf, x, y, bg)
	if !c.status.Empty() {
		text, ink := c.notice()
		buf.WriteString(x, y+c.status.Y, rendering.TruncateVisual(text, c.status.W, "…"), c.tokens.Color(ink), bg, 0)
	}
}

func (c *capabilityCatalog) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleGroup, Label: c.title()}
}

// Handle receives the keys that the focused control does not use: Esc goes
// back one level and Tab continues to the next part of the page.
func (c *capabilityCatalog) Handle(_ ui.EventContext, event ui.Event) ui.EventResult {
	if c.model == nil || c.model.locked() {
		return ui.EventResult{Handled: c.model != nil}
	}
	if !event.IsKey() {
		return ui.EventResult{}
	}
	switch event.Key.Code {
	case tea.KeyEsc:
		return c.back()
	case tea.KeyTab:
		if !event.Key.Mod.Contains(tea.ModShift) {
			c.afterContent()
			return c.changed()
		}
		switch {
		case !c.inItem() && c.kind != kindSource:
			c.scope.focus()
		case !c.inItem() || c.collection():
			c.owner.focusID(c.filter.ID())
		case c.item != "" && len(c.itemInputs()) > 0 || c.detailPage == pageOverview && len(c.facts) > 0:
			c.owner.focusID(c.form.ID())
		case c.detailPage == pageFiles && c.edit == "":
			c.owner.focusID(c.tree.ID())
		default:
			c.beforeContent()
		}
		return c.changed()
	}
	return ui.EventResult{}
}

// afterContent continues the keyboard cycle below the content.
func (c *capabilityCatalog) afterContent() {
	switch {
	case !c.bar.Empty():
		c.owner.focusID(c.bar.ID())
	case c.inItem():
		c.owner.focusAfterDetail()
	default:
		c.owner.FocusActions()
	}
}

func (c *capabilityCatalog) beforeContent() {
	if c.tabbed() {
		c.owner.focusID(c.tabs.ID())
		return
	}
	c.owner.focusBeforeContent()
}

// focusContent puts the keyboard on the first control of the open page.
func (c *capabilityCatalog) focusContent() {
	switch {
	case c.edit == "" && c.detailPage == pageOverview && len(c.facts) == 0:
		c.owner.focusID(c.document.ID())
	case c.factsPage() && !c.bar.Empty() && !slices.ContainsFunc(c.facts, func(field *ui.FieldState) bool { return !field.ReadOnly && field.Type != ui.FieldSeparator }):
		// Nothing to change here, so the next step is a command.
		c.owner.focusID(c.bar.ID())
	case c.edit != "" || c.factsPage():
		c.owner.focusID(c.form.ID())
	case !c.detail || c.collection():
		c.owner.focusID(c.filter.ID())
	case c.item != "" && len(c.itemInputs()) > 0:
		c.owner.focusID(c.form.ID())
	case c.detailPage == pageFiles:
		c.owner.focusID(c.tree.ID())
	default:
		c.owner.focusID(c.readerID())
	}
}

func (c *capabilityCatalog) changed() ui.EventResult {
	return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint | ui.InvalidateLayout | ui.InvalidateFocus}
}

func (c *capabilityCatalog) HandleAction(_ ui.EventContext, action ui.Action) ui.EventResult {
	if c.model == nil || c.model.locked() {
		return ui.EventResult{Handled: true}
	}
	c.consumeResult()
	switch action.ID {
	case "tabs.activate", "tabs.enter":
		page, _ := action.Payload.(string)
		if page == "" || !c.detail || c.edit != "" {
			return c.changed()
		}
		result := c.changed()
		if page != c.detailPage {
			result = c.openPage(page)
		}
		// Enter and a click both hand the keyboard to the page itself.
		if action.ID == "tabs.enter" || c.tabs.ActivatedByPointer() {
			c.focusContent()
		}
		return result
	case "tree.select", "tree.activate":
		if action.ID == "tree.activate" {
			c.owner.focusID(c.readerID())
		}
		return c.readFile(c.tree.ActiveID())
	case "form.cancel":
		return c.back()
	case "form.changed":
		field, _ := action.Payload.(string)
		return c.fieldChanged(field)
	case "form.select.open":
		result := c.changed()
		if c.edit == webRouteEditor && action.Payload == webRouteModel {
			result.Cmd = c.prefetchWebRouteModels()
		}
		return result
	case rowMenuAction:
		return c.owner.HandleAction(ui.EventContext{}, action)
	case "form.exit.forward":
		if c.item != "" || c.edit == "" && c.detailPage == pageOverview {
			c.owner.focusID(c.readerID())
		} else {
			c.afterContent()
		}
		return c.changed()
	case "form.exit.backward":
		c.beforeContent()
		return c.changed()
	}
	operation, ok := strings.CutPrefix(string(action.ID), "settings.capability.")
	if !ok {
		return ui.EventResult{Action: &action}
	}
	if choice, ok := strings.CutPrefix(operation, chooseAction); ok {
		return c.chooseStoreFilter(choice)
	}
	if query, ok := strings.CutPrefix(operation, "idea/"); ok {
		c.setQuery(query)
		return c.searchStore()
	}
	return c.operate(operation, action.Payload)
}

// operate runs one command of the page: a button, a row action or a link.
func (c *capabilityCatalog) operate(operation string, payload any) ui.EventResult {
	// A command of the list acts on its selected row.
	if !c.inItem() {
		c.id = ""
		if entry, ok := c.selectedEntry(); ok {
			c.id = entry.ID
		}
		defer func() {
			if !c.inItem() {
				c.id = ""
			}
		}()
	}
	switch operation {
	case "back":
		return c.back()
	case "bar-next":
		if c.inItem() {
			c.owner.focusAfterDetail()
		} else {
			c.owner.focusBeforeContent()
		}
		return c.changed()
	case "bar-prev":
		if c.edit == "" && c.detailPage == pageOverview {
			c.owner.focusID(c.document.ID())
		} else if c.inItem() {
			c.focusContent()
		} else {
			c.owner.focusID(c.rowsID())
		}
		return c.changed()
	case "show-installed":
		return c.show(c.installed)
	case "show-browse":
		return c.show(c.browse)
	case "search":
		switch {
		case c.detail:
			c.owner.focusID(c.items.ID())
			return c.changed()
		case !c.browsing():
			c.owner.focusID(c.table.ID())
			return c.changed()
		}
		return c.searchStore()
	case "filters":
		page := c.owner
		return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return PhoneFiltersMsg{Page: page} }}
	case "filter-source", "filter-sort":
		return c.openStoreFilter(operation)
	case "filters-next":
		c.owner.focusID(c.rowsID())
		return c.changed()
	case "filters-prev", "ideas-prev":
		c.scope.focus()
		return c.changed()
	case "ideas-next":
		c.afterContent()
		return c.changed()

	case "inspect":
		if c.id == "" {
			return c.changed()
		}
		if c.kind == kindSource {
			return c.beginEdit("edit")
		}
		fromBrowse := c.browsing()
		result := c.openItem(c.id, pageOverview)
		entry := c.entry()
		if fromBrowse && !entry.Installed && entry.ID != c.publicDetail.ID && strings.HasPrefix(entry.Repository, "https://github.com/") && c.model.capabilities.Sources[entry.Source].PublicCatalog() {
			return c.later(captypes.Action{Operation: "details", Kind: c.kind, ID: c.id})
		}
		return result
	case "inspect-item":
		return c.openRow()
	case "open-search-methods":
		result := c.openPage(webSearchPage)
		c.owner.focusID(c.items.ID())
		return result
	case "sources":
		return c.owner.navigatePage(PageSources, "")
	case "acquisition":
		return c.owner.navigatePage(PageAcquisition, "")

	case "edit", "add", "add-local", "create-skill", "import", "make-local-copy":
		return c.beginEdit(operation)
	case "add-route", "edit-route", "test-route", "remove-route", "confirm-remove-route":
		return c.webRouteOperation(operation, payload)
	case "save", "test":
		return c.saveDraft(operation == "test")

	case "install":
		return c.install()
	case "update":
		return c.update()
	case "confirm-acquisition":
		return c.confirmInstall()

	case "enable", "disable":
		return c.submit(captypes.Action{Operation: operation, Kind: c.kind, ID: c.id})
	case "approve":
		return c.approve()
	case "remove", "remove-source", "reset-inherited":
		return c.requestRemoval(operation, []string{c.id})
	case "confirm-remove":
		actions, ok := payload.([]captypes.Action)
		if !ok || len(actions) == 0 {
			return c.changed()
		}
		return c.submit(actions...)
	case "open-auth-url":
		return c.submit(captypes.Action{Operation: operation, Kind: c.kind, ID: c.id, Content: c.connectionState().AuthURL})
	case "auth-return":
		return c.finishSignIn()
	case "open-file":
		return c.submit(captypes.Action{Operation: operation, Kind: c.kind, ID: c.id, Content: c.openPath()})
	case "resource", "prompt":
		return c.fetchItem()
	case "stage-context":
		return c.addToChat()
	case "snapshot", "connect", "disconnect", "refresh-tools", "sign-in", "sign-out", "cancel":
		return c.submit(captypes.Action{Operation: operation, Kind: c.kind, ID: c.id})
	}
	return c.changed()
}

// fieldChanged applies a switch of the overview at once and keeps an editor's
// dependent fields together.
func (c *capabilityCatalog) fieldChanged(field string) ui.EventResult {
	draft := c.model.capabilityDraft
	switch {
	case c.factsPage():
		return c.applyFact(field)
	case c.edit == webRouteEditor && field == webRouteAccount:
		if selected := draft.Field(webRouteAccount).Value.String(); selected != c.webRouteAccount {
			draft.SetValue(webRouteModel, ui.StringValue(""))
			c.webRouteAccount = selected
			c.model.syncWebRouteAccount()
			c.model.syncWebRouteModel()
		}
		result := c.changed()
		result.Cmd = c.prefetchWebRouteModels()
		return result
	case c.edit != "" && draft != nil && slices.Contains([]string{"transport", "auth", "kind", "grant-effect"}, field):
		c.form.SetForm(editorView(draft), "", "")
	}
	c.actions()
	return c.changed()
}

func (c *capabilityCatalog) dirty() bool {
	return c.model.capabilityDraft != nil && !reflect.DeepEqual(c.baseline, formDraftBytes(c.model.capabilityDraft))
}

// back leaves one level: the editor, the open resource, the review, then the
// item. Unfinished input asks first.
func (c *capabilityCatalog) back() ui.EventResult {
	var cancel tea.Cmd
	switch {
	case !c.inItem():
		return ui.EventResult{}
	case c.dirty():
		return c.owner.requestPrompt(PromptMsg{Kind: PromptDiscardEditor})
	case c.edit != "":
		c.leaveEditor()
	case c.item != "":
		c.item = ""
		c.openPage(c.detailPage)
		c.owner.focusID(c.items.ID())
	case c.detailPage == pageReview && !c.acquisitionReturnToStore:
		c.acquisition = nil
		c.openPage(pageOverview)
		c.focusContent()
	default:
		if p := c.pendingHere(); p != nil && p.Operation == "details" {
			msg := CapabilityRequestMsg{Target: c.model, Supersedes: c.model.capabilitySequence}
			delete(c.model.capabilityRequests, msg.Supersedes)
			delete(c.requests, msg.Supersedes)
			c.model.capabilityPending = nil
			cancel = func() tea.Msg { return msg }
		}
		c.leaveItem()
	}
	c.actions()
	result := c.changed()
	result.Cmd = cancel
	return result
}

// leaveEditor closes the editor without its changes and shows the page below.
func (c *capabilityCatalog) leaveEditor() {
	c.closeEditor()
	c.setMessage("", ui.ColorMuted)
	if !c.detail {
		c.leaveItem()
		return
	}
	c.openPage(c.detailPage)
	if c.collection() {
		c.owner.focusID(c.items.ID())
	} else {
		c.focusContent()
	}
}

// leaveItem returns to the collection at the same row, search and scroll.
func (c *capabilityCatalog) leaveItem() {
	if c.detail {
		c.saveListState()
	}
	c.closeEditor()
	c.id, c.detail, c.detailPage, c.item, c.acquisition, c.facts = "", false, "", "", nil, nil
	c.restoreFilter()
	c.syncRows()
	c.owner.focusID(c.rowsID())
}

func (c *capabilityCatalog) closeEditor() {
	c.edit = ""
	c.facts = nil
	if c.model.capabilityDraft != nil {
		c.model.capabilityDraft.Reset()
	}
	c.model.capabilityDraft = nil
	c.baseline = nil
}

func (c *capabilityCatalog) viewKey() string {
	key := string(c.kind) + "/catalog"
	if c.detail {
		key = string(c.kind) + "/" + c.id + "/" + c.detailPage
	}
	if c.item != "" {
		key += "/" + c.item
	}
	return key
}

func (c *capabilityCatalog) saveListState() {
	key := c.viewKey()
	state := c.views[key]
	switch {
	case c.item != "" || c.edit != "":
		return
	case c.collection():
		state.query = c.filter.Value()
		if row, ok := c.items.Selected(); ok {
			state.selected = row.ID
		}
		state.offset = c.items.Scroll().Offset()
	case c.detail:
		return
	default:
		state.query = c.filter.Value()
		if entry, ok := c.selectedEntry(); ok {
			state.selected = entry.ID
		}
		state.offset = c.table.Scroll().Offset()
		if state.show == showBrowse {
			state.offset = c.store.Scroll().Offset()
		}
	}
	c.views[key] = state
}

func (c *capabilityCatalog) restoreFilter() { c.filter.SetValue(c.views[c.viewKey()].query) }

// setQuery starts a changed search at its first result.
func (c *capabilityCatalog) setQuery(query string) {
	key := c.viewKey()
	state := c.views[key]
	state.query, state.selected, state.offset = query, "", 0
	c.views[key] = state
	if c.filter.Value() != query {
		c.filter.SetValue(query)
	}
	c.setMessage("", ui.ColorMuted)
	switch {
	case c.collection():
		c.syncItems()
		c.items.ResetResults()
	case c.browsing():
		c.syncRows()
		c.store.Scroll().ScrollTo(0)
		c.searchArmed = true
	default:
		c.syncRows()
		c.table.ResetResults()
	}
	c.actions()
}

func (c *capabilityCatalog) switchKind(kind captypes.Kind) {
	if kind == c.kind {
		return
	}
	c.saveListState()
	c.closeEditor()
	c.kind, c.id, c.detail, c.detailPage, c.item, c.acquisition = kind, "", false, "", "", nil
	c.setMessage("", ui.ColorMuted)
	c.restoreFilter()
	c.syncRows()
}

func (c *capabilityCatalog) syncModel() {
	if c.model == c.owner.model {
		return
	}
	c.model = c.owner.model
	c.document.invalidate()
	c.document.active = nil // a reply to the previous model cannot reach this one
	c.id, c.edit, c.detail, c.detailPage, c.item, c.acquisition, c.facts = "", "", false, "", "", nil, nil
	c.clearCaches()
	c.resultSeen, c.seen = 0, 0
	c.setMessage("", ui.ColorMuted)
	c.restoreFilter()
	c.syncRows()
}

// OpenCapabilities opens the capability catalog at a kind, query and entry.
func (s *WorkspaceSettingsSurface) OpenCapabilities(kind captypes.Kind, query, id string) ui.EventResult {
	return s.openCapabilityNavigation(capabilityNavigation{kind: kind, query: query, id: id})
}

func (s *WorkspaceSettingsSurface) openCapabilityNavigation(next capabilityNavigation) ui.EventResult {
	if s.model.accountEditorDirty() || s.capCatalog.dirty() || s.agents.dirty() {
		return s.requestPrompt(PromptMsg{Kind: PromptDiscardEditor, nextOpen: &next})
	}
	if s.agents.draft != nil {
		s.agents.closeDraft()
	}
	if s.model.accountEditor != nil {
		s.model.cancelAccountEdit()
	}
	s.model.SelectPage(CapabilityPage(next.kind))
	c := s.capCatalog
	c.syncModel()
	c.closeEditor()
	c.switchKind(next.kind)
	c.id, c.detail, c.detailPage, c.item, c.acquisition = "", false, "", "", nil
	state := c.views[c.viewKey()]
	state.query = next.query
	c.views[c.viewKey()] = state
	c.restoreFilter()
	c.syncRows()
	if next.id != "" {
		c.openItem(next.id, mapDefault(next.page, pageOverview))
	}
	s.refreshForm()
	c.focusContent()
	return c.submit(captypes.Action{Operation: "snapshot", Kind: next.kind})
}

func mapState(condition bool, first, second string) string {
	if condition {
		return first
	}
	return second
}

func mapDefault(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}
