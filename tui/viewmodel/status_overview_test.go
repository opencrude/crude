package viewmodel

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/internal/providersim"
	"crude/tui/screens/shellheader"
	"crude/tui/screens/termdock"
	"crude/tui/screens/workspacehub"
	"crude/tui/ui"
	"crude/types/statuscenter"
)

// Exercise the painted meter, not a second projection built by the test.
func usageDropdown(t *testing.T, app *App) string {
	t.Helper()
	clickAgentSelector(t, app, shellheader.UsageAction)
	if app.LastContextMenu.Title != "Agent usage" {
		t.Fatalf("unexpected menu %q", app.LastContextMenu.Title)
	}
	return ansi.Strip(app.View().RenderContent())
}

func checkUsageDropdown(t *testing.T, app *App, want ...string) {
	t.Helper()
	paint := usageDropdown(t, app)
	for _, value := range want {
		if !strings.Contains(paint, value) {
			t.Fatalf("missing %q in usage menu:\n%s", value, paint)
		}
	}
	rowJourneyKey(t, app, tea.KeyEsc)
	if app.overlayHost.IsOpen(ui.OverlayContextMenu) {
		t.Fatal("Esc left the menu open")
	}
}

func TestConnectedCacheHeaderAndUsageDistinguishMissFromNoReport(t *testing.T) {
	server := simulatedChat(t,
		providersim.Text("Cache check 1").WithUsage(providersim.Usage{Input: 4096, Output: 1, Cached: 4000, CacheWrite: 50}),
		providersim.Text("Cache check 2").WithUsage(providersim.Usage{Input: 1024, Output: 1}),
		providersim.Text("Cache check 3").WithUsage(providersim.Usage{Input: 1024, Output: 1, OmitCacheRead: true}),
	)
	runtime := remoteJourneyRuntime(t, server.BaseURL(providersim.Chat))
	root := t.TempDir()
	shell := newRemoteJourneyShell(t, runtime, root)
	id := remoteJourneyCreate(t, shell)
	app := shell.app

	submit := func(call int) {
		t.Helper()
		app.composer.input.SetInput(fmt.Sprintf("Check cache %d", call))
		app.setFocusInput()
		_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		runAppCommand(t, app, cmd)
		remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
			usage, _ := app.ws.UsageSummary(id, statuscenter.UsageThisAgent)
			return usage.Requests == call && !app.ws.AgentTurnActive(id)
		})
	}
	assertHeader := func(app *App, want string, absent ...string) {
		t.Helper()
		app.paintShellFrame()
		header := rowText(app, app.frameTopRow())
		if !strings.Contains(header, want) {
			t.Fatalf("header = %q; want %q", header, want)
		}
		for _, text := range absent {
			if strings.Contains(header, text) {
				t.Fatalf("header = %q; must not report %q", header, text)
			}
		}
	}
	assertDetail := func(app *App, label, want string) {
		t.Helper()
		for _, line := range app.agentUsageFacts(id) {
			if line.Label == label && line.Value == want {
				return
			}
		}
		t.Fatal("agent usage is absent")
	}

	assertHeader(app, "Crude", "Cache ")
	submit(1)
	for _, width := range []int{160, 80} {
		app.Update(tea.WindowSizeMsg{Width: width, Height: 40})
		assertHeader(app, "Crude", "Cache ", "97.7%", "↓1")
		checkUsageDropdown(t, app, "Latest cache", "97.7%", "Output tokens", "Cost", "Input tokens", "Cache read", "Requests")
	}
	assertDetail(app, "Last request cache", "97.7%")
	submit(2)
	assertHeader(app, "Crude", "Cache ", "97.7%", "78.1%")
	checkUsageDropdown(t, app, "Latest cache", "0.0%")
	assertDetail(app, "Last request cache", "0.0%")
	assertDetail(app, "Not from cache", "1.1k")
	assertDetail(app, "Cache read", "4.0k")
	assertDetail(app, "Cache write", "Not reported")
	submit(3)
	assertHeader(app, "Crude", "Cache ", "0.0%", "65.1%")
	checkUsageDropdown(t, app, "Latest cache", "Not reported")
	assertDetail(app, "Last request cache", "Not reported")
	assertDetail(app, "Cache read", "Not reported")
	assertDetail(app, "Not from cache", "Not reported")

	// A second shell receives the retained usage from the core, not the first
	// shell's stopped stream or private UI state. Open details from the header.
	viewer := newRemoteJourneyShell(t, runtime, root)
	remoteJourneyUntil(t, []remoteJourneyShell{shell, viewer}, func() bool {
		return viewer.app.AgentView.ActiveID() == id
	})
	assertHeader(viewer.app, "Crude", "Cache ", "0.0%")
	assertDetail(viewer.app, "Last request cache", "Not reported")
	viewer.app.Update(tea.WindowSizeMsg{Width: 120, Height: 60})
	viewer.app.toggleWorkspacePanel(termdock.PanelWorkspace)
	viewer.app.hub.screen.SetActive(workspacehub.TabOverview)
	viewer.app.setTermDockHeight(43)
	usageDropdown(t, viewer.app)
	chooseMenuItem(t, viewer.app, "Latest cache")
	if viewer.app.hub.screen.Active() != workspacehub.TabAgents || viewer.app.hub.agents.detail == nil || viewer.app.hub.agents.detail.item.ID != "agent:"+id {
		t.Fatal("cache did not open the displayed agent's details")
	}
	viewer.app.paintShellFrame()
	for _, line := range viewer.app.hub.agents.details.Data().Usage {
		if line.Label == "Last request cache" && line.Value == "Not reported" {
			return
		}
	}
	t.Fatal("agent details lost the unreported cache reading")
}

func TestAgentUsageFitsCompactHeaderAndTracksAgent(t *testing.T) {
	app := newFullTestApp(t)
	wsOf(app).Logger = stubLogger{}
	id := addBackendTestOrchestrator(t, app)
	other := addBackendTestOrchestrator(t, app)
	t.Cleanup(wsOf(app).CloseAllSessions)
	app.switchToAgentView(id)
	route := app.ws.AgentModelIdentity(id)
	if _, ok := wsOf(app).RecordAgentUsage(id, map[string]any{
		"request_id": "first", "model": route.ModelID, "account_id": route.AccountID, "provider": route.ProviderID,
		"context_prompt": 534700, "context_window": 1000000, "prompt": 534700, "prompt_cached": 534165, "cache_read_known": true,
		"completion": 2500000, "cost": 395.07, "cost_known": true, "reported_at": int64(1),
	}); !ok {
		t.Fatal("missing test reading")
	}
	for _, width := range []int{136, 54, 36} {
		paneJourneySize(app, width, 18)
		header := headerNumbers(app)
		if strings.Contains(header, "99.9%") || strings.Contains(header, "2.5M") {
			t.Fatalf("totals still visible: %s", header)
		}
		if width == 136 && !strings.Contains(header, "$395.07 · ↑534.7k/1.00M 53%") {
			t.Fatalf("missing meter: %s", header)
		}
		arrow := ui.DropdownChevron(app.rootHost.Tokens())
		if strings.Count(header, arrow) != 1 {
			t.Fatalf("expected one dropdown arrow at %d: %q", width, header)
		}
		if width == 136 {
			var controls []string
			for _, action := range []string{shellheader.AccessAction, shellheader.AccountAction, shellheader.ModelAction, shellheader.EffortAction, shellheader.CostAction, shellheader.UsageAction} {
				controls = append(controls, strings.TrimSpace(paneJourneyText(app, app.headerActionRect(action))))
			}
			if !strings.HasSuffix(controls[2], arrow) || !strings.Contains(header, strings.Join(controls, " · ")) {
				t.Fatalf("expected dot-separated controls with the arrow on the model: %q", header)
			}
		}
		if app.headerActionRect(shellheader.UsageAction).Empty() {
			clickAgentSelector(t, app, shellheader.AgentAction)
			chooseMenuItem(t, app, "Agent usage")
		} else {
			clickAgentSelector(t, app, shellheader.UsageAction)
		}
		paint := ansi.Strip(app.View().RenderContent())
		for _, value := range []string{"534.7k/1.00M 53%", "99.9%", "395.07", "2.5M", "465.3k"} {
			if !strings.Contains(paint, value) {
				t.Fatalf("missing %s at %d columns:\n%s", value, width, paint)
			}
		}
		if width != 36 {
			rowJourneyKey(t, app, tea.KeyEsc)
		}
	}
	app.activateAgentWindowTab(other)
	app.paintShellFrame()
	if app.LastContextMenu != nil || !app.headerActionRect(shellheader.UsageAction).Empty() {
		t.Fatal("new agent inherited the previous meter or dropdown")
	}
}

// headerNumbers is the header with the pointer on the context line, which then
// shows its numbers.
func headerNumbers(app *App) string {
	app.paintShellFrame()
	if r := app.headerActionRect(shellheader.UsageAction); !r.Empty() {
		_, _ = app.Update(tea.MouseMotionMsg{X: r.X + 1, Y: r.Y})
		defer func() { _, _ = app.Update(tea.MouseMotionMsg{X: 0, Y: app.height - 1}) }()
	}
	app.paintShellFrame()
	return rowText(app, app.frameTopRow())
}
