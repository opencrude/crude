package settingspages

import (
	"slices"
	"testing"

	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/setting"
)

func TestAgentsOfCrudeHaveTheirOwnPages(t *testing.T) {
	m := New(theme.DefaultDark(), setting.App{}, nil)
	s := NewSurface(theme.DefaultDark(), m)
	m.SelectPage(PageAgents)
	s.syncModel()
	listed := map[string]bool{}
	for _, row := range s.agents.table.Rows() {
		listed[row.ID] = true
	}
	if !listed["role/default"] || !listed["role/researcher"] || !listed["role/crafter"] {
		t.Fatalf("the Agents page lost a working agent: %v", listed)
	}
	for id, tc := range map[string]struct {
		page Page
		tabs []string
	}{
		"role/errand":      {PageErrand, []string{rolePageTab, "model", "instructions", "tools", "suggestions"}},
		"role/memory":      {PageMemory, []string{rolePageTab, "model", "instructions"}},
		"role/auto-review": {PageAutoReview, []string{"model", "instructions", "tools"}},
	} {
		if listed[id] {
			t.Errorf("the Agents page still lists %s", id)
		}
		if got := RolePage(id); got != tc.page {
			t.Errorf("%s opens %s, want %s", id, got, tc.page)
		}
		// A link from the Agents page goes to the page of the agent.
		m.SelectPage(PageAgents)
		s.syncModel()
		if link, ok := s.ShowAgentPage(id, "instructions")().(NavigateMsg); !ok || link.Page != tc.page {
			t.Errorf("%s link = %+v, want %s", id, link, tc.page)
		}
		m.SelectPage(tc.page)
		s.ShowAgentPage(id, "instructions")
		if m.Page() != tc.page || s.agents.draft == nil || s.agents.record != id || s.agents.page != "instructions" {
			t.Errorf("%s link opened page %s, agent %q, tab %q", id, m.Page(), s.agents.record, s.agents.page)
		}
		for _, tab := range []string{rolePageTab, "model", "instructions", "tools", "suggestions"} {
			s.agents.setPage(tab)
			if has := s.agents.page == tab; has != slices.Contains(tc.tabs, tab) {
				t.Errorf("%s has tab %s: %v", id, tab, has)
			}
		}
		// Leaving the page leaves no editor open on the Agents page.
		m.SelectPage(PageAgents)
		s.syncModel()
		if s.agents.draft != nil {
			t.Errorf("the Agents page opened with the editor of %s", id)
		}
	}
}

// One page has two kinds of settings: its own and those of its agent.
func TestRolePageAppliesItsOwnSettingsAndTheAgent(t *testing.T) {
	m := New(theme.DefaultDark(), setting.App{}, nil)
	s := NewSurface(theme.DefaultDark(), m)
	m.SelectPage(PageMemory)
	s.syncModel()
	if s.agents.page != rolePageTab || s.agents.pageShown != m.categories[catMemory].Form {
		t.Fatalf("Memory opened on %q without its own settings", s.agents.page)
	}
	m.SetValueForTest(catMemory, "recall-limit", "14")
	s.agents.setPage("instructions")
	s.agents.draft.SetValue("agent-instructions", ui.StringValue("Keep build facts."))
	got := m.AppSettings()
	if got.Memory.RecallLimit != 14 || got.Memory.MemoryCategory.Instructions != "Keep build facts." {
		t.Fatalf("one tab erased the other: %+v", got.Memory)
	}
}

// Places that an earlier version stored name these agents on the Agents page.
func TestRememberedAgentEditorOfAMovedAgentOpensTheList(t *testing.T) {
	m := New(theme.DefaultDark(), setting.App{}, nil)
	s := NewSurface(theme.DefaultDark(), m)
	m.SelectPage(PageAgents)
	s.syncModel()
	s.RestoreRecord("role/memory")
	if s.agents.draft != nil || m.Page() != PageAgents {
		t.Fatalf("an old place opened %q on %s", s.agents.record, m.Page())
	}
}

func TestErrandLoadsModelsOnlyWhenShown(t *testing.T) {
	m := New(theme.DefaultDark(), newErrandSuggestionSettings(), nil)
	m.SelectPage(PageErrand)
	s := NewSurface(theme.DefaultDark(), m)
	if s.TakeLoad() != nil {
		t.Fatal("background preferences requested the model list")
	}
	result := s.agents.HandleAction(ui.EventContext{}, ui.Action{ID: "tabs.enter", Payload: "model"})
	accountModelsRequest(t, result.Cmd, "role-account")
	if s.TakeLoad() != nil {
		t.Fatal("the model tab requested the same list twice")
	}
}

func TestRoleSearchAndControlsFollowTheMountedPage(t *testing.T) {
	m := New(theme.DefaultDark(), setting.App{}, nil)
	for term, want := range map[string]int{"Recall account": catMemory, "Extra restrictions": catAutoReviewPolicy, "suggest-endpoint": catErrandPage} {
		if got := searchPages(m, term); !slices.Equal(got, []int{want}) {
			t.Errorf("%q finds %v, want only %d", term, got, want)
		}
	}
	s := NewSurface(theme.DefaultDark(), m)
	for _, tc := range []struct{ id, path string }{{"errand", "agents.Categories.errand.Model"}, {"memory", "memory.memory_category.Model"}, {"auto-review", "safety.auto_permission"}} {
		openAgent(s, "role/"+tc.id)
		form := s.ActiveForm()
		id := ui.NewID(form.ID(), fieldModel)
		field, path := s.controlField(id)
		if field != form.Field(fieldModel).FieldState() || path != tc.path {
			t.Fatalf("%s control maps to %q", tc.id, path)
		}
		s.agents.setPage("instructions")
		if field, _ := s.controlField(id); field != nil {
			t.Errorf("%s exposes a model control from an inactive tab", tc.id)
		}
	}
}
