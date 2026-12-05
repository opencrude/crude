package settingspages

import (
	"fmt"
	"reflect"

	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
	"crude/types/setting"
)

// LanguageToolActionsMsg identifies a row in one Settings draft.
type LanguageToolActionsMsg struct {
	Target *Model
	ToolID string
}

// LanguageToolsTableBounds returns the mounted collection's host-local bounds.
func (s *WorkspaceSettingsSurface) LanguageToolsTableBounds(host *ui.Host) (ui.Rect, bool) {
	if host == nil || !s.lspServersOpen() || s.lsp.inDetail() {
		return ui.Rect{}, false
	}
	return host.ScreenRect(s.lsp.table.ID())
}

// LanguageToolAt resolves a row hit without changing the table selection.
func (s *WorkspaceSettingsSurface) LanguageToolAt(host *ui.Host, x, y int) (LanguageToolActionsMsg, bool) {
	r, ok := s.LanguageToolsTableBounds(host)
	if !ok || !r.Contains(x, y) {
		return LanguageToolActionsMsg{}, false
	}
	row, ok := s.lsp.table.ItemAtRow(y - r.Y)
	return LanguageToolActionsMsg{Target: s.model, ToolID: row.ID}, ok
}

// LanguageToolActions builds a native menu for the exact row. Configuration
// changes stay in this draft; installation removal uses the managed review.
func (s *WorkspaceSettingsSurface) LanguageToolActions(msg LanguageToolActionsMsg, apply func(ui.EventResult)) *ui.ContextMenuState {
	m, c := s.model, s.lsp
	if !s.lspServersOpen() || c.inDetail() || m != msg.Target || m.Saving() {
		return nil
	}
	tool, ok := c.rows[msg.ToolID]
	if !ok {
		return nil
	}
	item := func(label string, do func() ui.EventResult) ui.ContextMenuItem {
		return ui.ContextMenuItem{Label: label, Action: func() {
			if s.model == m && s.lspServersOpen() && !c.inDetail() && !m.Saving() && reflect.DeepEqual(c.rows[tool.id], tool) {
				apply(do())
			}
		}}
	}
	items := []ui.ContextMenuItem{item("Open details", func() ui.EventResult { return c.openToolRow(tool, "overview") })}
	if len(tool.servers) == 1 {
		server := tool.servers[0]
		items = append(items, item("Edit configuration", func() ui.EventResult {
			c.begin(server.id)
			return c.changed()
		}))
		if !server.builtin {
			action := item(c.removeConfigurationLabel(server.id), func() ui.EventResult {
				c.removeConfiguration(server.id)
				return c.changed()
			})
			action.Detail = "Save to apply"
			items = append(items, action)
		}
	} else if len(tool.servers) > 1 {
		items = append(items, item("Edit language configurations", func() ui.EventResult { return c.openToolRow(tool, "launch") }))
	}
	var on, off bool
	for _, server := range tool.servers {
		on, off = on || server.cfg.Enabled, off || !server.cfg.Enabled
	}
	for _, toggle := range []struct {
		label         string
		show, enabled bool
	}{{"Enable", off, true}, {"Disable", on, false}} {
		if !toggle.show {
			continue
		}
		label := toggle.label + " configuration"
		if len(tool.servers) > 1 {
			label = toggle.label + " all configured languages"
		}
		action := item(label, func() ui.EventResult {
			c.setEnabled(tool.servers, toggle.enabled)
			return c.changed()
		})
		action.Detail = "Save to apply"
		items = append(items, action)
	}
	if tool.managed != nil && m.codeTools.service != nil {
		action := item("Review removal…", func() ui.EventResult {
			if m.codeTools.busy {
				return c.changed()
			}
			c.openToolRow(tool, "overview")
			return s.handleCodeToolsAction(ui.Action{ID: "settings.code-tools.remove"})
		})
		action.Detail, action.Disabled = "Installation", m.codeTools.busy
		items = append(items, action)
	}
	sections := []ui.ContextMenuSection{{Items: items}}
	if len(tool.instances(m.lspHealth)) > 0 {
		control := func(label, action string) ui.ContextMenuItem {
			return item(label, func() ui.EventResult {
				msg := LanguageServerControlMsg{Action: action}
				for _, server := range tool.instances(m.lspHealth) {
					msg.IDs = append(msg.IDs, server.ID)
				}
				result := c.changed()
				if len(msg.IDs) != 0 {
					result.Cmd = func() tea.Msg { return msg }
				}
				return result
			})
		}
		sections = append(sections, ui.ContextMenuSection{Items: []ui.ContextMenuItem{control("Restart servers", "restart"), control("Stop servers", "stop")}})
	}
	collection := []ui.ContextMenuItem{item(c.serverLimitCaption(), s.openServerLimit)}
	if len(m.lspHealth) > 0 {
		collection = append(collection, item("Restart all servers", func() ui.EventResult {
			return c.HandleAction(ui.EventContext{}, ui.Action{ID: "lsp.server.restart-all"})
		}))
	}
	sections = append(sections, ui.ContextMenuSection{Items: collection})
	return &ui.ContextMenuState{Title: tool.name, Sections: sections}
}

func (s *WorkspaceSettingsSurface) openServerLimit() ui.EventResult {
	result := s.openCategory(catLSP)
	if s.model.SelectedCategory() == catLSP {
		s.form.FocusField("max-servers")
		s.FocusForm()
		result.Invalidate |= ui.InvalidateFocus
	}
	return result
}

func (c *lspCatalog) serverLimitCaption() string {
	limit := parseOpt(c.model().value(catLSP, "max-servers"), setting.DefaultLSP().MaxServers)
	return fmt.Sprintf("Server limit: %d", limit)
}

func (c *lspCatalog) setEnabled(servers []lspServer, enabled bool) {
	c.mutate(func(m *Model) {
		for _, server := range servers {
			// Store the switch without freezing any catalog command defaults.
			cfg := m.lspLanguages[server.id]
			if !server.builtin {
				cfg = server.cfg
			}
			cfg.Enabled = enabled
			m.lspLanguages[server.id] = cfg
		}
	})
}

func (c *lspCatalog) inheritsConfiguration(id string) bool {
	m := c.model()
	_, inherited := m.appDefaults.LSP.Languages[id]
	return inherited && m.Scope() == setting.ScopeWorkspace
}

func (c *lspCatalog) removeConfigurationLabel(id string) string {
	if c.inheritsConfiguration(id) {
		return "Use application configuration"
	}
	return "Remove configuration"
}

func (c *lspCatalog) removeConfiguration(id string) {
	c.mutate(func(m *Model) {
		delete(m.lspLanguages, id)
		if parent, inherited := m.appDefaults.LSP.Languages[id]; inherited && m.Scope() == setting.ScopeWorkspace {
			m.lspLanguages[id] = parent
			m.resetWorkspacePath("lsp", "languages", id)
		}
	})
}
