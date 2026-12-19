package settingspages

import (
	"fmt"
	"maps"
	"reflect"
	"strings"

	tea "charm.land/bubbletea/v2"
	"crude/tui/ui"
)

const rowMenuAction = "settings.row-menu"

// RowMenuMsg identifies the resource under the pointer or keyboard cursor.
type RowMenuMsg struct {
	Target   *Model
	Control  ui.ComponentID
	ID, View string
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
	case s.capabilitiesOpen() && s.capCatalog.detail && s.capCatalog.edit == "" && s.capCatalog.detailCollection():
		return s.capCatalog.browse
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
		if !s.capCatalog.detail && s.capCatalog.edit == "" && s.capCatalog.choosing == "" {
			msg.Control = s.capCatalog.store.ID()
		}
	}
	return msg
}
func (s *WorkspaceSettingsSurface) requestRowMenu(id string) ui.EventResult {
	msg := s.rowTarget(id)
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

// RowAnchor locates the actual item for a touch or keyboard menu.
func (s *WorkspaceSettingsSurface) RowAnchor(host *ui.Host, msg RowMenuMsg) (ui.Rect, bool) {
	if host == nil || msg != s.rowTarget(msg.ID) {
		return ui.Rect{}, false
	}
	r, ok := host.ScreenRect(msg.Control)
	if !ok || r.Empty() {
		return ui.Rect{}, false
	}
	if t := s.activeTable(); t != nil {
		for i, row := range t.Rows() {
			if row.ID == msg.ID {
				if cell, visible := t.CellBounds(i, 0); visible {
					r.Y += cell.Y
					r.H = 1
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
	if msg.Control == "" || msg != s.rowTarget(msg.ID) || s.Busy() {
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
		return msg == s.rowTarget(msg.ID) && !s.Busy() && reflect.DeepEqual(rows, table.ActionRows(msg.ID))
	}
	var items []ui.ContextMenuItem
	add := func(label string, fn func() ui.EventResult) {
		items = append(items, ui.ContextMenuItem{Label: label, Action: func() {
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
			table.Marks().Clear()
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
		case s.capCatalog.browse:
			action("Open details", "settings.capability.inspect-item")
		case s.lsp.table:
			tools := s.LanguageToolActions(LanguageToolActionsMsg{Target: msg.Target, ToolID: msg.ID}, apply)
			if tools == nil {
				return nil
			}
			menu = tools
		}
	} else if table == s.lsp.table {
		s.toolGroupActions(rows, add)
	}
	if table == s.agents.table {
		s.agentGroupActions(rows, add)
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
	flush()
	marks := table.Marks()
	if len(rows) == 1 {
		label := "Select row"
		if marks.Has(msg.ID) {
			label = "Deselect row"
		}
		add(label, func() ui.EventResult { marks.Toggle(msg.ID); return ui.EventResult{Handled: true} })
	}
	if marks.Count() < len(table.Rows()) {
		add("Select all results", func() ui.EventResult {
			marks.SelectAll(len(table.Rows()), func(i int) string { return table.Rows()[i].ID })
			return ui.EventResult{Handled: true}
		})
	}
	if marks.Count() > 0 {
		add("Clear selection", func() ui.EventResult { marks.Clear(); return ui.EventResult{Handled: true} })
	}
	flush()
	if table == s.remote.table && s.remoteTab() == "devices" {
		label := "Remove device…"
		if len(rows) > 1 {
			label = fmt.Sprintf("Remove %d devices…", len(rows))
		}
		add(label, func() ui.EventResult { return s.reviewDeviceRows(rows) })
	}
	if len(rows) == 1 && marks.Count() == 0 {
		if table == s.accounts.table {
			action("Remove account…", "settings.account.remove")
		}
		if table == s.agents.table && strings.HasPrefix(msg.ID, "profile/") {
			action("Remove agent…", "agents.remove")
		}
	}
	flush()
	return menu
}

type addRowAction func(string, func() ui.EventResult)

func (s *WorkspaceSettingsSurface) toolGroupActions(rows []ui.TableRow, add addRowAction) {
	var servers []lspServer
	var tools []languageToolRow
	for _, r := range rows {
		tool := s.lsp.rows[r.ID]
		if len(tool.servers) == 0 {
			return
		}
		tools = append(tools, tool)
		servers = append(servers, tool.servers...)
	}
	for _, enable := range []bool{true, false} {
		label := "Disable configurations"
		if enable {
			label = "Enable configurations"
		}
		add(label, func() ui.EventResult {
			for _, tool := range tools {
				if !reflect.DeepEqual(s.lsp.rows[tool.id], tool) {
					return ui.EventResult{Handled: true}
				}
			}
			s.lsp.setEnabled(servers, enable)
			s.lsp.table.Marks().Clear()
			return s.lsp.changed()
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
			s.agents.table.Marks().Clear()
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
	if s.capabilitiesOpen() && !s.capCatalog.detail && s.capCatalog.edit == "" && s.capCatalog.choosing == "" {
		return &s.capCatalog.store.marks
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
		for _, r := range s.capCatalog.store.Items() {
			if marks.Has(r.ID) {
				return r.ID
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
