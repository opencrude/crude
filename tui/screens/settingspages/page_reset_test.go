package settingspages

import (
	"encoding/json"
	"testing"

	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/setting"
)

func TestPageResetDoesNotConsumeInvalidTextOutsideThePage(t *testing.T) {
	m := New(theme.DefaultDark(), setting.App{}, nil)
	form := m.categories[catLSP].Form
	form.SetValue("debounce", ui.StringValue("invalid"))
	delay := form.Field("debounce")
	m.SelectCategory(catEditor)
	if !m.CanResetPage() {
		t.Fatal("Editor reset is not available")
	}
	if !m.BeginPageReset(catEditor) || m.Saving() || delay.Value.String() != "invalid" {
		t.Fatal("Editor reset bypassed validation or lost the invalid Code Intelligence draft")
	}
}

func applyResetToOverrides(t *testing.T, stored setting.WorkspaceOverrides, edits []setting.Edit) setting.WorkspaceOverrides {
	t.Helper()
	if err := setting.ApplyEdits(&stored, edits); err != nil {
		t.Fatal(err)
	}
	return stored
}

// A page reset removes exactly that page's choices. Pages sharing a stored
// section used to wipe each other (Skills cleared MCP, Code Intelligence
// cleared Language Servers). Memory owns its agent.
func TestWorkspacePageResetRemovesOnlyThatPage(t *testing.T) {
	stored := setting.WorkspaceOverrides{
		LSP:    json.RawMessage(`{"enabled":false,"languages":{"go":{"command":"gopls"}}}`),
		Memory: json.RawMessage(`{"recall_limit":3,"memory_category":{"model":"m"}}`),
		Editor: json.RawMessage(`{"word_wrap":false}`),
	}
	app := setting.App{}
	setting.ApplyAppDefaults(&app)
	m := NewScoped(theme.DefaultDark(), setting.MergeAppWorkspace(app, stored), nil, setting.ScopeWorkspace, app, stored)

	m.SelectCategory(catLSP)
	edits, ok := m.PageResetEdits()
	if !ok {
		t.Fatal("Code Intelligence has a workspace reset")
	}
	got := applyResetToOverrides(t, stored, edits)
	if string(got.LSP) != `{"languages":{"go":{"command":"gopls"}}}` {
		t.Fatalf("Code Intelligence reset touched Language Servers: %s", got.LSP)
	}

	m.SelectCategory(catMemory)
	edits, _ = m.PageResetEdits()
	got = applyResetToOverrides(t, stored, edits)
	if len(got.Memory) != 0 {
		t.Fatalf("Memory reset left choices of its page: %s", got.Memory)
	}

	m.SelectCategory(catEditor)
	edits, _ = m.PageResetEdits()
	got = applyResetToOverrides(t, stored, edits)
	if len(got.Editor) != 0 || got.CategoryOverridden("editor") {
		t.Fatalf("explicit false survived the Editor reset: %s", got.Editor)
	}
}

func TestCollectionsOfferNoPageReset(t *testing.T) {
	for _, scope := range []setting.Scope{setting.ScopeApplication, setting.ScopeWorkspace} {
		m := NewScoped(theme.DefaultDark(), setting.App{}, nil, scope, setting.App{}, setting.WorkspaceOverrides{})
		for _, category := range []int{catAccounts, catSkills, catMCP, catSources, catLanguageServers, catNetworkConnection} {
			m.selected = category
			if m.CanResetPage() {
				t.Fatalf("%s category %d offers a page reset", scope, category)
			}
		}
		m.selected = catAgents
		if m.CanResetPage() != (scope == setting.ScopeWorkspace) {
			t.Fatalf("%s Agents reset availability is wrong", scope)
		}
		m.selected = catEditor
		if !m.CanResetPage() {
			t.Fatalf("%s Editor lacks its page reset", scope)
		}
	}
}

func TestErrandAndWorkingAgentsResetIndependently(t *testing.T) {
	both := setting.WorkspaceOverrides{Agents: json.RawMessage(`{"Categories":{"default":{"Model":"main"},"errand":{"Model":"helper"}},"errand_quiet":true,"compaction":{"writer":"errand"}}`)}
	for _, page := range []int{catAgents, catErrandPage} {
		m := NewScoped(theme.DefaultDark(), setting.MergeAppWorkspace(setting.App{}, both), nil, setting.ScopeWorkspace, setting.App{}, both)
		m.SelectCategory(page)
		edits, _ := m.PageResetEdits()
		left := applyResetToOverrides(t, both, edits)
		m = NewScoped(theme.DefaultDark(), setting.MergeAppWorkspace(setting.App{}, left), nil, setting.ScopeWorkspace, setting.App{}, left)
		for _, other := range []int{catAgents, catErrandPage, catCompaction} {
			if m.workspaceOverridesPage(other) != (other != page) {
				t.Errorf("reset %d changed wrong page %d: %s", page, other, left.Agents)
			}
		}
		got := setting.MergeAppWorkspace(setting.App{}, left).Agents
		if (got.Categories["errand"].Model == "helper") != (page == catAgents) || (got.Categories["default"].Model == "main") != (page == catErrandPage) {
			t.Errorf("lost role isolation: %s", left.Agents)
		}
	}
}
