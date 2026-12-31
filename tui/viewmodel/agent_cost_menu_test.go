package viewmodel

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/tui/screens/shellheader"
	"crude/tui/screens/workspacehub"
	"crude/workspace/agentstate"
	"crude/workspace/transcript"
)

func TestHeaderCostAddsTheSubagentsAndListsThem(t *testing.T) {
	app := newFullTestApp(t)
	wsOf(app).Logger = stubLogger{}
	root := addBackendTestOrchestrator(t, app)
	other := addBackendTestOrchestrator(t, app)
	t.Cleanup(wsOf(app).CloseAllSessions)
	add := func(id, parent, label string) {
		app.ws.AgentMgr().AddSubAgent(id, parent, label, "small", "researcher", agentstate.New(id, transcript.New(), stubLogger{}))
	}
	add("child-one", root, "Reader")
	add("child-two", root, "Builder")
	add("grandchild", "child-two", "Checker")
	spend := func(id, request, model string, usd float64) {
		t.Helper()
		if _, ok := wsOf(app).RecordAgentUsage(id, map[string]any{"request_id": request, "model": model, "account_id": "test", "prompt": 10, "completion": 1,
			"cost": usd, "cost_known": usd > 0, "reported_at": int64(1)}); !ok {
			t.Fatal("the usage was not recorded")
		}
	}
	header := func() string { app.paintShellFrame(); return rowText(app, app.frameTopRow()) }

	paneJourneySize(app, 160, 40)
	app.switchToAgentView(root)
	if strings.Contains(header(), "$") {
		t.Fatalf("a session without a request shows a cost: %s", header())
	}
	spend(root, "a", "large", 10)
	spend("child-one", "b", "small", 1.25)
	spend("child-two", "c", "small", 2)
	spend("grandchild", "d", "small", .5)
	spend(other, "e", "large", 100)
	if text := header(); !strings.Contains(text, "$13.75") {
		t.Fatalf("the header does not add the subagents: %s", text)
	}
	effort, cost := app.headerActionRect(shellheader.EffortAction), app.headerActionRect(shellheader.CostAction)
	if usage := app.headerActionRect(shellheader.UsageAction); effort.X >= cost.X || cost.X >= usage.X {
		t.Fatalf("the cost is not between the effort and the context: %v %v %v", effort, cost, usage)
	}

	clickAgentSelector(t, app, shellheader.CostAction)
	paint := ansi.Strip(app.View().RenderContent())
	at := 0
	for _, want := range []string{"Session total", "$13.75", "By agent", "$10.00", "Builder", "$2.00", "Reader", "$1.25", "Checker", "$0.50", "By model", "large", "$10.00", "small", "$3.75"} {
		next := strings.Index(paint[at:], want)
		if next < 0 {
			t.Fatalf("%q is absent or out of order:\n%s", want, paint)
		}
		at += next
	}
	if strings.Contains(paint, "$100") {
		t.Fatalf("the menu has another session's cost:\n%s", paint)
	}
	// The open menu follows a request that ends now.
	spend("child-one", "f", "small", 5)
	app.paintShellFrame()
	if paint = ansi.Strip(app.View().RenderContent()); !strings.Contains(paint, "$6.25") || strings.Index(paint, "Reader") > strings.Index(paint, "Builder") {
		t.Fatalf("the open menu kept the old costs:\n%s", paint)
	}
	rowJourneyKey(t, app, tea.KeyEsc)

	// A narrow header keeps its selectors; the agent menu has the cost.
	paneJourneySize(app, 36, 18)
	clickAgentSelector(t, app, shellheader.AgentAction)
	chooseMenuItem(t, app, "Session cost")
	if paint = ansi.Strip(app.View().RenderContent()); !strings.Contains(paint, "$18.75") {
		t.Fatalf("no cost at 36 columns:\n%s", paint)
	}
	rowJourneyKey(t, app, tea.KeyEsc)

	paneJourneySize(app, 160, 40)
	clickAgentSelector(t, app, shellheader.CostAction)
	chooseMenuItem(t, app, "Reader")
	if app.hub.screen.Active() != workspacehub.TabAgents || app.hub.agents.detail == nil || app.hub.agents.detail.item.ID != "agent:child-one" {
		t.Fatal("the agent's row did not open its details")
	}
}

func TestAgentMenuOmitsUnknownSessionCost(t *testing.T) {
	app := newFullTestApp(t)
	wsOf(app).Logger = stubLogger{}
	root := addBackendTestOrchestrator(t, app)
	t.Cleanup(wsOf(app).CloseAllSessions)
	paneJourneySize(app, 36, 35)
	app.switchToAgentView(root)
	// A later price report can replace an unknown price with a measured zero.
	for i, priced := range []bool{false, true} {
		usage, ok := wsOf(app).RecordAgentUsage(root, map[string]any{
			"request_id": "a", "model": "test", "prompt": 10, "completion": 1,
			"cost": 0.0, "cost_known": priced, "reported_at": int64(i + 1),
		})
		if !ok || usage.Requests != 1 || usage.Cost.Known != priced {
			t.Fatalf("priced=%v: recorded %d requests, cost %+v", priced, usage.Requests, usage.Cost)
		}
		clickAgentSelector(t, app, shellheader.AgentAction)
		text := ansi.Strip(app.View().RenderContent())
		if !strings.Contains(text, "Agent usage") || strings.Contains(text, "Session cost") != priced || strings.Contains(text, "$?") || priced && !strings.Contains(text, "$0.00") {
			t.Fatalf("priced=%v: session cost row=%v, unknown price=%v:\n%s", priced, strings.Contains(text, "Session cost"), strings.Contains(text, "$?"), text)
		}
		rowJourneyKey(t, app, tea.KeyEsc)
	}
}
