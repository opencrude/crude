package settingspages

import (
	"fmt"
	"maps"
	"reflect"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
	"crude/types/insight"
	"crude/types/setting"
)

const rowMenuAction = "settings.row-menu"

// RowMenuMsg identifies the resource under the pointer or keyboard cursor.
type RowMenuMsg struct {
	Target   *Model
	Control  ui.ComponentID
	ID, View string
	// Group is set when "Actions for N" asked for the menu. The menu then
	// opens below that link, not beside a row.
	Group bool
}

// current reports whether msg still names the open page and control.
func (s *WorkspaceSettingsSurface) current(msg RowMenuMsg) bool {
	want := s.rowTarget(msg.ID)
	want.Group = msg.Group
	return msg == want
}

func (s *WorkspaceSettingsSurface) activeTable() *ui.Table {
	switch {
	case s.remoteList():
		return s.remote.table
	case s.accountsOpen() && s.model.accountEditor == nil:
		return s.accounts.table
	case s.agentsOpen() && s.agents.draft == nil:
		return s.agents.table
	case s.lspServersOpen() && !s.lsp.inDetail():
		return s.lsp.table
	case s.capabilitiesOpen() && s.capCatalog.collection():
		return s.capCatalog.items
	case s.capabilitiesOpen() && !s.capCatalog.inItem() && !s.capCatalog.browsing():
		return s.capCatalog.table
	}
	return nil
}

func (s *WorkspaceSettingsSurface) rowTarget(id string) RowMenuMsg {
	msg := RowMenuMsg{Target: s.model, ID: id}
	if s.finder != nil {
		return msg
	}
	if t := s.activeTable(); t != nil {
		msg.Control = t.ID()
		if s.remoteList() {
			msg.View = s.remoteTab()
		}
	}
	if s.capabilitiesOpen() {
		msg.View = s.capCatalog.viewKey()
		if s.capCatalog.browsing() {
			msg.Control = s.capCatalog.store.ID()
		}
	}
	return msg
}
func (s *WorkspaceSettingsSurface) requestRowMenu(id string) ui.EventResult {
	return s.requestMenu(s.rowTarget(id))
}

func (s *WorkspaceSettingsSurface) requestMenu(msg RowMenuMsg) ui.EventResult {
	return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return msg }}
}

// RowAt resolves the painted row without moving the browsing cursor.
func (s *WorkspaceSettingsSurface) RowAt(host *ui.Host, x, y int) (RowMenuMsg, bool) {
	msg := s.rowTarget("")
	if msg.Control == "" || host == nil {
		return msg, false
	}
	r, ok := host.ScreenRect(msg.Control)
	if !ok || !r.Contains(x, y) {
		return msg, false
	}
	if t := s.activeTable(); t != nil {
		row, hit := t.ItemAtRow(y - r.Y)
		msg.ID = row.ID
		return msg, hit
	}
	_, item, line, hit := s.capCatalog.store.rowAt(y - r.Y)
	msg.ID = item.ID
	return msg, hit && line < item.Height-1
}

// RowAnchor locates the control that asked for a touch or keyboard menu:
// the "Actions for N" link, or the row's first cell. The menu opens below
// it, inside the page, never beside the row's far end.
func (s *WorkspaceSettingsSurface) RowAnchor(host *ui.Host, msg RowMenuMsg) (ui.Rect, bool) {
	if host == nil || !s.current(msg) {
		return ui.Rect{}, false
	}
	if msg.Group {
		return host.ScreenRect(s.groupLink.ID())
	}
	r, ok := host.ScreenRect(msg.Control)
	if !ok || r.Empty() {
		return ui.Rect{}, false
	}
	if t := s.activeTable(); t != nil {
		for i, row := range t.Rows() {
			if row.ID == msg.ID {
				if cell, visible := t.CellBounds(i, 0); visible {
					r.X, r.Y = r.X+cell.X, r.Y+cell.Y
					r.W, r.H = max(1, cell.W), 1
				}
				return r, true
			}
		}
	} else if s.capabilitiesOpen() {
		v := s.capCatalog.store
		for i, item := range v.Items() {
			if item.ID == msg.ID {
				r.Y += max(0, min(r.H-1, v.ItemStartRow(i)-v.Scroll().Offset()))
				r.H = 1
				return r, true
			}
		}
	}
	return ui.Rect{}, false
}

// RowMenu uses only display cells for clipboard actions. Never export payloads,
// account IDs, endpoints or credentials. Recheck the page, row and whole group
// before dispatching an action; selection can change while a menu is open.
func (s *WorkspaceSettingsSurface) RowMenu(msg RowMenuMsg, apply func(ui.EventResult), copyText func(string) tea.Cmd) *ui.ContextMenuState {
	if msg.Control == "" || !s.current(msg) || s.Busy() {
		return nil
	}
	table := s.activeTable()
	if table == nil {
		return s.storeMenu(msg, apply, copyText)
	}
	rows := table.ActionRows(msg.ID)
	if len(rows) == 0 || len(rows[0].Cells) == 0 {
		return nil
	}
	menu := &ui.ContextMenuState{Title: rows[0].Cells[0].Text}
	if len(rows) > 1 {
		menu.Title = fmt.Sprintf("%d selected", len(rows))
	}
	valid := func() bool {
		return s.current(msg) && !s.Busy() && reflect.DeepEqual(rows, table.ActionRows(msg.ID))
	}
	var items []ui.ContextMenuItem
	danger := false // the commands added now remove something
	add := func(label string, fn func() ui.EventResult) {
		items = append(items, ui.ContextMenuItem{Label: label, Danger: danger, Action: func() {
			if valid() {
				result := fn()
				if table == s.accounts.table {
					s.syncAccountControls()
				}
				apply(result)
			}
		}})
	}
	flush := func() {
		if len(items) > 0 {
			menu.Sections = append(menu.Sections, ui.ContextMenuSection{Items: items})
			items = nil
		}
	}
	action := func(label, id string) {
		add(label, func() ui.EventResult {
			for i, r := range table.Rows() {
				if r.ID == msg.ID {
					table.SelectIndex(i)
					break
				}
			}
			// The checked rows stay checked. Only the person clears them,
			// or a row leaves when its resource is removed.
			a := ui.Action{ID: id}
			switch table {
			case s.remote.table:
				return s.remoteCatalogAction(a)
			case s.accounts.table:
				s.model.selectAccount(msg.ID)
				s.syncAccountControls()
				return s.HandleAction(ui.EventContext{}, a)
			case s.agents.table:
				return s.agents.HandleAction(ui.EventContext{}, a)
			default:
				return s.capCatalog.HandleAction(ui.EventContext{}, a)
			}
		})
	}
	if len(rows) == 1 {
		switch table {
		case s.remote.table:
			action("Details", "settings.remote.details")
			if s.remoteTab() == "https" {
				add("Copy SHA-256", func() ui.EventResult { return ui.EventResult{Cmd: copyText(msg.ID)} })
			} else {
				add("Copy identity", func() ui.EventResult {
					return ui.EventResult{Cmd: copyText(strings.ReplaceAll(rows[0].Cells[3].Text, " ", ""))}
				})
			}
		case s.accounts.table:
			action("Edit account", "settings.account.edit")
			action("Clone without credentials", "settings.account.clone")
		case s.agents.table:
			action("Edit agent", "agents.edit")
			action("Clone agent", "agents.duplicate")
		case s.capCatalog.items:
			action("Open", "settings.capability.inspect-item")
			if s.capCatalog.detailPage == webSearchPage && s.model.Scope() == setting.ScopeApplication {
				action("Test", "settings.capability.test-route")
			}
		case s.lsp.table:
			tools := s.LanguageToolActions(LanguageToolActionsMsg{Target: msg.Target, ToolID: msg.ID}, apply)
			if tools == nil {
				return nil
			}
			menu = tools
		}
	} else if table == s.lsp.table {
		s.toolGroupActions(rows, add, flush)
	}
	switch table {
	case s.agents.table:
		s.agentGroupActions(rows, add)
	case s.capCatalog.table:
		s.capCatalog.itemRowActions(rows, add, flush)
	case s.capCatalog.items:
		s.capCatalog.toolRowActions(rows, add)
	}
	flush()
	names := make([]string, 0, len(rows))
	lines := make([]string, 0, len(rows))
	for _, row := range rows {
		var cells []string
		for _, c := range row.Cells {
			cells = append(cells, c.Text)
		}
		names = append(names, cells[0])
		lines = append(lines, strings.Join(cells, "\t"))
	}
	add("Copy names", func() ui.EventResult { return ui.EventResult{Cmd: copyText(strings.Join(names, "\n"))} })
	add("Copy rows", func() ui.EventResult { return ui.EventResult{Cmd: copyText(strings.Join(lines, "\n"))} })
	if table == s.capCatalog.table {
		ids := make([]string, len(rows))
		for i, row := range rows {
			ids[i] = row.ID
		}
		add(countLabel("Copy ID", "Copy %d IDs", len(rows)), func() ui.EventResult { return ui.EventResult{Cmd: copyText(strings.Join(ids, "\n"))} })
	}
	flush()
	marks := table.Marks()
	if len(rows) == 1 {
		label := "Select"
		if marks.Has(msg.ID) {
			label = "Deselect"
		}
		add(label, func() ui.EventResult { marks.Toggle(msg.ID); return ui.EventResult{Handled: true} })
		items[len(items)-1].Detail = "Space"
	}
	if marks.Count() < len(table.Rows()) {
		add("Select all", func() ui.EventResult {
			marks.SelectAll(len(table.Rows()), func(i int) string { return table.Rows()[i].ID })
			return ui.EventResult{Handled: true}
		})
		items[len(items)-1].Detail = "Ctrl+A"
	}
	if marks.Count() > 0 {
		add("Clear selection", func() ui.EventResult { marks.Clear(); return ui.EventResult{Handled: true} })
		items[len(items)-1].Detail = "Esc"
	}
	flush()
	danger = true
	if table == s.remote.table && s.remoteTab() == "devices" {
		label := "Remove device…"
		if len(rows) > 1 {
			label = fmt.Sprintf("Remove %d devices…", len(rows))
		}
		add(label, func() ui.EventResult { return s.reviewDeviceRows(rows) })
	}
	// Remove acts on the row, or on every selected row it applies to.
	switch {
	case table == s.capCatalog.table:
		s.capCatalog.removalRowActions(rows, add)
	case table == s.capCatalog.items && len(rows) == 1 && s.capCatalog.detailPage == webSearchPage && s.model.Scope() == setting.ScopeApplication:
		action("Remove method…", "settings.capability.remove-route")
	case table == s.accounts.table && len(rows) == 1 && marks.Count() == 0:
		action("Remove account…", "settings.account.remove")
	case table == s.accounts.table:
		add(countLabel("Remove account…", "Remove %d accounts…", len(rows)), func() ui.EventResult { return s.reviewAccountRows(rows) })
	case table == s.agents.table && len(rows) == 1 && marks.Count() == 0 && strings.HasPrefix(msg.ID, "profile/"):
		action("Remove agent…", "agents.remove")
	case table == s.agents.table:
		profiles := 0
		for _, row := range rows {
			if strings.HasPrefix(row.ID, "profile/") {
				profiles++
			}
		}
		if profiles > 0 {
			add(countLabel("Remove agent…", "Remove %d agents…", profiles), func() ui.EventResult { return s.reviewAgentRows(rows) })
		}
	}
	flush()
	return menu
}

// countLabel names one item, or a count of several.
func countLabel(one, several string, n int) string {
	if n == 1 {
		return one
	}
	return fmt.Sprintf(several, n)
}

type addRowAction func(string, func() ui.EventResult)

// toolGroupActions offers the tool page's actions for every selected row:
// Start, Stop, Restart, Enable, Disable and Delete. Each acts only on the
// tools it applies to and reports one result for the whole selection. The
// selection stays checked; rows that leave the list leave it too.
func (s *WorkspaceSettingsSurface) toolGroupActions(rows []ui.TableRow, add addRowAction, flush func()) {
	c := s.lsp
	var tools []languageToolRow
	for _, r := range rows {
		tool, ok := c.rows[r.ID]
		if !ok {
			return
		}
		tools = append(tools, tool)
	}
	unchanged := func() bool {
		for _, tool := range tools {
			if !reflect.DeepEqual(c.rows[tool.id], tool) {
				return false
			}
		}
		return true
	}
	// applying lists the selected tools that offer the action.
	applying := func(id string) []languageToolRow {
		var out []languageToolRow
		for _, tool := range tools {
			if c.hasToolAction(tool, id) {
				out = append(out, tool)
			}
		}
		return out
	}
	subject := func(acting []languageToolRow) string {
		if len(acting) == 1 {
			return acting[0].name
		}
		return fmt.Sprintf("%d tools", len(acting))
	}
	// partial says how many of the selected tools an action takes when it
	// cannot take all of them.
	partial := func(label string, acting []languageToolRow) string {
		if len(acting) == len(tools) {
			return label
		}
		verb, more := strings.CutSuffix(label, "…")
		label = fmt.Sprintf("%s %d of %d", verb, len(acting), len(tools))
		if more {
			label += "…"
		}
		return label
	}
	for _, action := range []toolAction{{"start", "Start"}, {"stop", "Stop"}, {"restart", "Restart"}} {
		if acting := applying(action.id); len(acting) != 0 {
			add(partial(action.label, acting), func() ui.EventResult {
				if !unchanged() {
					return ui.EventResult{Handled: true}
				}
				var requests []insight.LSPServerControl
				for _, tool := range acting {
					requests = append(requests, c.runtimeRequests(tool, action.id)...)
				}
				return c.controlResult(subject(acting), requests...)
			})
		}
	}
	flush()
	for _, enable := range []bool{true, false} {
		id, label := "disable", "Disable"
		if enable {
			id, label = "enable", "Enable"
		}
		if acting := applying(id); len(acting) != 0 {
			add(partial(label, acting), func() ui.EventResult {
				if !unchanged() {
					return ui.EventResult{Handled: true}
				}
				var servers []lspServer
				for _, tool := range acting {
					servers = append(servers, tool.servers...)
				}
				c.setEnabled(servers, enable)
				return c.reported(c.switchedText(subject(acting), len(acting), enable))
			})
		}
	}
	// Remove and Delete… act on the selected tools they apply to, so a
	// mixed selection never hides them. Remove takes servers you added and
	// catalog suggestions out of the list; Delete… opens one exact review of
	// Crude-installed programs. Other tools stay as they are.
	if acting := applying("remove"); len(acting) != 0 {
		add(partial("Remove", acting), func() ui.EventResult {
			if !unchanged() {
				return ui.EventResult{Handled: true}
			}
			// The removed tools leave the list now, so their checks go too.
			c.table.Marks().Clear()
			text := c.removeTools(acting)
			if skipped := len(tools) - len(acting); skipped == 1 {
				text += " 1 selected tool is an installed program and stays in the list."
			} else if skipped > 1 {
				text += fmt.Sprintf(" %d selected tools are installed programs and stay in the list.", skipped)
			}
			return c.reported(text)
		})
	}
	if acting := applying("uninstall"); len(acting) != 0 {
		add(partial("Delete…", acting), func() ui.EventResult {
			if !unchanged() {
				return ui.EventResult{Handled: true}
			}
			return c.reviewUninstall(acting)
		})
	}
}

// Availability changes apply only to reusable profiles. Built-in roles have
// different ownership and validation, in particular the permission reviewer.
func (s *WorkspaceSettingsSurface) agentGroupActions(rows []ui.TableRow, add addRowAction) {
	profiles := maps.Clone(s.model.agents.AgentProfiles)
	var names []string
	for _, row := range rows {
		name, ok := strings.CutPrefix(row.ID, "profile/")
		if !ok {
			return
		}
		if _, exists := profiles[name]; !exists {
			return
		}
		names = append(names, name)
	}
	for _, enable := range []bool{true, false} {
		label := "Disable agents"
		if enable {
			label = "Enable agents"
		}
		add(label, func() ui.EventResult {
			current := s.model.agents.AgentProfiles
			for _, name := range names {
				if _, exists := current[name]; !exists || !reflect.DeepEqual(current[name], profiles[name]) {
					return ui.EventResult{Handled: true}
				}
			}
			for _, name := range names {
				p := current[name]
				p.Enabled = &enable
				current[name] = p
			}
			s.agents.refreshRows()
			s.model.changed(false)
			return ui.EventResult{Handled: true}
		})
	}
}

func (s *WorkspaceSettingsSurface) activeMarks() *ui.RowMarks {
	if t := s.activeTable(); t != nil {
		return t.Marks()
	}
	if s.capabilitiesOpen() && s.capCatalog.browsing() {
		return s.capCatalog.store.Marks()
	}
	return nil
}

func (s *WorkspaceSettingsSurface) selectionCount() int {
	if marks := s.activeMarks(); marks != nil {
		return marks.Count()
	}
	return 0
}

func (s *WorkspaceSettingsSurface) firstMarked() string {
	marks := s.activeMarks()
	if marks == nil {
		return ""
	}
	if t := s.activeTable(); t != nil {
		for _, r := range t.Rows() {
			if marks.Has(r.ID) {
				return r.ID
			}
		}
	} else {
		for _, item := range s.capCatalog.store.Items() {
			if marks.Has(item.ID) {
				return item.ID
			}
		}
	}
	return ""
}

func (s *WorkspaceSettingsSurface) clearGroup() ui.EventResult {
	if marks := s.activeMarks(); marks != nil {
		marks.Clear()
		s.syncAccountControls()
		if table := s.activeTable(); table != nil {
			s.focusID(table.ID())
		} else {
			s.focusID(s.capCatalog.store.ID())
		}
	}
	return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidateFocus | ui.InvalidatePaint}
}
