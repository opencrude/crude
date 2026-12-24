package viewmodel

import (
	"encoding/json"
	"strings"

	tea "charm.land/bubbletea/v2"
	"crude/core/shellport"
	settingsui "crude/tui/screens/settingspages"
	"crude/types/setting"
	"crude/workspace"
)

// Settings shortcuts use the ordinary prepared save and its durable receipt.
type settingsShortcutResultMsg struct {
	owner      shellport.Workspace
	generation uint64
	result     workspace.PreferencesSaveResult
	label      string
	reset      *settingsui.Model
	category   int
	// settled continues what the save was for. It shows a failure itself.
	settled func(error)
}

func (m *App) saveSettingsShortcut(scope setting.Scope, edits []setting.Edit, label string, reset *settingsui.Model, category int) tea.Cmd {
	owner, generation := m.ws, m.workspaces.switchGen.Load()
	run := owner.PreparePreferencesSave(scope, edits)
	return func() tea.Msg {
		return settingsShortcutResultMsg{owner: owner, generation: generation, result: run(), label: label, reset: reset, category: category}
	}
}

func (m *App) applySettingsShortcut(msg settingsShortcutResultMsg) {
	if msg.owner != m.ws || msg.generation != m.workspaces.switchGen.Load() {
		return
	}
	if msg.result.Err != nil {
		if body := m.settingsOwner(msg.reset); body != nil {
			msg.reset.FinishPageReset(msg.result.Err)
			m.markSettingsChanged(body)
		}
		if msg.settled != nil {
			msg.settled(msg.result.Err)
			return
		}
		m.Feedback.NotifyFailure("Could not save the settings", msg.result.Err)
		return
	}
	m.ws.ApplyPreferencesSave(msg.result)
	m.syncHeaderUsage()
	effective := m.ws.LoadAppSettings()
	m.applyGitRepositoryMappings(effective.Git.Excluded)
	m.applyEditorSettings(effective.Editor)
	m.applySuggestionSettings(effective.Prediction)
	m.applyReadingSettings(effective)
	m.runDetachedAsyncCmd(m.applyTreeHiddenSetting())
	m.refreshAllSessionSettingsProjections()
	body := m.settingsOwner(msg.reset)
	if body != nil {
		application, effective, overrides := m.savedSettingsLayers(msg.result)
		next := msg.reset.SectionResetModel(application, effective, overrides, msg.category)
		msg.reset.FinishPageReset(nil)
		body.CancelRemoteAccess()
		body.SetModel(next)
		m.bindSettingsServices(body)
		m.markSettingsChanged(body)
	}
	m.refreshCleanSettings(body)
	m.applySettingsPalette(effective)
	if msg.settled != nil {
		msg.settled(nil)
		return
	}
	label := msg.label
	if msg.result.RefreshErr != nil {
		label += ". This shell could not refresh its settings."
	}
	m.Feedback.NotifyInfo(label)
}

func promotedSessionEdits(settings setting.Settings) []setting.Edit {
	var edits []setting.Edit
	for role, value := range settings.SessionOverrides {
		name, isProfile := strings.CutPrefix(role, "profile/")
		if isProfile {
			if _, exists := settings.Agents.AgentProfiles[name]; !exists {
				continue
			}
		} else if role != "default" && role != "researcher" && role != "crafter" && role != "errand" && role != "memory" {
			continue
		}
		// These are the session-owned role choices, not resolved provider facts.
		for _, field := range []struct {
			name    string
			value   any
			present bool
		}{
			{"account_id", value.AccountID, value.AccountID != ""}, {"Model", value.Model, value.Model != ""},
			{"ThinkingEffort", value.ThinkingEffort, value.ThinkingEffort != ""},
			{"context_compaction_percent", value.ContextCompactionPercent, value.ContextCompactionPercent != nil},
			{"context_retention_tokens", value.ContextRetentionTokens, value.ContextRetentionTokens != nil},
			{"service_tier", value.ServiceTier, value.ServiceTier != ""},
			{"AllowedTools", value.AllowedTools, value.AllowedTools != nil}, {"DeniedTools", value.DeniedTools, value.DeniedTools != nil},
			{"skill_modes", value.SkillModes, value.SkillModes != nil},
		} {
			if !field.present {
				continue
			}
			path := []string{"agents", "Categories", role, field.name}
			if role == "memory" {
				path = []string{"memory", "memory_category", field.name}
			} else if isProfile {
				profileLeaf := map[string]string{
					"Model": "model", "ThinkingEffort": "thinking_effort",
					"AllowedTools": "allowed_tools", "DeniedTools": "denied_tools",
				}[field.name]
				if profileLeaf == "" {
					profileLeaf = field.name
				}
				path = []string{"agents", "agent_profiles", name, profileLeaf}
			}
			raw, _ := json.Marshal(field.value)
			edits = append(edits, setting.Edit{Path: path, After: raw})
		}
	}
	if settings.SessionMultiAgent != nil {
		raw, _ := json.Marshal(*settings.SessionMultiAgent)
		edits = append(edits, setting.Edit{Path: []string{"agents", "Enabled"}, After: raw})
	}
	if settings.SessionMaxSubAgents != nil {
		raw, _ := json.Marshal(*settings.SessionMaxSubAgents)
		edits = append(edits, setting.Edit{Path: []string{"agents", "MaxConcurrent"}, After: raw})
	}
	return edits
}
