package settingspages

import (
	"fmt"
	"reflect"
	"slices"

	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
	"crude/types/insight"
	"crude/types/setting"
)

// LanguageToolActionsMsg identifies one row of the Language Tools table.
type LanguageToolActionsMsg struct {
	Target *Model
	ToolID string
}

// LanguageToolFeedbackMsg reports the result of an explicit Language Tools
// action. The shell shows the text in its feedback line.
type LanguageToolFeedbackMsg struct {
	Target *Model
	Text   string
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

// LanguageToolActions builds the native menu for the exact row. It offers
// the same explicit actions as the tool page, so the person never has to
// open the page to act. Each action reports its result.
func (s *WorkspaceSettingsSurface) LanguageToolActions(msg LanguageToolActionsMsg, apply func(ui.EventResult)) *ui.ContextMenuState {
	m, c := s.model, s.lsp
	if !s.lspServersOpen() || c.inDetail() || m != msg.Target || m.locked() || msg.ToolID == "" {
		return nil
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
	var runtime, state, navigate []ui.ContextMenuItem
	for _, action := range c.toolActions(tool) {
		entry := item(action.label, func() ui.EventResult { return c.applyToolAction(tool, action.id) })
		switch action.id {
		case "start", "stop", "restart":
			runtime = append(runtime, entry)
		case "edit":
			navigate = append(navigate, entry)
		default:
			entry.Danger = action.id == "remove" || action.id == "uninstall"
			state = append(state, entry)
		}
	}
	navigate = append(navigate, item("Open details", func() ui.EventResult { return c.openToolRow(tool) }))
	var sections []ui.ContextMenuSection
	for _, items := range [][]ui.ContextMenuItem{runtime, state, navigate} {
		if len(items) != 0 {
			sections = append(sections, ui.ContextMenuSection{Items: items})
		}
	}
	return &ui.ContextMenuState{Title: tool.name, Sections: sections}
}

// toolAction is one explicit action on a tool. The row menu, the tool page
// and the joint selection actions use the same identities.
type toolAction struct{ id, label string }

// toolActions lists, in order: Start or Stop by the live state, Restart,
// Enable or Disable, Remove, Delete… and Edit configuration. Remove deletes
// a server you added, or turns a catalog suggestion off and takes it out of
// This project. Delete… opens the exact review that uninstalls a
// Crude-installed program. Crude never deletes a program that it did not
// install.
func (c *lspCatalog) toolActions(tool languageToolRow) []toolAction {
	var actions []toolAction
	for _, runtime := range c.runtimeActions(tool) {
		actions = append(actions, toolAction{runtime.request.Action, runtime.label})
	}
	var on, off bool
	for _, server := range tool.servers {
		on, off = on || server.cfg.Enabled, off || !server.cfg.Enabled
	}
	if off {
		actions = append(actions, toolAction{"enable", "Enable"})
	}
	// A catalog server with no program is only a suggestion. Remove turns
	// it off and takes it out of This project, so Disable would do the same.
	if on && (!tool.catalogOnly() || len(c.instances(tool)) != 0) {
		actions = append(actions, toolAction{"disable", "Disable"})
	}
	if tool.removable() && (on || !tool.catalogOnly()) {
		actions = append(actions, toolAction{"remove", "Remove"})
	}
	if tool.managed != nil && c.model().codeTools.service != nil && !c.model().codeTools.working() {
		actions = append(actions, toolAction{"uninstall", "Delete…"})
	}
	if len(tool.servers) == 1 {
		actions = append(actions, toolAction{"edit", "Edit configuration"})
	}
	return actions
}

// hasToolAction reports whether id currently applies to the tool.
func (c *lspCatalog) hasToolAction(tool languageToolRow, id string) bool {
	return slices.ContainsFunc(c.toolActions(tool), func(action toolAction) bool { return action.id == id })
}

func (c *lspCatalog) applyToolAction(tool languageToolRow, id string) ui.EventResult {
	if !c.hasToolAction(tool, id) {
		return c.changed()
	}
	switch id {
	case "start", "stop", "restart":
		return c.controlResult(tool.name, c.runtimeRequests(tool, id)...)
	case "edit":
		c.begin(tool.servers[0].id)
	case "remove":
		text := c.removeTools([]languageToolRow{tool})
		if c.detail != nil {
			c.backTool()
		}
		return c.reported(text)
	case "enable", "disable":
		c.setEnabled(tool.servers, id == "enable")
		if c.detail != nil {
			c.refreshOpenTool()
		}
		return c.reported(c.switchedText(tool.name, 1, id == "enable"))
	case "uninstall":
		return c.reviewUninstall([]languageToolRow{tool})
	}
	return c.changed()
}

// runtimeRequests returns the tool's control requests for one action.
func (c *lspCatalog) runtimeRequests(tool languageToolRow, action string) []insight.LSPServerControl {
	var requests []insight.LSPServerControl
	for _, runtime := range c.runtimeActions(tool) {
		if runtime.request.Action == action {
			requests = append(requests, runtime.request)
		}
	}
	return requests
}

// catalogOnly reports a catalog suggestion: built-in configurations with no
// program that Crude found.
func (r languageToolRow) catalogOnly() bool {
	if r.managed != nil || r.external != nil || len(r.servers) == 0 {
		return false
	}
	for _, server := range r.servers {
		if !server.builtin {
			return false
		}
	}
	return true
}

// removable reports a server you added, or a catalog suggestion.
func (r languageToolRow) removable() bool {
	return len(r.servers) == 1 && !r.servers[0].builtin || r.catalogOnly()
}

// removeTools deletes the servers you added, turns catalog suggestions off
// and says what changed. Programs stay installed. A server inherited from
// application settings uses that version again.
func (c *lspCatalog) removeTools(tools []languageToolRow) string {
	var ids, names []string
	var suggestions []lspServer
	inherited := 0
	for _, tool := range tools {
		if !tool.removable() {
			continue
		}
		names = append(names, tool.name)
		if tool.catalogOnly() {
			suggestions = append(suggestions, tool.servers...)
			continue
		}
		id := tool.servers[0].id
		if c.inheritsConfiguration(id) {
			inherited++
		}
		ids = append(ids, id)
	}
	for _, id := range ids {
		c.removeConfiguration(id)
	}
	if len(suggestions) != 0 {
		c.setEnabled(suggestions, false)
	}
	subject := fmt.Sprintf("%d tools", len(names))
	if len(names) == 1 {
		subject = names[0]
	}
	switch {
	case len(names) == 0:
		return "Nothing to remove."
	case len(ids) == 1 && inherited == 1 && len(names) == 1:
		return ids[0] + " uses the application configuration again."
	case inherited == len(names):
		return fmt.Sprintf("%d servers use the application configuration again.", len(ids))
	case len(suggestions) == 0:
		return "Removed " + subject + ". Crude did not delete any program."
	case len(names) == 1:
		return "Removed " + subject + ". To use it again, choose All, then Enable."
	default:
		return "Removed " + subject + ". To use them again, choose All, then Enable."
	}
}

// reviewUninstall opens the exact removal review for Crude-installed tools.
// Nothing is deleted until the person confirms the review.
func (c *lspCatalog) reviewUninstall(tools []languageToolRow) ui.EventResult {
	m := c.model()
	var ids []string
	for _, tool := range tools {
		if tool.managed != nil {
			ids = append(ids, tool.managed.ID)
		}
	}
	if len(ids) == 0 || m.codeTools.service == nil {
		return c.changed()
	}
	if m.codeTools.quiet {
		m.cancelCodeTools()
	}
	if len(ids) == 1 && (c.detail == nil || c.detail.id != tools[0].id) {
		c.openToolRow(tools[0])
	}
	result := c.changed()
	result.Cmd = m.beginCodeTools("preview", ids, false)
	c.owner.refreshForm()
	return result
}

// switchedText states the saved switch and where it applies, for one tool or
// for a count of selected tools.
func (c *lspCatalog) switchedText(subject string, count int, enabled bool) string {
	verb, state := "is", "off"
	if count > 1 {
		subject, verb = fmt.Sprintf("%d tools", count), "are"
	}
	if enabled {
		state = "on"
	}
	where := "in application settings"
	if c.model().Scope() == setting.ScopeWorkspace {
		where = "for this workspace"
	}
	return fmt.Sprintf("%s %s %s %s.", subject, verb, state, where)
}

// reported invalidates the page and sends the action's result to the shell.
func (c *lspCatalog) reported(text string) ui.EventResult {
	result := c.changed()
	msg := LanguageToolFeedbackMsg{Target: c.model(), Text: text}
	result.Cmd = func() tea.Msg { return msg }
	return result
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

// controlResult asks the shell to control the exact servers. The shell
// reports the core's answer with the subject: a tool's name or a count.
func (c *lspCatalog) controlResult(subject string, requests ...insight.LSPServerControl) ui.EventResult {
	if len(requests) == 0 {
		return c.changed()
	}
	msg := LanguageServerControlMsg{Target: c.model(), Requests: requests, Subject: subject}
	return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return msg }}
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

func (c *lspCatalog) removeConfiguration(id string) {
	c.mutate(func(m *Model) {
		delete(m.lspLanguages, id)
		if parent, inherited := m.appDefaults.LSP.Languages[id]; inherited && m.Scope() == setting.ScopeWorkspace {
			m.lspLanguages[id] = parent
			m.resetWorkspacePath("lsp", "languages", id)
		}
	})
}
