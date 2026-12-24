package settingspages

import (
	"fmt"
	"strings"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
	captypes "crude/types/capability"
	"crude/types/setting"
)

// A settings page on a phone (ui.LayoutContext.Phone) is a native settings
// screen. The app bar has its title, Back and a menu (PhoneTitle, PhoneMenu),
// so the page itself starts with its content: a form of touch rows, or a
// search bar over a list. A list shows one command, its floating button. Its
// other commands are in the menu, and commands on a row are in the row's own
// menu.

// phonePage reports pages that layoutPhone places. The Remote access pages
// place their own tabs, pairing code and previews.
func (s *WorkspaceSettingsSurface) phonePage(ctx ui.LayoutContext) bool {
	return ctx.Phone() && !s.windowed && !s.remoteAdmin()
}

// PhoneTitle is the page's name in the app bar.
func (s *WorkspaceSettingsSurface) PhoneTitle() string {
	if s.finder != nil {
		return "Find a setting"
	}
	if parts := s.paneTitleParts(); len(parts) > 0 {
		return parts[len(parts)-1]
	}
	return s.pageName()
}

// PhoneMenu lists the page's commands that a phone keeps in the app bar's
// menu. HandleAction runs them.
func (s *WorkspaceSettingsSurface) PhoneMenu() []ui.ActionBarButton {
	if s.finder != nil || s.model == nil {
		return nil
	}
	menu := append([]ui.ActionBarButton(nil), s.phoneMenu...)
	if form := s.activeForm(); form != nil && len(form.FieldStates()) > 0 && !s.Busy() {
		menu = append(menu, ui.ActionBarButton{Label: "Find a setting", Action: "settings.find", Enabled: true})
	}
	if s.showReset() {
		menu = append(menu, ui.ActionBarButton{Label: s.resetLabel(), Action: "settings.reset", Enabled: true})
	}
	return menu
}

// listCommands divides the commands of a list page. A desktop shows them
// all. A phone shows the first one and keeps the others for PhoneMenu.
func (s *WorkspaceSettingsSurface) listCommands(buttons []ui.ActionBarButton) []ui.ActionBarButton {
	if !s.finger || len(buttons) == 0 {
		return buttons
	}
	s.phoneMenu = append(s.phoneMenu[:0], buttons[1:]...)
	return buttons[:1]
}

// shortPageRows is the most rows of a page too short for a blank row below
// its actions.
const shortPageRows = 16

// layoutPhone places the page. Rows of a form and of a list bring their own
// space, so nothing here adds gaps between them.
func (s *WorkspaceSettingsSurface) layoutPhone(ctx ui.LayoutContext, r ui.Rect) {
	x, w := ui.PhoneMargin, max(1, r.W-2*ui.PhoneMargin)
	hidden := []ui.Component{s.backButton, s.breadcrumb, s.categoriesLink, s.findLink, s.reset, s.groupLink, s.clearLink,
		s.remote.tabs, s.remote.table, s.remote.search, s.remote.actions, s.remote.scroll}
	for _, c := range hidden {
		c.Layout(ctx, ui.Rect{})
	}
	s.contentRect, s.statusRect = ui.Rect{X: x, W: w, H: r.H}, ui.Rect{}
	if s.finder != nil {
		s.finder.layoutPhone(ctx, s.contentRect, s.tokens)
		return
	}
	top := 0
	if n := s.selectionCount(); n > 0 {
		label := fmt.Sprintf("Actions for %d", n)
		s.groupLink.SetLabel(label)
		s.groupLink.Layout(ctx, ui.Rect{X: x, Y: 1, W: min(rendering.VisibleWidth(label), w-7), H: 1})
		s.clearLink.Layout(ctx, ui.Rect{X: x + w - 5, Y: 1, W: 5, H: 1})
		top = 2
	} else if lines, _ := s.phoneHeader(w); len(lines) > 0 {
		top = len(lines) + 1
	}
	bottom := max(top, r.H-bottomPad)
	footer := s.footer()
	barY, barH := 0, 0
	if footer.bar != nil {
		pad := bottomPad
		if r.H <= shortPageRows {
			pad = 0 // keep the content above the actions
		}
		barH = min(max(0, r.H-top-pad), footer.bar.HeightAt(ctx, w, r.H))
		barY = r.H - pad - barH
		bottom = max(top, barY-1)
	}
	if footer.notice != "" && !s.hasLocalActions() && bottom-1 > top {
		// The notice follows the content, with a gap before the actions.
		bottom--
		s.statusRect = ui.Rect{X: x, Y: bottom, W: w, H: 1}
	}
	s.form.SetFillWidth(false)

	body := ui.Rect{X: x, Y: top, W: w, H: bottom - top}
	s.layoutPhoneCatalogs(ctx, body)
	formOpen := s.formPageOpen()
	if s.accountsOpen() && s.model.accountEditor == nil {
		s.accountEditorBar.Layout(ctx, ui.Rect{})
		body.Y, body.H = s.phoneList(ctx, body, s.accountFilter, s.accountAdd)
		if footer.notice != "" && body.H > 1 {
			body.H--
			s.statusRect = ui.Rect{X: x, Y: body.Y + body.H, W: w, H: 1}
		}
		s.accounts.Layout(ctx, body)
		s.phoneScrollbar(ctx, s.accountScroll, body)
		for _, bar := range []*ui.ActionBar{s.accountBar, s.accountMoreBar} {
			bar.Layout(ctx, ui.Rect{}) // these act on a row: its menu has them
		}
	}
	// A catalog may have rebuilt its decision bar.
	if footer = s.footer(); footer.bar != nil {
		footer.bar.Layout(ctx, ui.Rect{X: x - footer.origin.X, Y: barY - footer.origin.Y, W: w, H: barH})
	}
	if !formOpen {
		s.form.Layout(ctx, ui.Rect{})
		s.formScroll.Layout(ctx, ui.Rect{})
		return
	}
	if s.authBarShown() {
		authH := s.accountAuthBar.HeightAt(ctx, w, r.H)
		room := max(1, body.H-authH-1)
		s.form.Prepare(ctx)
		formH := s.form.PreferredHeightAtWidth(w, room)
		s.accountAuthBar.Layout(ctx, ui.Rect{X: x, Y: body.Y + formH + 1, W: w, H: authH})
		body.H = room
	} else {
		s.accountAuthBar.Layout(ctx, ui.Rect{})
	}
	s.form.Layout(ctx, body)
	s.phoneScrollbar(ctx, s.formScroll, body)
}

func (s *WorkspaceSettingsSurface) layoutPhoneCatalogs(ctx ui.LayoutContext, body ui.Rect) {
	for _, c := range []struct {
		open    bool
		catalog ui.Component
	}{{s.agentsOpen(), s.agents}, {s.capabilitiesOpen(), s.capCatalog}, {s.lspServersOpen(), s.lsp}} {
		if c.open {
			c.catalog.Layout(ctx, body)
		} else {
			c.catalog.Layout(ctx, ui.Rect{})
		}
	}
}

// phoneList places the search bar and the command of a list in r, and
// returns the rows between them for the list.
func (s *WorkspaceSettingsSurface) phoneList(ctx ui.LayoutContext, r ui.Rect, search ui.Component, bar *ui.ActionBar, filters ...*ui.Button) (y, h int) {
	y = r.Y + 1
	ui.LayoutSearchRow(ctx, ui.Rect{X: r.X, Y: y, W: r.W, H: min(ui.PhoneTargetRows, r.H)}, search, filters...)
	y += ui.PhoneTargetRows + 1 // a row of the list brings the second blank row
	bottom := r.Y + bar.LayoutFloating(ctx, r, ui.AddIcon.ForFont(s.tokens.NerdFont()))
	return y, max(0, bottom-y)
}

// phoneScrollbar shows the position of a list or form at the screen's edge,
// in the margin beside it.
func (s *WorkspaceSettingsSurface) phoneScrollbar(ctx ui.LayoutContext, bar *ui.ScrollbarControl, body ui.Rect) {
	if bar.Needed() {
		bar.Layout(ctx, ui.Rect{X: body.X + body.W + ui.PhoneMargin - 1, Y: body.Y, W: 1, H: body.H})
	} else {
		bar.Layout(ctx, ui.Rect{})
	}
}

// phoneHeaderLines is the most lines of text above a page.
const phoneHeaderLines = 3

// phoneHeader is the text above a page, wrapped at width: what needs
// attention or what the page is about, else the workspace whose values the
// page changes.
func (s *WorkspaceSettingsSurface) phoneHeader(width int) ([]string, ui.SemanticColor) {
	line, ink := s.headerLine()
	if line == "" && s.model.Scope() == setting.ScopeWorkspace {
		line, ink = s.scopeLabel(), ui.ColorMuted
	}
	if line == "" {
		return nil, ink
	}
	lines := rendering.WordWrap(line, max(1, width))
	if len(lines) > phoneHeaderLines {
		lines = append(lines[:phoneHeaderLines-1], strings.Join(lines[phoneHeaderLines-1:], " "))
	}
	return lines, ink
}

func (s *WorkspaceSettingsSurface) paintPhoneHeader(buf *surface.CellBuffer, ox, oy int, bg cell.Color) {
	if s.selectionCount() > 0 {
		return
	}
	lines, ink := s.phoneHeader(s.contentRect.W)
	for i, line := range lines {
		buf.WriteString(ox+s.contentRect.X, oy+1+i, rendering.TruncateVisual(line, s.contentRect.W, "…"), s.tokens.Color(ink), bg, 0)
	}
}

// layoutPhone places the search bar over its results. Back is in the app bar.
func (f *pageFinder) layoutPhone(ctx ui.LayoutContext, r ui.Rect, tokens *ui.TokenSet) {
	f.query.SetTokens(tokens)
	f.list.SetTokens(tokens)
	f.scroll.SetTokens(tokens)
	f.back.Layout(ctx, ui.Rect{})
	f.query.Layout(ctx, ui.Rect{X: r.X, Y: 1, W: r.W, H: ui.PhoneTargetRows})
	top := 1 + ui.PhoneTargetRows
	f.list.Layout(ctx, ui.Rect{X: r.X - 1, Y: top, W: r.W + 2, H: max(1, r.H-top)})
	if f.scroll.Needed() {
		f.scroll.Layout(ctx, ui.Rect{X: r.X + r.W + ui.PhoneMargin - 1, Y: top, W: 1, H: max(1, r.H-top)})
	} else {
		f.scroll.Layout(ctx, ui.Rect{})
	}
}

// layoutPhoneTabs places the tabs of a page below a blank row. The page gives
// the first one its margin; the row runs from edge to edge.
func layoutPhoneTabs(ctx ui.LayoutContext, tabs *ui.Tabs, width int) {
	tabs.SetRuleFullBleed(true)
	tabs.SetRuleBleed(ui.PhoneMargin, width+2*ui.PhoneMargin)
	tabs.Layout(ctx, ui.Rect{Y: 1, W: width, H: ui.StripHeight})
}

func (c *agentCatalog) layoutPhone(ctx ui.LayoutContext, r ui.Rect) {
	c.more.Layout(ctx, ui.Rect{})
	body := ui.Rect{W: r.W, H: r.H}
	if c.draft != nil {
		for _, child := range []ui.Component{c.filter, c.table, c.listScroll, c.toolFilter} {
			child.Layout(ctx, ui.Rect{})
		}
		// A blank row: the tabs do not touch the app bar.
		layoutPhoneTabs(ctx, c.tabs, r.W)
		body.Y = 1 + ui.StripHeight
		if c.page == "tools" && c.roleIndex != catMemory && c.roleIndex != catAutoReviewPolicy {
			c.toolFilter.Layout(ctx, ui.Rect{Y: body.Y + 1, W: r.W, H: ui.PhoneTargetRows})
			body.Y += 1 + ui.PhoneTargetRows
		}
		body.H = max(1, r.H-body.Y)
		c.form.Layout(ctx, body)
		c.owner.phoneScrollbar(ctx, c.formScroll, body)
		return
	}
	for _, child := range []ui.Component{c.toolFilter, c.tabs, c.form, c.formScroll} {
		child.Layout(ctx, ui.Rect{})
	}
	// The second line of a row has the agent's account and model.
	if cols := []ui.TableColumn{{ID: "name", Label: "Agent"}, {ID: "account", Label: "Account"}, {ID: "model", Label: "Model"}}; len(c.table.Columns()) != len(cols) {
		c.table.SetColumns(cols)
	}
	body.Y, body.H = c.owner.phoneList(ctx, body, c.filter, c.bar)
	if c.collectionSummary() != "" {
		body.H-- // Paint writes it above the gap before the command
	}
	c.table.Layout(ctx, body)
	c.owner.phoneScrollbar(ctx, c.listScroll, body)
}

func (c *lspCatalog) layoutPhone(ctx ui.LayoutContext, r ui.Rect) {
	body := ui.Rect{W: r.W, H: r.H}
	if c.inDetail() {
		for _, child := range []ui.Component{c.filter, c.project, c.installed, c.all, c.rule, c.table, c.listScroll} {
			child.Layout(ctx, ui.Rect{})
		}
		c.form.Layout(ctx, body)
		c.owner.phoneScrollbar(ctx, c.formScroll, body)
		return
	}
	c.form.Layout(ctx, ui.Rect{})
	c.formScroll.Layout(ctx, ui.Rect{})
	if c.compact || len(c.table.Columns()) != len(c.columns(false)) {
		// The second line of a row has every column of the wide table.
		c.compact = false
		c.table.SetColumns(c.columns(false))
		c.refreshRows()
	}
	c.rebuildBar()
	body.Y, body.H = c.owner.phoneList(ctx, body, c.filter, c.bar)
	// The scope is a row of chips under the search bar.
	x := 0
	for _, scope := range c.scopes() {
		chipW := scope.Measure(ctx, ui.Loose(r.W, 1)).W
		scope.Layout(ctx, ui.Rect{X: x, Y: body.Y, W: chipW, H: ui.PhoneTargetRows})
		x += chipW + 1
	}
	body.Y, body.H = body.Y+ui.PhoneTargetRows, max(0, body.H-ui.PhoneTargetRows)
	c.rule.SetActive(c.loading())
	if c.loading() {
		c.rule.Layout(ctx, ui.Rect{Y: body.Y, W: r.W, H: 1})
	} else {
		c.rule.Layout(ctx, ui.Rect{})
	}
	if text, _ := c.collectionStatus(); text != "" && body.H > ui.PhoneTargetRows {
		body.H -= 2
		c.status = ui.Rect{Y: body.Y + body.H, W: r.W, H: 1}
	}
	c.table.Layout(ctx, body)
	c.owner.phoneScrollbar(ctx, c.listScroll, body)
}

// phoneStore reports the page that browses skills, connections or sources.
func (catalog *capabilityCatalog) phoneStore() bool {
	return catalog.owner.finger && catalog.edit == "" && !catalog.detail
}

// layoutPhoneDetail places the pages of one skill or connection: the tabs, a
// search bar over a list, or the text on the page's own surface. The caller
// already hid the parts of the other capability pages.
func (catalog *capabilityCatalog) layoutPhoneDetail(ctx ui.LayoutContext, r ui.Rect) {
	catalog.more.Layout(ctx, ui.Rect{})
	for _, bar := range catalog.extraBars {
		bar.Layout(ctx, ui.Rect{})
	}
	catalog.statusY = -1
	layoutPhoneTabs(ctx, catalog.tabs, r.W)
	body := ui.Rect{Y: 2 + ui.StripHeight, W: r.W}
	body.H = max(0, r.H-body.Y)
	catalog.reader.SetBackgroundColor(catalog.tokens.Color(pageSurface))
	if !catalog.detailCollection() {
		catalog.layoutDetail(ctx, body.Y, body.H)
		return
	}
	catalog.filter.SetPlaceholder(catalog.detailSearchLabel())
	catalog.filter.Layout(ctx, ui.Rect{Y: body.Y, W: r.W, H: min(ui.PhoneTargetRows, body.H)})
	body.Y, body.H = body.Y+ui.PhoneTargetRows, max(0, body.H-ui.PhoneTargetRows)
	// The list takes what its rows need, at most half the page; the rest is
	// for the text about the selected row.
	list := min(body.H/2, max(2, len(catalog.browse.Rows()))*ui.PhoneTargetRows)
	table := ui.Rect{Y: body.Y, W: r.W, H: list}
	catalog.browse.Layout(ctx, table)
	catalog.owner.phoneScrollbar(ctx, catalog.browseScroll, table)
	catalog.layoutDetailBody(ctx, ui.Rect{Y: body.Y + list + 1, W: r.W, H: max(0, body.H-list-1)})
}

// paintPhoneCard paints one line of a skill, connection or source: its name
// with Install when it is not installed yet, then what it is. A tap on the
// card opens it. The check boxes come with a selection, which starts in the
// card's menu.
func (catalog *capabilityCatalog) paintPhoneCard(buffer *surface.CellBuffer, x, y, width int, entry captypes.Entry, localRow int, tokens *ui.TokenSet) {
	bg := tokens.Color(pageSurface)
	marked := catalog.store.marks.Has(entry.ID)
	if marked {
		bg = tokens.Color(ui.ColorSelection)
		ui.FillRect(buffer, 0, 0, ui.Rect{X: x, Y: y, W: width, H: 1}, cell.BlankCell(bg))
	}
	left, room := x, width
	if catalog.store.marks.Count() > 0 {
		if localRow == 0 {
			role := ui.ColorMuted
			if marked {
				role = ui.ColorAccent
			}
			ui.RowCheckbox{W: ui.CheckboxWidth, H: 1, Checked: marked}.Paint(buffer, x, y, tokens, bg, role, ui.StateDefault)
		}
		left, room = x+ui.CheckboxWidth+1, max(0, width-ui.CheckboxWidth-1)
	}
	if localRow == 0 {
		button := catalog.storeButton(entry, width)
		if button.W > 0 {
			button.Paint(buffer, x, y, tokens, bg, ui.StateDefault)
			room = max(0, room-button.W-1)
		}
		buffer.WriteString(left, y, rendering.TruncateVisual(entry.Name, room, "…"), tokens.Color(ui.ColorFg), bg, cell.AttrBold)
		ui.LeadTitle(buffer, left, y, left+room)
		return
	}
	catalog.paintCardLine(buffer, left, y, room, entry, localRow-1, bg, tokens)
	ui.LeadNote(buffer, left, y, left+room)
}

// cardHeight is the height of a card with the space below it. A card is as
// tall as its text, so the space between two cards is always the same.
func (catalog *capabilityCatalog) cardHeight(entry captypes.Entry) int {
	gap := 1
	if catalog.owner.finger {
		gap = ui.PhoneGroupGap
	}
	return 1 + len(catalog.cardLines(entry, max(1, catalog.cardW))) + gap
}

// measureCards sizes the cards for text of width columns.
func (catalog *capabilityCatalog) measureCards(width int) {
	if catalog.cardW == width {
		return
	}
	catalog.cardW = width
	for i, item := range catalog.store.Items() {
		if entry, ok := item.Payload.(captypes.Entry); ok {
			item.Height = catalog.cardHeight(entry)
			catalog.store.UpdateItem(i, item)
		}
	}
}

// cardLines are the lines under a card's name: at most three.
func (catalog *capabilityCatalog) cardLines(entry captypes.Entry, width int) []string {
	const wrapped = 2 // rows for the description
	wrap := func(text string) []string {
		lines := rendering.WordWrap(strings.Join(strings.Fields(text), " "), max(1, width))
		if len(lines) > wrapped {
			lines = append(lines[:wrapped-1], strings.Join(lines[wrapped-1:], " "))
		}
		return lines
	}
	if catalog.kind == "source" {
		facts := []string{catalog.sourceCoverage(entry.Transport)}
		if entry.State == "disabled" {
			facts = []string{"Off", facts[0]}
		}
		return []string{strings.Join(facts, " · "), entry.Path}
	}
	return append([]string{catalog.storeEntryMeta(entry)}, wrap(mapDefault(entry.Reason, entry.Description))...)
}

// PhoneFiltersMsg asks the shell to open the filters of the page's list
// (PhoneFilters) as a sheet.
type PhoneFiltersMsg struct{ Page *WorkspaceSettingsSurface }

// PhoneFilters are the settings of the list behind its filter icon. A row
// that opens more choices says the current one.
func (s *WorkspaceSettingsSurface) PhoneFilters() []ui.ActionBarButton {
	if !s.capabilitiesOpen() || !s.capCatalog.phoneStore() {
		return nil
	}
	return s.capCatalog.phoneFilters()
}

func (catalog *capabilityCatalog) phoneFilters() []ui.ActionBarButton {
	state := catalog.views[catalog.viewKey()]
	choice := func(label, value, action string, on bool) ui.ActionBarButton {
		return ui.ActionBarButton{Label: label + ": " + value, Action: "settings.capability." + action, Enabled: true, On: on}
	}
	if catalog.kind == "source" {
		return []ui.ActionBarButton{choice("Type", storeFilterLabel(state.entryType), "filter-type", state.entryType != "")}
	}
	return []ui.ActionBarButton{
		{Label: "Installed only", Action: "settings.capability.installed-only", Enabled: true, On: state.show == "installed"},
		choice("Source", catalog.sourceFilterLabel(state.source), "filter-source", state.source != ""),
		choice("Sort by", storeFilterLabel(state.sort), "filter-sort", false),
	}
}

// layoutPhoneStore places the search row and the results. The
// caller already hid the parts of the other capability pages.
func (catalog *capabilityCatalog) layoutPhoneStore(ctx ui.LayoutContext, r ui.Rect) {
	catalog.syncStoreFilters(nil, catalog.views[catalog.viewKey()])
	on := 0
	for _, filter := range catalog.phoneFilters() {
		if filter.On {
			on++
		}
	}
	catalog.phoneFilter.SetIcon(ui.FilterIcon, on)
	body := ui.Rect{W: r.W, H: r.H}
	body.Y, body.H = catalog.owner.phoneList(ctx, body, catalog.filter, catalog.bar, catalog.phoneFilter)
	for _, c := range []ui.Component{catalog.more, catalog.installed, catalog.storeFilters} {
		c.Layout(ctx, ui.Rect{})
	}
	for _, bar := range catalog.extraBars {
		bar.Layout(ctx, ui.Rect{})
	}
	catalog.searchRule.SetActive(catalog.searching())
	if catalog.searching() {
		catalog.searchRule.Layout(ctx, ui.Rect{Y: body.Y, W: r.W, H: 1})
	} else {
		catalog.searchRule.Layout(ctx, ui.Rect{})
	}
	// The results speak for themselves; the line is for progress and errors.
	catalog.statusY = -1
	if catalog.statusText() != "" && body.H > 2*ui.PhoneTargetRows {
		body.H--
		catalog.statusY = body.Y + body.H
	}
	body.Y, body.H = body.Y+1, max(0, body.H-1)
	catalog.measureCards(r.W)
	catalog.store.Layout(ctx, body)
	catalog.storeScroll.SetPointerTargetSize(ui.ScrollbarWidth)
	catalog.owner.phoneScrollbar(ctx, catalog.storeScroll, body)
}
