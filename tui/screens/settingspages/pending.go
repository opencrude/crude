package settingspages

import (
	"crypto/sha256"
	"encoding/json"
	"slices"
	"strings"

	"crude/tui/ui"
)

type pendingSettings struct {
	preferences, account, agent, capability, server bool
}

func (s *WorkspaceSettingsSurface) pendingSettings() pendingSettings {
	return pendingSettings{
		preferences: s.model.hasUnsavedPreferences(),
		account:     s.model.accountEditorDirty(),
		agent:       s.agents.dirty(),
		capability:  s.capCatalog.dirty(),
		server:      s.lsp.draft != nil && s.lsp.draft.AnyDirty(),
	}
}

func (p pendingSettings) any() bool {
	return p.preferences || p.account || p.agent || p.capability || p.server
}

func (m *Model) invalidPreferenceFields(yield func(int, *ui.FieldState) bool) {
	for index, category := range m.categories {
		if index == catAccounts || category.Form == nil {
			continue
		}
		for _, field := range category.Form.Fields() {
			if field.Dirty && field.HasErrors() && !field.ReadOnly && !field.Disabled && !yield(index, field) {
				return
			}
		}
	}
}

// preferenceDraftDigest includes invalid text and explicit removals that do
// not appear in the normalized values. A later edit invalidates discard.
func (m *Model) preferenceDraftDigest() [32]byte {
	type invalidInput struct {
		Category int
		Field    string
		Value    string
	}
	var invalid []invalidInput
	m.invalidPreferenceFields(func(category int, field *ui.FieldState) bool {
		invalid = append(invalid, invalidInput{category, field.ID, field.Value.String()})
		return true
	})
	bytes, _ := json.Marshal(struct {
		Values  json.RawMessage
		Resets  [][]string
		Invalid []invalidInput
	}{m.preferenceBytes(), m.resetPaths, invalid})
	return sha256.Sum256(bytes)
}

// pendingSettingsDetail names controls, never their values or validation text.
// The same draft owners decide whether navigation needs a discard decision.
func (s *WorkspaceSettingsSurface) pendingSettingsDetail(p pendingSettings) string {
	var rows []string
	add := func(category, field string) {
		row := category + ": " + field
		if !slices.Contains(rows, row) {
			rows = append(rows, row)
		}
	}
	m := s.model
	addPage := func(index int, fallback string) {
		category := m.categories[index]
		named := false
		if category.Form != nil {
			for _, field := range category.Form.Fields() {
				if field.Dirty && !field.ReadOnly && !field.Disabled && field.Label != "" {
					add(category.Name, field.Label)
					named = true
				}
			}
		}
		if !named {
			add(category.Name, fallback)
		}
	}
	if p.preferences {
		for _, edit := range m.Edits() {
			found := false
			for index, category := range m.categories {
				if category.Form == nil || index == catAccounts {
					continue
				}
				for _, field := range category.Form.Fields() {
					path := controlFieldPaths[index][field.ID]
					if path == "" {
						path = agentControlPath(index, field.ID)
					}
					if path != "" && slices.Equal(strings.Split(path, "."), edit.Path) {
						name := category.Name
						if index == catMain || index == catResearcher || index == catCrafter || index == catErrand {
							name = m.categories[catAgents].Name
						}
						add(name, field.Label)
						found = true
					}
				}
			}
			if found {
				continue
			}
			if len(edit.Path) >= 2 && edit.Path[0] == "lsp" && edit.Path[1] == "languages" {
				add(m.categories[catLanguageServers].Name, "Server settings")
				continue
			}
			if len(edit.Path) != 0 && edit.Path[0] == "network" {
				for _, index := range []int{catNetworkConnection, catNetworkProxy, catNetworkCertificates} {
					if form := m.categories[index].Form; form != nil && form.AnyDirty() {
						addPage(index, "Settings")
						found = true
					}
				}
				if !found {
					add("Network", "Settings")
				}
				continue
			}
			for index := range m.categories {
				if owner, ok := pageOwnershipFor(index, m.Scope()); ok && owner.owns(edit.Path) {
					addPage(index, "Settings")
					found = true
					break
				}
			}
			if !found {
				add("Settings", "Preferences")
			}
		}
		m.invalidPreferenceFields(func(index int, field *ui.FieldState) bool {
			add(m.categories[index].Name, field.Label+" (check the value)")
			return true
		})
	}
	if p.account {
		add("Accounts", "Account draft")
	}
	if p.agent {
		add("Agents", "Agent draft")
	}
	if p.capability {
		name := m.categories[m.selected].Name
		add(name, "Registration draft")
	}
	if p.server {
		add("Language Servers", "Server draft")
	}
	return strings.Join(rows, "\n")
}
