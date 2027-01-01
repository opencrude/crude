package viewmodel

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
)

func joinedLabels(st *ui.ContextMenuState) string {
	var out []string
	for _, section := range st.Sections {
		for _, item := range section.Items {
			out = append(out, item.Label)
		}
	}
	return strings.Join(out, "|")
}

// The menu of an agent's tab stops and ends the agent, right below the commands
// that close tabs. Stop is there only while the agent works.
func TestAgentTabMenuStopsAndEndsTheAgent(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 120, 40
	newMinimizeTestAgent(t, app, "orch-1")
	menu := func() *ui.ContextMenuState {
		tab := app.Win.TabByTitle(app.agentTabTitle("orch-1"))
		if tab == nil {
			t.Fatal("no tab")
		}
		return app.tabContextMenu(*tab)
	}
	node := app.ws.AgentMgr().Node("orch-1")
	node.State.Running = true
	if got := joinedLabels(menu()); !strings.Contains(got, "Close tabs to the right|Details|Stop agent|End agent") {
		t.Fatalf("a working agent: %s", got)
	}
	node.State.Running = false
	if got := joinedLabels(menu()); strings.Contains(got, "Stop agent") || !strings.Contains(got, "|End agent") {
		t.Fatalf("an idle agent: %s", got)
	}
	runAppCommand(t, app, app.endAgents("orch-1"))
	if app.ws.AgentMgr().Node("orch-1") != nil {
		t.Fatal("an idle agent did not end at once")
	}
}

// Several checked agents stop or end after one question that has their number.
func TestCheckedAgentsEndAfterOneQuestion(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 120, 40
	var rows []ui.ListItem
	for i, id := range []string{"orch-1", "orch-2", "orch-3"} {
		newMinimizeTestAgent(t, app, id)
		app.ws.AgentMgr().Node(id).State.Running = i < 2
		rows = append(rows, ui.ListItem{ID: "agent:" + id, Label: id})
	}
	menu := app.resourceGroupMenu(rows, func() bool { return true })
	if got := joinedLabels(menu); !strings.HasPrefix(got, "Stop 2 agents|End 3 agents|Minimize 3 chats|") {
		t.Fatalf("group menu: %s", got)
	}
	app.endAgents("orch-1", "orch-2", "orch-3")
	if app.ws.AgentMgr().Node("orch-1") == nil || !app.overlayHost.IsOpen("end-agents") {
		t.Fatal("working agents ended without a question")
	}
	// The buttons are End 3, Review each and Cancel. Cancel has the focus.
	for _, key := range []rune{tea.KeyLeft, tea.KeyLeft, tea.KeyEnter} {
		_, command := app.Update(tea.KeyPressMsg{Code: key})
		runAppCommand(t, app, command)
	}
	for _, id := range []string{"orch-1", "orch-2", "orch-3"} {
		if app.ws.AgentMgr().Node(id) != nil {
			t.Fatalf("%s did not end", id)
		}
	}
}
