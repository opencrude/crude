package settingspages

import (
	"slices"
	"strings"

	"crude/agent/sessionimport"
	"crude/tui/ui"
	"crude/types/setting"
)

const (
	fieldOtherSessions = "other-sessions"
	fieldOtherAgents   = "other-session-agents"
	fieldOtherFolders  = "other-session-folders"
)

// otherSessionFields choose which sessions of Claude Code, Codex and other
// agents stand among the earlier agents of Crude. A workspace can only leave them
// out: the agents and the folders belong to the computer.
func (m *Model) otherSessionFields(cfg setting.History) []*ui.FieldState {
	shown := ui.BoolFieldState(fieldOtherSessions, "Show them in Crude", cfg.EnabledValue(), "Their chats stand among your earlier agents. Open one to go on with it.")
	section := ui.SeparatorFieldState("other-agents", "Sessions of other agents")
	const agentsLabel, foldersLabel = "From", "More folders"
	if m.Scope() != setting.ScopeApplication {
		return []*ui.FieldState{section, shown, applicationOnly(fieldOtherAgents, agentsLabel), applicationOnly(fieldOtherFolders, foldersLabel)}
	}
	var options []ui.FormOption
	var chosen, names, rows []string
	for _, source := range sessionimport.Sources() {
		options = append(options, ui.FormOption{ID: source.ID, Label: source.Name})
		names = append(names, source.Name)
		if !slices.Contains(cfg.HiddenSources, source.ID) {
			chosen = append(chosen, source.ID)
		}
	}
	agents := ui.SelectFieldState(fieldOtherAgents, agentsLabel, "", options, "The agents whose sessions you want to see.")
	agents.Type, agents.Value, agents.Initial = ui.FieldMultiSelect, ui.StringsValue(chosen), ui.StringsValue(chosen)
	agents.Placeholder, agents.AllLabel = "No agent", "All agents"
	for _, folder := range cfg.Folders {
		rows = append(rows, otherAgentName(folder.Source)+": "+folder.Path)
	}
	folders := ui.KeyValuesFieldState(fieldOtherFolders, foldersLabel, strings.Join(rows, "\n"), "Other places where an agent keeps its sessions, for example the .claude/projects folder of a second account.")
	folders.Placeholder, folders.Columns = "Add folder", []string{"Agent", "Folder"}
	folders.Validator = func(value ui.FieldValue) []string {
		for _, row := range ui.ParseKeyValueLines(value.String()) {
			switch {
			case row.Key == "" && row.Value == "":
			case otherAgentID(row.Key) == "":
				return []string{"Enter one of these agents: " + strings.Join(names, ", ") + "."}
			case row.Value == "":
				return []string{"Enter the folder of " + row.Key + "."}
			}
		}
		return nil
	}
	fields := []*ui.FieldState{section, shown, agents, folders}
	syncOtherSessions(fields)
	return fields
}

// syncOtherSessions turns the choices off while the sessions are not shown.
func syncOtherSessions(fields []*ui.FieldState) {
	off := false
	for _, field := range fields {
		switch field.ID {
		case fieldOtherSessions:
			off = !ui.BoolFieldValue(field)
		case fieldOtherAgents, fieldOtherFolders:
			field.Disabled = off && !field.ReadOnly
		}
	}
}

func otherAgentName(id string) string {
	if source, ok := sessionimport.SourceByID(id); ok {
		return source.Name
	}
	return id
}

// otherAgentID finds an agent by the name that a person types.
func otherAgentID(name string) string {
	name = strings.TrimSpace(name)
	for _, source := range sessionimport.Sources() {
		if strings.EqualFold(name, source.Name) || strings.EqualFold(name, source.ID) {
			return source.ID
		}
	}
	return ""
}

func (m *Model) collectOtherSessions(cfg *setting.History) {
	*cfg = m.layerBase.History.Clone()
	shown, agents := m.fieldAt(catUI, fieldOtherSessions), m.fieldAt(catUI, fieldOtherAgents)
	if shown == nil {
		return
	}
	cfg.Enabled = new(ui.BoolFieldValue(shown))
	if m.Scope() != setting.ScopeApplication || agents.Type != ui.FieldMultiSelect {
		return
	}
	known, chosen := sessionimport.Sources(), agents.Value.Strings()
	// A source that this version does not know keeps its place in the list.
	cfg.HiddenSources = slices.DeleteFunc(cfg.HiddenSources, func(id string) bool {
		return slices.ContainsFunc(known, func(source sessionimport.Source) bool { return source.ID == id })
	})
	for _, source := range known {
		if !slices.Contains(chosen, source.ID) {
			cfg.HiddenSources = append(cfg.HiddenSources, source.ID)
		}
	}
	cfg.Folders = nil
	for _, row := range ui.ParseKeyValueLines(m.value(catUI, fieldOtherFolders)) {
		if id := otherAgentID(row.Key); id != "" && row.Value != "" {
			cfg.Folders = append(cfg.Folders, setting.HistoryFolder{Source: id, Path: row.Value})
		}
	}
}
