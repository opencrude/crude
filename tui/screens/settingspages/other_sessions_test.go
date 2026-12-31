package settingspages

import (
	"slices"
	"testing"

	"crude/tui/ui"
	"crude/types/setting"
)

// The page shows every known agent, keeps one that this version does not know,
// and stores the hidden ones and the extra folders. A workspace has only the
// switch.
func TestOtherAgentsSessionsSettings(t *testing.T) {
	m := &Model{scope: setting.ScopeApplication}
	stored := setting.History{HiddenSources: []string{"pi", "future"}, Folders: []setting.HistoryFolder{{Source: "codex", Path: `D:\two\.codex\sessions`}}}
	m.layerBase.History = stored
	m.categories = make([]Category, catUI+1)
	m.categories[catUI].Form = formModel(m.otherSessionFields(stored)...)
	field := func(id string) *ui.FieldState { return m.categories[catUI].Form.Field(id) }
	collect := func() (cfg setting.History) { m.collectOtherSessions(&cfg); return cfg }
	if got := collect(); !got.EnabledValue() || !slices.Equal(got.HiddenSources, []string{"future", "pi"}) || !slices.Equal(got.Folders, stored.Folders) {
		t.Fatalf("an unchanged page stores %+v", got)
	}
	field(fieldOtherAgents).Value = ui.StringsValue([]string{"codex"})
	if got := collect().HiddenSources; slices.Contains(got, "codex") || !slices.Contains(got, "claude-code") || !slices.Contains(got, "future") {
		t.Fatalf("hidden: %v", got)
	}
	validate := field(fieldOtherFolders).Validator
	for value, ok := range map[string]bool{"Claude Code: C:\\a": true, "claude code: /b": true, "Somebody: /b": false, "Codex:": false, "": true} {
		if errors := validate(ui.StringValue(value)); (len(errors) == 0) != ok {
			t.Errorf("%q gives %v", value, errors)
		}
	}
	field(fieldOtherSessions).Value = ui.StringValue("off")
	syncOtherSessions(m.categories[catUI].Form.Fields())
	if collect().EnabledValue() || !field(fieldOtherAgents).Disabled {
		t.Fatal("the switch does not turn the sessions off")
	}
	m.scope = setting.ScopeWorkspace
	for _, f := range m.otherSessionFields(stored)[2:] {
		if !f.ReadOnly {
			t.Fatalf("a workspace can change %s", f.ID)
		}
	}
}
