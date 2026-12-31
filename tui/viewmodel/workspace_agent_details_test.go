package viewmodel

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/rendering"
	"crude/tui/screens/termdock"
	"crude/tui/screens/workspacehub"
	"crude/workspace/projectstore"
)

// hubFixtureAgentReport is a conversation with priced requests, a growing
// context, steering, tools and subagents.
func hubFixtureAgentReport(now time.Time, session string) projectstore.AgentReport {
	report := projectstore.AgentReport{
		SessionID: session, GeneratedAt: now.UnixNano(),
		DatabaseBytes: 48 << 20, SubagentBytes: 21 << 20, FolderBytes: 9 << 20,
		Requests: 186, InputTokens: 9_400_000, OutputTokens: 412_000, CachedTokens: 6_100_000,
		Prompts: 23, Steering: 9, Replies: 41, ToolCalls: 318, ToolErrors: 12, Subagents: 3,
		PromptHours: make([]int, 24),
		Models: []projectstore.ModelCost{
			{ModelID: "claude-opus-5-5", ProviderID: "anthropic", Requests: 120, CostUSD: 5, InputTokens: 6_000_000, OutputTokens: 302_000},
			{ModelID: "gpt-6.1-terra", ProviderID: "openai", Requests: 66, CostUSD: 3.22, InputTokens: 3_400_000, OutputTokens: 110_000},
		},
		Tools:  []projectstore.ToolCount{{Name: "execute_command", Calls: 140, Errors: 9}, {Name: "read_file", Calls: 96}, {Name: "edit_file", Calls: 61, Errors: 3}, {Name: "grep_files", Calls: 21}},
		Errors: []projectstore.ErrorCount{{Outcome: "failed", Count: 4}},
	}
	start := now.Add(-6 * time.Hour)
	total := 0.0
	for i := range 60 {
		at := start.Add(time.Duration(i) * 6 * time.Minute).UnixNano()
		total += 0.05 + float64(i%7)*0.03
		report.Spend = append(report.Spend, projectstore.ReportPoint{At: at, Value: total})
		used := float64(20_000 + (i%25)*7_000)
		report.Context = append(report.Context, projectstore.ReportPoint{At: at, Value: used, Limit: 200_000})
	}
	report.First, report.Last = report.Spend[0].At, report.Spend[len(report.Spend)-1].At
	report.CostUSD = total
	for hour, count := range map[int]int{9: 4, 10: 7, 11: 5, 14: 8, 15: 3, 22: 5} {
		report.PromptHours[hour] = count
	}
	for i := range projectstore.AgentReportDays {
		day := now.AddDate(0, 0, i-projectstore.AgentReportDays+1).Format("2006-01-02")
		report.PromptDays = append(report.PromptDays, projectstore.DayCount{Day: day, Count: (i * 5) % 9})
	}
	return report
}

// Right-click on a saved agent offers Details. The details page shows the
// charts and facts at desktop and phone sizes, and Escape returns to the
// list. The hover text stays short because the page has every fact.
func TestWorkspaceAgentDetailsFromTheRowMenu(t *testing.T) {
	for _, size := range [][2]int{{160, 40}, {80, 24}} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			app := newTransitionApp(t)
			t.Cleanup(wsOf(app).Close)
			app.width, app.height = size[0], size[1]
			seedSavedAgent(t, app, "saved-session", "Fix compiler warnings")
			prompt := strings.Repeat("Inspect the build output. ", 25) + "\nKeep the final diagnostic."
			if err := wsOf(app).WorkspaceDB.UpdateSessionMeta("saved-session", 3, 6, prompt, "last prompt", 0); err != nil {
				t.Fatal(err)
			}
			now := time.Now()
			app.ws = &hubFixtureWorkspace{Workspace: app.ws, agents: map[string]projectstore.AgentReport{"saved-session": hubFixtureAgentReport(now, "saved-session")}}
			app.toggleWorkspacePanel(termdock.PanelWorkspace)
			app.hub.screen.SetActive(workspacehub.TabAgents)
			app.syncWorkspacePanels()
			app.paintShellFrame()
			x, y := -1, -1
			for row := 0; row < app.height-2; row++ {
				if prefix, _, found := strings.Cut(rowText(app, row), "Inspect the build output"); found {
					x, y = rendering.VisibleWidth(prefix), row
					break
				}
			}
			if x < 0 {
				t.Fatal("the Agents page does not paint the saved agent")
			}
			for _, item := range app.workspaceAgentItems() {
				if lines := strings.Count(item.Tooltip, "\n"); lines > 1 {
					t.Fatalf("the hover of %q has %d lines", item.Label, lines+1)
				}
			}
			_, cmd := app.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseRight})
			runAppCommand(t, app, cmd)
			_, cmd = app.Update(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseRight})
			runAppCommand(t, app, cmd)
			// The report read finishes off Update and arrives as a message.
			reports := make(chan tea.Msg, 4)
			restore := installDetachedMessageSinkForTest(app, func(msg tea.Msg) { reports <- msg })
			defer restore()
			chooseMenuItem(t, app, "Details")
			select {
			case msg := <-reports:
				app.Update(msg)
			case <-time.After(10 * time.Second):
				t.Fatal("the report did not arrive")
			}
			app.paintShellFrame()
			var painted strings.Builder
			for row := 0; row < app.height; row++ {
				painted.WriteString(rowText(app, row))
				painted.WriteByte('\n')
			}
			for _, want := range []string{"Inspect the build output", "Back", "Open chat", "Spent", "$8.22"} {
				if !strings.Contains(painted.String(), want) {
					t.Fatalf("details do not show %q:\n%s", want, painted.String())
				}
			}
			// Scroll through the whole page; every section is reachable.
			var all strings.Builder
			for range 40 {
				for row := 0; row < app.height; row++ {
					all.WriteString(rowText(app, row))
					all.WriteByte('\n')
				}
				_, cmd = app.Update(tea.KeyPressMsg{Code: tea.KeyPgDown})
				runAppCommand(t, app, cmd)
				app.paintShellFrame()
			}
			for _, want := range []string{"Spend over time", "Context use", "peak", "Disk use", "Events", "Steering", "How you worked", "Tools", "execute_command", "9 failed", "Models", "Details", "First prompt", "Keep the final diagnostic.", "110k out"} {
				if !strings.Contains(all.String(), want) {
					t.Fatalf("details page has no %q", want)
				}
			}
			_, cmd = app.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
			runAppCommand(t, app, cmd)
			app.paintShellFrame()
			if app.hub.agents.detail != nil {
				t.Fatal("Escape did not return to the list")
			}
		})
	}
}
