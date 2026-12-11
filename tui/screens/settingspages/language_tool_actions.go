package settingspages

import (
	"fmt"
	"reflect"

	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
	"crude/types/insight"
	"crude/types/setting"
)

// LanguageToolActionsMsg identifies a row or the workspace menu in Settings.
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
	if !s.lspServersOpen() || c.inDetail() || m != msg.Target || m.locked() {
		return nil
	}
	if msg.ToolID == "" {
		return s.workspaceServerActions(apply)
	}
	tool, ok := c.rows[msg.ToolID]
	if !ok {
		return nil
	}
	item := func(label string, do func() ui.EventResult) ui.ContextMenuItem {
		return ui.ContextMenuItem{Label: label, Action: func() {
			if s.model == m && s.lspServersOpen() && !c.inDetail() && !m.locked() && reflect.DeepEqual(c.rows[tool.id], tool) {
				apply(do())
			}
		}}
	}
	var items []ui.ContextMenuItem
	for _, action := range c.runtimeActions(tool) {
		items = append(items, item(action.label, func() ui.EventResult { return c.controlResult(action.request) }))
	}
	sections := []ui.ContextMenuSection{}
	if len(items) != 0 {
		sections = append(sections, ui.ContextMenuSection{Items: items})
	}
	items = []ui.ContextMenuItem{item("Open details", func() ui.EventResult { return c.openToolRow(tool, "overview") })}
	if m.Scope() == setting.ScopeWorkspace && tool.runtimeKey() != "" {
		items = append(items, item("Set start priority…", func() ui.EventResult {
			result := c.openToolRow(tool, "overview")
			if c.form.FocusField("server-priority") {
				c.owner.focusID(c.form.ID())
			}
			return result
		}))
	}
	for _, action := range c.toolActions(tool) {
		items = append(items, item(action.label, func() ui.EventResult { return c.applyToolAction(tool, action.id) }))
	}
	sections = append(sections, ui.ContextMenuSection{Items: items})
	return &ui.ContextMenuState{Title: tool.name, Sections: sections}
}

type toolAction struct{ id, label string }

func (c *lspCatalog) toolActions(tool languageToolRow) []toolAction {
	var actions []toolAction
	if len(tool.servers) == 1 {
		server := tool.servers[0]
		actions = append(actions, toolAction{"edit", "Edit configuration"})
		if !server.builtin {
			actions = append(actions, toolAction{"remove", c.removeConfigurationLabel(server.id)})
		}
	} else if len(tool.servers) > 1 {
		actions = append(actions, toolAction{"edit", "Edit language configurations"})
	}
	var on, off bool
	for _, server := range tool.servers {
		on, off = on || server.cfg.Enabled, off || !server.cfg.Enabled
	}
	suffix := " configuration"
	if len(tool.servers) > 1 {
		suffix = " all configured languages"
	}
	if off {
		actions = append(actions, toolAction{"enable", "Enable" + suffix})
	}
	if on {
		actions = append(actions, toolAction{"disable", "Disable" + suffix})
	}
	if tool.managed != nil && c.model().codeTools.service != nil && !c.model().codeTools.busy {
		actions = append(actions, toolAction{"review", "Review removal…"})
	}
	return actions
}

func (c *lspCatalog) applyToolAction(tool languageToolRow, id string) ui.EventResult {
	for _, action := range c.toolActions(tool) {
		if action.id != id {
			continue
		}
		switch id {
		case "edit":
			if len(tool.servers) == 1 {
				c.begin(tool.servers[0].id)
			} else {
				return c.openToolRow(tool, "launch")
			}
		case "remove":
			if c.detail != nil {
				c.backTool()
			}
			c.removeConfiguration(tool.servers[0].id)
		case "enable", "disable":
			c.setEnabled(tool.servers, id == "enable")
			if c.detail != nil {
				c.refreshOpenTool()
			}
		case "review":
			c.openToolRow(tool, "overview")
			return c.owner.handleCodeToolsAction(ui.Action{ID: "settings.code-tools.remove"})
		}
	}
	return c.changed()
}

type runtimeAction struct {
	label   string
	request insight.LSPServerControl
}

func (c *lspCatalog) runtimeActions(tool languageToolRow) []runtimeAction {
	m := c.model()
	var start, restart, stop []insight.LSPServerTarget
	instances := c.instances(tool)
	for _, server := range instances {
		target := insight.LSPServerTarget{ID: server.ID, InstanceID: server.InstanceID}
		switch server.Status {
		case "Stopping":
		case "Stopped", "Idle", "Not started":
			start = append(start, target)
		default:
			if server.Connected || server.Starting || server.Status == "Waiting for slot" || server.Error != "" {
				restart, stop = append(restart, target), append(stop, target)
			} else {
				start = append(start, target)
			}
		}
	}
	var actions []runtimeAction
	plan := m.codeTools.inventory.Project
	if len(instances) == 0 && len(tool.servers) != 0 && tool.runtimeKey() != "" && plan.Generation != 0 && plan.State == insight.AssemblyReady {
		for _, language := range plan.Languages {
			if language.Status != insight.ToolReady {
				continue
			}
			matches := func() bool {
				if tool.managed != nil || tool.external != nil {
					return sameServerProgram(language.Executable, tool.runtimeKey())
				}
				return language.Command == tool.command
			}
			if matches() {
				actions = append(actions, runtimeAction{"Start", insight.LSPServerControl{Action: "start", Tool: tool.runtimeKey(), AssemblyGeneration: plan.Generation}})
				break
			}
		}
	}
	for _, candidate := range []struct {
		label, action string
		targets       []insight.LSPServerTarget
	}{{"Start", "start", start}, {"Stop", "stop", stop}, {"Restart", "restart", restart}} {
		if len(candidate.targets) != 0 {
			actions = append(actions, runtimeAction{candidate.label, insight.LSPServerControl{Action: candidate.action, Targets: candidate.targets}})
		}
	}
	return actions
}

func (c *lspCatalog) controlResult(request insight.LSPServerControl) ui.EventResult {
	msg := LanguageServerControlMsg{Target: c.model(), Request: request}
	return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return msg }}
}

func (s *WorkspaceSettingsSurface) openServerLimit() ui.EventResult {
	msg := NavigateMsg{Target: s.model, Page: "code-intelligence", Field: "max-servers"}
	return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return msg }}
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

// LanguageWorkspaceActionsBounds finds the collection button that opens the menu.
func (s *WorkspaceSettingsSurface) LanguageWorkspaceActionsBounds(host *ui.Host) (ui.Rect, bool) {
	if host == nil || !s.lspServersOpen() || s.lsp.inDetail() {
		return ui.Rect{}, false
	}
	r, ok := host.ScreenRect(s.lsp.bar.ID())
	button, shown := s.lsp.bar.ButtonBounds("lsp.workspace.menu")
	if !ok || !shown || button.Empty() {
		return ui.Rect{}, false
	}
	return ui.Rect{X: r.X + button.X, Y: r.Y + button.Y, W: button.W, H: button.H}, true
}

func (s *WorkspaceSettingsSurface) workspaceServerActions(apply func(ui.EventResult)) *ui.ContextMenuState {
	c, m := s.lsp, s.model
	dispatch := func(action func() ui.EventResult) func() {
		return func() {
			if s.model == m && s.lspServersOpen() && !c.inDetail() && !m.locked() {
				apply(action())
			}
		}
	}
	var runtime []ui.ContextMenuItem
	for _, action := range []runtimeAction{
		{label: "Start all", request: insight.LSPServerControl{Action: "start", All: true}},
		{label: "Stop all", request: insight.LSPServerControl{Action: "stop", All: true}},
		{label: "Restart all", request: insight.LSPServerControl{Action: "restart", All: true}},
	} {
		runtime = append(runtime, ui.ContextMenuItem{Label: action.label, Action: dispatch(func() ui.EventResult { return c.controlResult(action.request) })})
	}
	sections := []ui.ContextMenuSection{{Items: runtime}}
	if service := m.codeTools.service; service != nil && len(m.codeTools.inventory.Tools) != 0 {
		sections = append(sections, ui.ContextMenuSection{Items: []ui.ContextMenuItem{{Label: "Review unused tools…", Disabled: m.codeTools.busy,
			Action: dispatch(func() ui.EventResult {
				return s.handleCodeToolsAction(ui.Action{ID: "settings.code-tools.remove-unused"})
			})}}})
	}
	return &ui.ContextMenuState{Title: "Workspace servers", Sections: sections}
}
