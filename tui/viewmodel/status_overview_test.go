package viewmodel

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/internal/providersim"
	"crude/tui/screens/termdock"
	"crude/tui/screens/workspacehub"
	"crude/types/statuscenter"
)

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
		for _, item := range app.statusTabItems() {
			if item.ID != "agent:"+id || len(item.Usage) == 0 {
				continue
			}
			for _, line := range item.Usage[0].Lines {
				if line.Label == label && line.Value == want {
					return
				}
			}
			t.Fatalf("agent usage lacks %q = %q: %+v", label, want, item.Usage)
		}
		t.Fatal("agent usage is absent")
	}

	assertHeader(app, "Crude", "Cache ")
	submit(1)
	for _, width := range []int{160, 80} {
		app.Update(tea.WindowSizeMsg{Width: width, Height: 40})
		assertHeader(app, "Cache 97.7%")
	}
	assertDetail(app, "Last request cache", "97.7%")
	submit(2)
	assertHeader(app, "Cache 0.0%", "97.7%", "78.1%")
	assertDetail(app, "Last request cache", "0.0%")
	assertDetail(app, "Not from cache", "1.1k")
	assertDetail(app, "Cache read", "4.0k")
	assertDetail(app, "Cache write", "Not reported")
	submit(3)
	assertHeader(app, "Cache ?", "0.0%", "65.1%")
	assertDetail(app, "Last request cache", "Not reported")
	assertDetail(app, "Cache read", "Not reported")
	assertDetail(app, "Not from cache", "Not reported")

	// A second shell receives the retained usage from the core, not the first
	// shell's stopped stream or private UI state. Open details from the header.
	viewer := newRemoteJourneyShell(t, runtime, root)
	remoteJourneyUntil(t, []remoteJourneyShell{shell, viewer}, func() bool {
		return viewer.app.AgentView.ActiveID() == id
	})
	assertHeader(viewer.app, "Cache ?", "0.0%")
	assertDetail(viewer.app, "Last request cache", "Not reported")
	viewer.app.Update(tea.WindowSizeMsg{Width: 120, Height: 60})
	viewer.app.toggleWorkspacePanel(termdock.PanelWorkspace)
	viewer.app.hub.screen.SetActive(workspacehub.TabOverview)
	viewer.app.setTermDockHeight(43)
	x, y, ok := findOnScreen(t, viewer.app, "Cache ?")
	if !ok || y != viewer.app.frameTopRow() {
		t.Fatal("the cache figure is not on the header")
	}
	_, cmd := viewer.app.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	runAppCommand(t, viewer.app, cmd)
	_, cmd = viewer.app.Update(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
	runAppCommand(t, viewer.app, cmd)
	if viewer.app.hub.screen.Active() != workspacehub.TabTabs || !viewer.app.hub.tabs.IsExpanded("agent:"+id) {
		t.Fatal("the cache figure did not open the agent's details in Workspace Tabs")
	}
	viewer.app.paintShellFrame()
	for y := viewer.app.terminals.dockRect.Y; y < viewer.app.height; y++ {
		row := rowText(viewer.app, y)
		// Detail labels are clipped to fit the shared label column.
		if strings.Contains(row, "Last request") && strings.Contains(row, "Not reported") {
			return
		}
	}
	t.Fatal("the expanded agent details did not paint the unavailable cache rate")
}
