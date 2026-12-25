package settingspages

import (
	"testing"

	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/setting"
)

// Main Agent › Messages during work is one choice for every agent. Auto is
// stored as absent, and each choice reopens unchanged.
func TestMainAgentWorkMessagesPersists(t *testing.T) {
	m := New(theme.DefaultDark(), setting.App{}, nil)
	s := NewSurface(theme.DefaultDark(), m)
	m.SelectCategory(catAgents)
	host := ui.NewHost(theme.DefaultDark(), s)
	s.SetFocusHandler(func(id ui.ComponentID) { host.Focus(id) })
	host.Resize(130, 40)
	host.Layout()
	c := s.agents
	for _, step := range []struct{ choose, stored string }{
		{setting.WorkMessagesOff, setting.WorkMessagesOff}, {setting.WorkMessagesOn, setting.WorkMessagesOn}, {workMessagesAuto, ""},
	} {
		c.begin("role/default", false)
		c.draft.SetValue(fieldWorkMessages, ui.StringValue(step.choose))
		if !c.apply() || m.AppSettings().Agents.WorkMessages != step.stored {
			t.Fatalf("saved %q as %q; want %q", step.choose, m.AppSettings().Agents.WorkMessages, step.stored)
		}
		c.begin("role/default", false)
		if got := c.draft.Field(fieldWorkMessages).Value.String(); got != step.choose {
			t.Fatalf("reopened choice = %q; want %q", got, step.choose)
		}
	}
	if path := agentControlPath(catMain, fieldWorkMessages); path != "agents.work_messages" {
		t.Fatalf("control path = %q", path)
	}
}
