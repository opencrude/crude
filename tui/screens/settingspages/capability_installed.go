package settingspages

import (
	"fmt"
	"slices"
	"strings"

	"crude/text/textsearch"
	"crude/tui/rendering"
	"crude/tui/ui"
	captypes "crude/types/capability"
	"crude/types/setting"
)

// installedEntries are the registrations of the page's kind, by name.
func (c *capabilityCatalog) installedEntries() []captypes.Entry {
	m := c.model
	var entries []captypes.Entry
	if c.kind == kindSource {
		for id, source := range m.capabilities.Sources {
			entries = append(entries, captypes.Entry{ID: id, Kind: c.kind, Name: mapDefault(source.Name, id), Path: source.Location, State: mapState(source.Disabled, "disabled", "enabled"), Origin: source.Scope, Installed: true, Transport: source.Kind, Version: source.Revision})
		}
	} else {
		for _, entry := range m.capabilitySnapshot.Entries {
			if entry.Kind == c.kind && (m.capabilityScope() != captypes.ScopeApplication || entry.Origin != captypes.ScopeWorkspace) {
				entries = append(entries, entry)
			}
		}
		if len(entries) == 0 {
			entries = c.savedEntries()
		}
	}
	slices.SortFunc(entries, func(a, b captypes.Entry) int {
		if order := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); order != 0 {
			return order
		}
		return strings.Compare(a.ID, b.ID)
	})
	return entries
}

// savedEntries lists the saved registrations until the core has looked at
// them for the first time.
func (c *capabilityCatalog) savedEntries() []captypes.Entry {
	var entries []captypes.Entry
	switch c.kind {
	case captypes.KindSkill:
		for id, skill := range c.model.capabilities.Skills {
			entries = append(entries, captypes.Entry{ID: id, Name: mapDefault(skill.Name, id), Kind: c.kind, Source: skill.Source, State: mapState(skill.Disabled, "disabled", "available"), Mode: skill.Mode, Origin: skill.Scope, Path: skill.Path, Version: skill.Version, Managed: skill.Managed, Installed: true})
		}
	case captypes.KindMCP:
		for id, connection := range c.model.capabilities.Connections {
			entries = append(entries, captypes.Entry{ID: id, Name: mapDefault(connection.Name, id), Kind: c.kind, Source: connection.Source, State: mapState(connection.Disabled, "disabled", "not started"), Origin: connection.Scope, Version: connection.Version, Installed: true, Transport: connection.Transport, PackageType: connection.PackageType, Repository: connection.RepositoryURL, Website: connection.WebsiteURL})
		}
	}
	return entries
}

// syncRows projects the collection that the page lists.
func (c *capabilityCatalog) syncRows() {
	if c.model == nil || c.inItem() {
		return
	}
	key := c.viewKey()
	state := c.views[key]
	state.show, state.sort = mapDefault(state.show, showInstalled), mapDefault(state.sort, "relevance")
	c.views[key] = state
	if c.kind != kindSource {
		c.scope.check(map[string]*scopeFilter{showInstalled: c.installed, showBrowse: c.browse}[state.show])
	}
	switch c.kind {
	case captypes.KindSkill:
		c.filter.SetPlaceholder("Search skills")
	case captypes.KindMCP:
		c.filter.SetPlaceholder("Search servers")
	default:
		c.filter.SetPlaceholder("Search sources")
	}
	if c.browsing() {
		c.syncStore(state)
	} else {
		c.syncTable(state)
	}
	c.seen = c.model.capabilityRevision
	c.actions()
}

func (c *capabilityCatalog) syncTable(state capabilityListState) {
	match := textsearch.CompileFilter(strings.TrimSpace(state.query))
	var rows []ui.TableRow
	for _, entry := range c.installedEntries() {
		cells := c.installedCells(entry)
		fields := []string{entry.ID, entry.Publisher, entry.Description, entry.Path, entry.Repository, entry.Website}
		for _, cell := range cells {
			fields = append(fields, cell.Text)
		}
		if match.MatchRow(fields...) {
			rows = append(rows, ui.TableRow{ID: entry.ID, Payload: entry, Cells: cells})
		}
	}
	c.touchRows = c.owner.finger
	columns := c.installedColumns()
	if c.tableW > 0 {
		columns = c.fitColumns(columns, rows, c.tableW-ui.ScrollbarWidth-1)
	}
	c.table.SetColumns(columns)
	c.table.SetRows(rows)
	c.caption.width = 0
	c.restoreRow(c.table, state)
}

func (c *capabilityCatalog) restoreRow(table *ui.Table, state capabilityListState) {
	if state.selected == "" {
		return
	}
	for i, row := range table.Rows() {
		if row.ID == state.selected {
			table.SelectIndex(i)
			table.Scroll().ScrollTo(state.offset)
			return
		}
	}
}

// originColumn tells the choices of this workspace from those that every
// workspace shares.
const originColumn = "Set in"

func (c *capabilityCatalog) installedColumns() []ui.TableColumn {
	var labels []string
	switch c.kind {
	case captypes.KindSkill:
		labels = []string{"Skill", "Use", "Source"}
	case captypes.KindMCP:
		labels = []string{"Server", "Status", "Tools", "Runs on"}
	default:
		labels = []string{"Source", "Use", "Finds"}
	}
	if c.model.Scope() == setting.ScopeWorkspace {
		labels = append(labels, originColumn)
	}
	columns := make([]ui.TableColumn, len(labels))
	for i, label := range labels {
		columns[i] = ui.TableColumn{ID: strings.ToLower(label), Label: label}
	}
	return columns
}

func (c *capabilityCatalog) installedCells(entry captypes.Entry) []ui.TableCell {
	standing := c.standing(entry)
	muted := func(text string) ui.TableCell { return ui.TableCell{Text: text, Role: ui.ColorMuted} }
	cells := []ui.TableCell{{Text: entry.Name}, {Text: standing.Word, Role: standingInk(standing)}}
	switch c.kind {
	case captypes.KindSkill:
		cells = append(cells, muted(c.sourceName(entry)))
	case captypes.KindMCP:
		tools := c.toolCount(entry.ID)
		if c.owner.finger && tools != "" {
			tools += mapState(tools == "1", " tool", " tools") // a phone has no headings
		}
		cells = append(cells, muted(tools), muted(runsOn(entry)))
	default:
		cells = append(cells, muted(sourceFinds(entry.Transport)))
	}
	if c.model.Scope() == setting.ScopeWorkspace {
		cells = append(cells, muted(mapState(entry.Origin == captypes.ScopeWorkspace, "Workspace", "Application")))
	}
	return cells
}

// fitColumns leaves out whole columns until the others fit width, so a narrow
// page never cuts every row. The name and its state always stay, and what a
// column said is on the item's own page.
func (c *capabilityCatalog) fitColumns(columns []ui.TableColumn, rows []ui.TableRow, width int) []ui.TableColumn {
	const longName = 32 // a longer name does not cost the others their columns
	widths := make([]int, len(columns))
	total := ui.CheckboxWidth(c.tokens) + 1 + tableGap*(len(columns)-1)
	for i, column := range columns {
		widths[i] = rendering.VisibleWidth(column.Label)
		for _, row := range rows {
			widths[i] = max(widths[i], rendering.VisibleWidth(row.Cells[i].Text))
		}
		if i == 0 {
			widths[i] = min(widths[i], longName)
		}
		total += widths[i]
	}
	for total > width && len(columns) > 2 {
		drop := len(columns) - 1
		if columns[drop].Label == originColumn && drop > 2 {
			drop--
		}
		total -= widths[drop] + tableGap
		columns, widths = slices.Delete(columns, drop, drop+1), slices.Delete(widths, drop, drop+1)
		for i := range rows {
			rows[i].Cells = slices.Delete(rows[i].Cells, drop, drop+1)
		}
	}
	return columns
}

func (c *capabilityCatalog) standing(entry captypes.Entry) captypes.Standing {
	if c.kind == kindSource {
		return captypes.Standing{Word: mapState(entry.State == "disabled", "Off", "On")}
	}
	return captypes.StandingOf(entry)
}

func standingInk(standing captypes.Standing) ui.SemanticColor {
	switch {
	case standing.Attention:
		return ui.ColorWarning
	case standing.Failed:
		return ui.ColorError
	case standing.Live:
		return ui.ColorSuccess
	}
	return ui.ColorMuted
}

// sourceName says where an item comes from.
func (c *capabilityCatalog) sourceName(entry captypes.Entry) string {
	switch {
	case entry.Transport == captypes.TransportBuiltin:
		return "Built into Crude"
	case entry.Source == "":
		return "Added by you"
	}
	return mapDefault(c.model.capabilities.Sources[entry.Source].Name, entry.Source)
}

// runsOn says where the program of a server is.
func runsOn(entry captypes.Entry) string {
	switch {
	case entry.Transport == captypes.TransportBuiltin:
		return "Built in"
	case entry.PackageType != "" || entry.Transport == "local package" || entry.Transport == "stdio":
		return "This computer"
	}
	return "Online"
}

func sourceFinds(kind string) string {
	if kind == "registry" {
		return "Servers"
	}
	return "Skills"
}

// toolCount is the number of tools a server offered, and how many are on when
// some are off. It is empty before the first connection.
func (c *capabilityCatalog) toolCount(id string) string {
	names := c.toolNames(id)
	on := 0
	for _, name := range names {
		if !c.model.capabilities.Connections[id].Grants[name].Disabled {
			on++
		}
	}
	switch {
	case len(names) == 0:
		return ""
	case on < len(names):
		return fmt.Sprintf("%d of %d", on, len(names))
	}
	return fmt.Sprint(len(names))
}

// toolNames are the names that a server gives its tools.
func (c *capabilityCatalog) toolNames(id string) []string {
	var names []string
	for _, state := range c.model.capabilitySnapshot.Connections {
		if state.ID == id {
			for _, tool := range state.Tools {
				names = append(names, tool.OriginalName)
			}
		}
	}
	if connection := c.model.capabilities.Connections[id]; len(names) == 0 && connection.IsBuiltin() {
		builtin, _ := captypes.Builtin(connection.Command)
		names = builtin.Tools
	}
	return names
}

func (c *capabilityCatalog) selectedEntry() (captypes.Entry, bool) {
	if c.browsing() {
		item, ok := c.store.Selected()
		if !ok {
			return captypes.Entry{}, false
		}
		card, ok := item.Payload.(storeCard)
		return card.entry, ok
	}
	row, ok := c.table.Selected()
	if !ok {
		return captypes.Entry{}, false
	}
	entry, ok := row.Payload.(captypes.Entry)
	return entry, ok
}

func (c *capabilityCatalog) emptyInstalled() (title, body string) {
	if c.filter.Value() != "" {
		if c.kind == kindSource {
			return "No matches", "Clear the search to see every source."
		}
		return "No matches", "Choose Browse to look for it in your sources."
	}
	switch c.kind {
	case captypes.KindSkill:
		return "No skills yet", "A skill teaches agents a task. Choose Browse to find one, or make your own."
	case captypes.KindMCP:
		return "No servers yet", "A server gives agents tools, such as a browser or a database. Choose Browse to find one."
	}
	return "No sources yet", "Skills and MCP search the sources that you add."
}

// turnedOff reports a registration that agents cannot use.
func (c *capabilityCatalog) turnedOff(id string) bool {
	switch c.kind {
	case captypes.KindSkill:
		skill := c.model.capabilities.Skills[id]
		return skill.Disabled || skill.Mode == "disabled"
	case captypes.KindMCP:
		return c.model.capabilities.Connections[id].Disabled
	}
	return c.model.capabilities.Sources[id].Disabled
}

// builtin reports a registration that comes with Crude. It can be off, but it
// cannot be removed.
func (c *capabilityCatalog) builtin(id string) bool {
	switch c.kind {
	case captypes.KindMCP:
		return c.model.capabilities.Connections[id].IsBuiltin()
	case kindSource:
		return c.model.capabilities.Sources[id].Builtin
	}
	return false
}

// itemRowActions adds the commands of installed rows to their menu. A command
// for several rows acts on those it applies to.
func (c *capabilityCatalog) itemRowActions(rows []ui.TableRow, add addRowAction, flush func()) {
	var off, on []captypes.Action
	for _, row := range rows {
		action := captypes.Action{Operation: "disable", Kind: c.kind, ID: row.ID}
		if c.turnedOff(row.ID) {
			action.Operation = "enable"
			off = append(off, action)
		} else {
			on = append(on, action)
		}
	}
	if len(rows) == 1 {
		id := rows[0].ID
		run := func(label, operation string) {
			add(label, func() ui.EventResult {
				c.selectRow(id)
				return c.operate(operation, nil)
			})
		}
		run(mapState(c.kind == kindSource, "Edit source", "Open details"), "inspect")
		if c.kind == captypes.KindMCP {
			entry, _ := rows[0].Payload.(captypes.Entry)
			if step := c.nextStep(entry); step.operation != "" && step.operation != "edit" {
				run(step.label, step.operation)
			}
			if entry.State == "connected" {
				run("Disconnect", "disconnect")
			}
			run(mapState(c.builtin(id), "Provider keys", "Edit connection"), "edit")
		}
		flush()
	}
	if len(off) > 0 {
		add("Turn on", func() ui.EventResult { return c.submit(off...) })
	}
	if len(on) > 0 {
		add("Turn off", func() ui.EventResult { return c.submit(on...) })
	}
}

// removalRowActions adds the command that removes installed rows.
func (c *capabilityCatalog) removalRowActions(rows []ui.TableRow, add addRowAction) {
	var remove, inherit []string
	for _, row := range rows {
		switch {
		case c.inherited(row.ID):
			inherit = append(inherit, row.ID)
		case c.removable(row.ID):
			remove = append(remove, row.ID)
		}
	}
	noun := map[captypes.Kind]string{captypes.KindSkill: "skill", captypes.KindMCP: "server", kindSource: "source"}[c.kind]
	if len(inherit) > 0 {
		add("Use Application settings…", func() ui.EventResult { return c.requestRemoval("reset-inherited", inherit) })
	}
	if len(remove) > 0 {
		add(countLabel("Remove "+noun+"…", "Remove %d "+noun+"s…", len(remove)), func() ui.EventResult { return c.requestRemoval("remove", remove) })
	}
}

func (c *capabilityCatalog) selectRow(id string) {
	for i, row := range c.table.Rows() {
		if row.ID == id {
			c.table.SelectIndex(i)
			return
		}
	}
}

// setIn reports where the choices for an item are saved, and whether the
// Application Settings also have that item.
func (c *capabilityCatalog) setIn(id string) (scope captypes.Scope, shared bool) {
	m := c.model
	switch c.kind {
	case captypes.KindSkill:
		scope = m.capabilities.Skills[id].Scope
		_, shared = m.appDefaults.Capabilities.Skills[id]
	case captypes.KindMCP:
		scope = m.capabilities.Connections[id].Scope
		_, shared = m.appDefaults.Capabilities.Connections[id]
	default:
		scope = m.capabilities.Sources[id].Scope
		_, shared = m.appDefaults.Capabilities.Sources[id]
	}
	return scope, shared
}

// inherited reports a workspace choice that covers an Application one.
func (c *capabilityCatalog) inherited(id string) bool {
	scope, shared := c.setIn(id)
	return c.model.capabilityScope() == captypes.ScopeWorkspace && shared && scope == captypes.ScopeWorkspace
}

// removable reports an item that this scope can remove. A workspace turns an
// Application item off instead: once hidden, nothing could show it again.
func (c *capabilityCatalog) removable(id string) bool {
	scope, _ := c.setIn(id)
	return !c.builtin(id) && !c.inherited(id) && (c.model.capabilityScope() != captypes.ScopeWorkspace || scope == captypes.ScopeWorkspace)
}
