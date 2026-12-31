package viewmodel

import (
	"cmp"
	"fmt"
	"slices"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/panelchrome"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/screens/shellheader"
	"crude/tui/screens/workspacehub"
	"crude/tui/ui"
	captypes "crude/types/capability"
	"crude/types/setting"
)

const (
	sessionSkills  = "agent.skills"
	sessionServers = "agent.servers"
	workspaceTool  = "workspacehub.tool"
)

// Only observed connections and actual bindings belong here. A catalog
// entry or an enabled session switch is not evidence that a tool ran.
type toolActivity struct {
	servers []string
	skills  map[string][]string
}

func observedTools(s captypes.Snapshot) toolActivity {
	var a toolActivity
	for _, c := range s.Connections {
		if c.State == "connected" && !c.Cached && !c.AuthPending {
			a.servers = append(a.servers, c.ID)
		}
	}
	for _, b := range s.Bindings {
		config, ok := s.Settings.Skills[b.ID]
		if b.Kind != captypes.KindSkill || !ok || config.Disabled || config.Mode == "disabled" || config.Version != "" && b.Version != "" && b.Version != config.Version {
			continue
		}
		if a.skills == nil {
			a.skills = make(map[string][]string)
		}
		a.skills[b.AgentID] = append(a.skills[b.AgentID], b.ID)
	}
	return a
}

func (m *App) skillSegments(id, target string, disabled []string, out []shellheader.Segment) []shellheader.Segment {
	count := 0
	for _, key := range m.capabilities.activity.skills[id] {
		if !slices.Contains(disabled, key) {
			count++
		}
	}
	if count == 0 {
		return out
	}
	return append(out, shellheader.Segment{
		Text: fmt.Sprintf("Skills %d", count), Short: fmt.Sprintf("S%d", count),
		Action: sessionSkills, TargetID: target, Role: ui.ColorSuccess, Priority: 1,
		Tooltip: "Loaded skills · Manage this session",
	})
}

type toolTarget struct {
	kind  captypes.Kind
	scope captypes.Scope
	id    string
}

func (m *App) syncToolPage() {
	if m.hub.screen == nil {
		return
	}
	list, ok := m.hub.screen.Page(workspacehub.TabTools).(*ui.List)
	if !ok {
		return
	}
	a, s := m.capabilities.activity, m.capabilities.snapshot.Settings
	nerd := panelchrome.NerdFont(m.Theme)
	skillIcon, serverIcon := settingsui.PageSkills.Icon(nerd), settingsui.PageMCP.Icon(nerd)
	var rows []ui.ListItem
	for _, id := range a.servers {
		c := s.Connections[id]
		rows = append(rows, ui.ListItem{ID: "server/" + id, Icon: serverIcon, Label: cmp.Or(c.Name, id), Detail: "MCP · Connected", Payload: toolTarget{captypes.KindMCP, c.Scope, id}, Command: true})
	}
	for agent, skills := range a.skills {
		owner := m.ws.SessionForAgent(agent)
		if owner == nil || owner.Settings == nil {
			continue
		}
		for _, id := range skills {
			if slices.Contains(owner.Settings.Effective.SessionDisabledCapabilities, id) {
				continue
			}
			c := s.Skills[id]
			rows = append(rows, ui.ListItem{ID: "skill/" + agent + "/" + id, Icon: skillIcon, Label: cmp.Or(c.Name, id), Detail: "Skill · " + m.agentLabel(m.ws.AgentMgr().Node(agent)), Payload: toolTarget{captypes.KindSkill, c.Scope, id}, Command: true})
		}
	}
	slices.SortFunc(rows, func(a, b ui.ListItem) int { return cmp.Or(cmp.Compare(a.Label, b.Label), cmp.Compare(a.ID, b.ID)) })
	if len(rows) == 0 {
		text := "No active tools"
		if m.capabilities.snapshot.Error != "" {
			text = "Cannot read tool status. Check Settings."
		}
		rows = append(rows, ui.ListItem{Icon: settingsui.PageLanguageTools.Icon(nerd), Label: text, Disabled: true})
	}
	if rows[0].Selectable() {
		rows = slices.Insert(rows, 0, ui.ListItem{Header: true, Label: "Active"})
	}
	if !m.phoneChrome() { // a touch row has its own space
		rows = append(rows, ui.ListItem{Spacer: true})
	}
	rows = append(rows, ui.ListItem{ID: "skills", Icon: skillIcon, Label: "Manage skills", Payload: toolTarget{kind: captypes.KindSkill}, Command: true}, ui.ListItem{ID: "servers", Icon: serverIcon, Label: "Manage MCP servers", Payload: toolTarget{kind: captypes.KindMCP}, Command: true})
	list.SetItemsStable(rows)
}

func (m *App) manageTool(action *ui.Action) tea.Cmd {
	item, _ := action.Payload.(ui.ListItem)
	t, ok := item.Payload.(toolTarget)
	if !ok || !m.workspacePageShown(workspacehub.TabTools) {
		return nil
	}
	scope := m.settingsScope()
	switch t.scope {
	case captypes.ScopeApplication:
		scope = setting.ScopeApplication
	case captypes.ScopeWorkspace:
		scope = setting.ScopeWorkspace
	}
	return m.openScopedCapability(scope, t.kind, "", t.id)
}
