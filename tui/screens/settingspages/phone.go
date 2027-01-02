package settingspages

import (
	"fmt"
	"slices"
	"strings"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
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
	if form := s.ActiveForm(); form != nil && len(form.FieldStates()) > 0 && !s.Busy() {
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
		s.accountRule.Layout(ctx, ui.Rect{})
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
		for _, child := range []ui.Component{c.filter, c.searchRule, c.table, c.listScroll, c.toolFilter} {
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
	c.searchRule.Layout(ctx, ui.Rect{})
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
	c.scope.chips(ctx, body.Y, r.W)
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

// phoneCommands keeps the one command that the open page is about in view. The
// others are in the app bar's menu, which also has Back.
func (c *capabilityCatalog) phoneCommands(buttons []ui.ActionBarButton) []ui.ActionBarButton {
	buttons = slices.DeleteFunc(buttons, func(b ui.ActionBarButton) bool { return b.Action == "settings.capability.back" })
	if c.edit != "" {
		return buttons
	}
	lead := slices.IndexFunc(buttons, func(b ui.ActionBarButton) bool {
		return b.Action == "settings.capability.cancel" || b.Variant == ui.VariantPrimary && b.Enabled
	})
	if lead < 0 && len(buttons) == 1 && buttons[0].Variant != ui.VariantDanger {
		return buttons
	}
	if lead < 0 {
		c.owner.phoneMenu = append(c.owner.phoneMenu[:0], buttons...)
		return nil
	}
	return c.owner.listCommands(append([]ui.ActionBarButton{buttons[lead]}, slices.Delete(slices.Clone(buttons), lead, lead+1)...))
}

// paintPhoneCard paints one line of a search result: its name with Install
// when it is not installed yet, then what it is. A tap on the card opens it.
func (c *capabilityCatalog) paintPhoneCard(buf *surface.CellBuffer, x, y, width int, card storeCard, localRow int, tokens *ui.TokenSet) {
	bg, room := tokens.Color(pageSurface), width
	if localRow > 0 {
		c.paintCardLine(buf, x, y, room, card, localRow, bg, tokens)
		tokens.OffsetLine(buf, x, y, x+room, ui.LeadNote)
		return
	}
	if button := c.storeButton(card.entry, width); button.W > 0 {
		button.Paint(buf, x, y, tokens, bg, ui.StateDefault)
		room = max(0, room-button.W-1)
	}
	buf.WriteString(x, y, rendering.TruncateVisual(card.lines[0], room, "…"), tokens.Color(ui.ColorFg), bg, cell.AttrBold)
	tokens.OffsetLine(buf, x, y, x+room, ui.LeadTitle)
}

// PhoneFiltersMsg asks the shell to open the filters of the page's list
// (PhoneFilters) as a sheet.
type PhoneFiltersMsg struct{ Page *WorkspaceSettingsSurface }

// PhoneFilters are the settings of the search results behind its filter icon.
// Each opens more choices and says the current one.
func (s *WorkspaceSettingsSurface) PhoneFilters() []ui.ActionBarButton {
	if !s.finger || !s.capabilitiesOpen() || !s.capCatalog.browsing() {
		return nil
	}
	return s.capCatalog.phoneFilters()
}

func (c *capabilityCatalog) phoneFilters() []ui.ActionBarButton {
	state := c.views[c.viewKey()]
	choice := func(label, value, operation string, on bool) ui.ActionBarButton {
		return ui.ActionBarButton{Label: label + ": " + value, Action: "settings.capability." + operation, Enabled: true, On: on}
	}
	return []ui.ActionBarButton{
		choice("Source", c.sourceFilterLabel(state.source), "filter-source", state.source != ""),
		choice("Sort by", storeSortLabel(state.sort), "filter-sort", false),
	}
}

// layoutPhoneList places the search, the Installed or Browse choice and the
// rows of the collection.
func (c *capabilityCatalog) layoutPhoneList(ctx ui.LayoutContext, r ui.Rect) {
	var filters []*ui.Button
	if c.browsing() {
		on := 0
		for _, filter := range c.phoneFilters() {
			if filter.On {
				on++
			}
		}
		c.phoneFilter.SetIcon(ui.FilterIcon, on)
		filters = append(filters, c.phoneFilter)
		c.placed = append(c.placed, c.phoneFilter)
	}
	c.placed = append(c.placed, c.filter)
	body := ui.Rect{W: r.W, H: r.H}
	body.Y, body.H = c.owner.phoneList(ctx, body, c.filter, c.bar, filters...)
	if c.kind != kindSource {
		c.scope.chips(ctx, body.Y, r.W)
		c.placed = append(c.placed, c.installed, c.browse)
		body.Y, body.H = body.Y+ui.PhoneTargetRows, max(0, body.H-ui.PhoneTargetRows)
	}
	if c.searching() {
		c.searchRule.SetActive(true)
		c.place(ctx, c.searchRule, ui.Rect{Y: body.Y, W: r.W, H: 1})
	}
	if text, _ := c.notice(); text != "" && body.H > 2*ui.PhoneTargetRows {
		body.H -= 2
		c.status = ui.Rect{Y: body.Y + body.H, W: r.W, H: 1}
	}
	if !c.browsing() {
		if c.tableW != 0 || !c.touchRows {
			// The second line of a row has every column of the wide table.
			c.tableW = 0
			c.syncRows()
		}
		c.scrolledTable(ctx, c.table, c.tableScroll, body)
		return
	}
	body.Y, body.H = body.Y+1, max(0, body.H-1)
	c.measureCards(ctx, r.W)
	c.scrolled(ctx, c.store, c.storeScroll, body, 0, false)
	if strings.TrimSpace(c.filter.Value()) == "" {
		c.layoutIdeas(ctx, body)
	}
}
