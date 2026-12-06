package viewmodel

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/tui/editor"
	"crude/tui/screens/statusoverview"
	"crude/tui/screens/termdock"
	"crude/tui/screens/workspacehub"
	"crude/tui/ui"
	"crude/types/statuscenter"
	"crude/workspace"
)

func TestShellStatusUsesSharedRailsAndOmitsZeroNoise(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 120, 28
	app.AddOrchestrator("root")
	session := workspace.NewSession("session", "root", nil, nil)
	app.ActiveSession = session
	wsOf(app).SessionsByAgent = make(map[string]*workspace.Session)
	app.ws.SessionsByAgent()["root"] = session
	app.ws.AgentMgr().Node("root").Model = "glm-5.3"
	wsOf(app).Status.SetAgent(statuscenter.AgentStatusSnapshot{Ref: statuscenter.ResourceRef{Kind: statuscenter.ResourceAgent, ID: "root"}, Label: "Main Agent", Phase: statuscenter.AgentIdle, Detail: "Idle", ModelID: "glm-5.3"})
	wsOf(app).RecordAgentUsage("root", map[string]any{
		"model":      "glm-5.3",
		"request_id": "root/1/1", "prompt": 71500, "completion": 177,
		"prompt_cached": 14300, "cache_read_known": true,
		"context_prompt": 71500, "context_window": 1_050_000,
		"cost": 0.004, "cost_known": true, "estimated": true,
	})
	app.paintShellFrame()

	header := rowText(app, 0)
	footer := rowText(app, app.height-1)
	left, right := ui.ShellContentRail(ui.NewTokenSet(app.Theme), app.width)
	if firstTextColumn(header) != left || firstTextColumn(footer) != left {
		t.Fatalf("shell rails differ: header=%d footer=%d want=%d\nheader=%q\nfooter=%q", firstTextColumn(header), firstTextColumn(footer), left, header, footer)
	}
	if lastTextColumn(header) != right-1 || lastTextColumn(footer) != right-1 {
		t.Fatalf("shell right rails differ: header=%d footer=%d want=%d\nheader=%q\nfooter=%q", lastTextColumn(header), lastTextColumn(footer), right-1, header, footer)
	}
	for _, noise := range []string{"0 agent", "1 idle", "Main Agent", "glm-5.3"} {
		if strings.Contains(footer, noise) {
			t.Fatalf("footer repeats routine active-resource state %q: %q", noise, footer)
		}
	}
	if !strings.Contains(header, "glm-5.3") || !strings.Contains(header, "71.5k/1.05M 7%") || !strings.Contains(header, "↓177") || !strings.Contains(header, "<$0.01") {
		t.Fatalf("agent context missing from header: %q", header)
	}
	// The header holds short figures only; word labels belong in details.
	for _, label := range []string{"cache", "priced", "reported", "not available", "unavailable"} {
		if strings.Contains(header, label) {
			t.Fatalf("header shows the long label %q: %q", label, header)
		}
	}
	if strings.Contains(header, "Reasoning") || strings.Contains(header, "Responding") {
		t.Fatalf("header exposes low-level agent phase: %q", header)
	}
	wsOf(app).Status.SetAgent(statuscenter.AgentStatusSnapshot{Ref: statuscenter.ResourceRef{Kind: statuscenter.ResourceAgent, ID: "root"}, Phase: statuscenter.AgentThinking, TotalBytes: 2 * 1024 * 1024})
	app.paintShellFrame()
	header = rowText(app, 0)
	if !strings.Contains(header, "↑~71.5k/1.05M 7%") || strings.Contains(header, " MB") || strings.Contains(header, "last ctx") {
		t.Fatalf("active request changed telemetry units or added lifecycle detail: %q", header)
	}
	if strings.Contains(footer, "Enter send") || strings.Contains(footer, "cancel") {
		t.Fatalf("footer retained obvious composer inventory: %q", footer)
	}
	for _, hint := range []string{ui.FormatShortcut(ui.NewlineChord), "Ctrl+O"} {
		if !strings.Contains(footer, hint) {
			t.Fatalf("footer missing useful composer hint %q: %q", hint, footer)
		}
	}
	if strings.Contains(footer, "Help") {
		t.Fatalf("footer still offers the removed Help window: %q", footer)
	}
}

func TestAgentHeaderKeepsPricedSubtotalAfterModelSwitch(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 140, 28
	app.AddOrchestrator("root")
	session := workspace.NewSession("session", "root", nil, nil)
	app.ActiveSession = session
	wsOf(app).SessionsByAgent = map[string]*workspace.Session{"root": session}
	node := app.ws.AgentMgr().Node("root")
	now := time.Now()
	record := func(id, model string, at time.Time, cost float64, priced bool) {
		t.Helper()
		if _, ok := wsOf(app).RecordAgentUsage("root", map[string]any{
			"request_id": id, "model": model, "reported_at": at.UnixNano(),
			"prompt": 318400, "completion": 500, "context_prompt": 318400,
			"context_window": 1050000, "prompt_cached": 313624, "cache_read_known": true,
			"cost": cost, "cost_known": priced,
		}); !ok {
			t.Fatal("usage record was not accepted")
		}
	}
	header := func() string {
		app.paintShellFrame()
		return rowText(app, app.frameTopRow())
	}
	node.Model = "unpriced-model"
	record("unpriced", node.Model, now, 0, false)
	if got := header(); !strings.Contains(got, "$?") || strings.Contains(got, "$0.00") || strings.Contains(got, "unavailable") {
		t.Fatalf("unpriced requests must show a short unknown cost, not zero or a long label: %q", got)
	}
	node.Model = "priced-model"
	record("priced", node.Model, now.Add(time.Second), 1.50, true)
	for _, width := range []int{140, 76} {
		app.width = width
		if got := header(); !strings.Contains(got, "≥$1.50") || strings.Contains(got, "$1.50 priced") || !strings.Contains(got, "318.4k/1.05M") {
			t.Fatalf("width %d: model switch hid the priced subtotal or the context: %q", width, got)
		}
	}
	found := false
	for _, item := range app.statusTabItems() {
		if item.ID == "agent:root" {
			found = strings.Contains(item.Compact, "≥$1.50")
			break
		}
	}
	if !found {
		t.Fatal("the collapsed Tabs row hid the priced subtotal")
	}
	// A later report may fill in the old price. Replace that request; do not
	// invent a price for it or count a second request.
	record("unpriced", "unpriced-model", now.Add(2*time.Second), 0.25, true)
	if got := header(); !strings.Contains(got, "$1.75") || strings.Contains(got, "≥$1.75") {
		t.Fatalf("header did not replace the subtotal with the full cost: %q", got)
	}
	if usage, _ := app.ws.UsageSummary("root", statuscenter.UsageThisAgent); usage.Requests != 2 || !usage.Cost.Known {
		t.Fatalf("late price report changed the accounting: %+v", usage)
	}
}

// TestFooterLeadsWithGuidanceAndTrailsStatus pins the footer's rail split: the
// guidance group (contextual hints) starts on the shared left rail
// and the quieter status group is right-aligned on the shared right rail.
func TestFooterLeadsWithGuidanceAndTrailsStatus(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 120, 28
	app.AddOrchestrator("root")
	app.paintShellFrame()

	footer := strings.TrimRight(rowText(app, app.height-1), " ")
	left, right := ui.ShellContentRail(ui.NewTokenSet(app.Theme), app.width)
	if firstTextColumn(footer) != left {
		t.Fatalf("footer guidance does not start on the left rail %d: %q", left, footer)
	}
	if lastTextColumn(footer) != right-1 {
		t.Fatalf("footer status does not end on the right rail %d: %q", right-1, footer)
	}
	if !strings.HasPrefix(footer[left:], ui.FormatShortcut(ui.NewlineChord)+" new line") {
		t.Fatalf("footer left rail does not lead with the composer hints: %q", footer)
	}
	if !strings.Contains(footer, "Workspace") || (!strings.HasSuffix(footer, "Workspace") && !strings.HasSuffix(footer, "More")) {
		t.Fatalf("footer right rail does not carry the workspace controls: %q", footer)
	}
}

func TestAgentHeaderRetainsUploadSizeAfterProviderWaitTransition(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 120, 28
	app.AddOrchestrator("root")
	app.syncAgentStatusEvent(AgentEventMsg{AgentID: "root", Type: "phase", Data: map[string]any{"name": "preparing", "progress": 100, "uploaded_bytes": float64(2 * 1024 * 1024), "total_bytes": float64(2 * 1024 * 1024)}})
	app.syncAgentStatusEvent(AgentEventMsg{AgentID: "root", Type: "phase", Data: map[string]any{"name": "waiting_provider"}})
	app.paintShellFrame()
	header := rowText(app, 0)
	status, _ := app.ws.Status().Agent("root")
	if status.TotalBytes != 2*1024*1024 || strings.Contains(header, " MB") || strings.Contains(header, "Waiting") {
		t.Fatalf("upload data lost or leaked out of details: status=%+v header=%q", status, header)
	}
}

func TestAgentHeaderKeepsLifecycleAndPayloadInDetails(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 120, 28
	app.AddOrchestrator("root")
	wsOf(app).Status.SetAgent(statuscenter.AgentStatusSnapshot{Ref: statuscenter.ResourceRef{Kind: statuscenter.ResourceAgent, ID: "root"}, Phase: statuscenter.AgentThinking, TotalBytes: 2 * 1024 * 1024, StartedAt: time.Now().Add(-5 * time.Second), PhaseStartedAt: time.Now().Add(-2 * time.Second)})
	app.paintShellFrame()
	header := rowText(app, 0)
	if strings.Contains(header, "Working") || strings.Contains(header, "Waiting") || strings.Contains(header, "Reasoning") || strings.Contains(header, " MB") {
		t.Fatalf("lifecycle/payload leaked into telemetry header: %q", header)
	}
	for _, segment := range app.statusHeaderRightSegments() {
		if segment.Role == ui.ColorFg {
			t.Fatalf("normal agent header segment uses bright foreground: %+v", segment)
		}
	}
	for _, phase := range []statuscenter.AgentPhase{statuscenter.AgentApproval, statuscenter.AgentQuestion, statuscenter.AgentRetrying, statuscenter.AgentFailed, statuscenter.AgentCancelled} {
		wsOf(app).Status.SetAgent(statuscenter.AgentStatusSnapshot{Ref: statuscenter.ResourceRef{Kind: statuscenter.ResourceAgent, ID: "root"}, Phase: phase})
		app.paintShellFrame()
		header = rowText(app, 0)
		for _, label := range []string{"Permission", "Answer", "Retrying", "Failed", "Terminated"} {
			if strings.Contains(header, label) {
				t.Fatalf("%s belongs in details: %q", label, header)
			}
		}
		status, _ := app.ws.Status().Agent("root")
		if status.Phase != phase {
			t.Fatalf("hiding header text destroyed state: %+v", status)
		}
	}
}

func TestBackgroundContextSummaryIsExplainedInDetailsNotHeader(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 160, 40
	app.AddOrchestrator("root")
	app.syncAgentStatusEvent(AgentEventMsg{AgentID: "root", Type: "context_precompaction", Data: map[string]any{"phase": "started", "request_id": "summary-1"}})
	app.paintShellFrame()
	if header := rowText(app, 0); strings.Contains(header, "checkpoint") || strings.Contains(header, "summary") {
		t.Fatalf("background maintenance leaked into telemetry header: %q", header)
	}
	var detail string
	for _, item := range app.statusTabItems() {
		if item.ID == "agent:root" {
			for _, line := range item.Lines {
				if line.Label == "Context summary" {
					detail = line.Value
				}
			}
		}
	}
	if !strings.Contains(detail, "Preparing a context summary") || !strings.Contains(detail, "keep working") {
		t.Fatalf("details do not explain the operation: %q", detail)
	}
	// Check the ordinary Workspace disclosure, not only its projection data.
	app.toggleWorkspacePanel(termdock.PanelWorkspace)
	app.hub.screen.SetActive(workspacehub.TabTabs)
	app.paintShellFrame()
	screen := app.hub.tabs
	list, ok := app.screenRectOf(statusoverview.ListID)
	if !ok || list.Empty() {
		t.Fatal("the Workspace panel's Tabs list is not on screen")
	}
	for y := list.Y; y < list.Y+4 && !screen.IsExpanded("agent:root"); y++ {
		app.rootHost.Handle(tea.MouseClickMsg{X: list.X + 4, Y: y, Button: tea.MouseLeft})
	}
	app.paintShellFrame()
	var rendered strings.Builder
	for y := 0; y < app.height; y++ {
		rendered.WriteString(rowText(app, y))
		rendered.WriteByte('\n')
	}
	if !screen.IsExpanded("agent:root") || !strings.Contains(rendered.String(), "Context summary") || !strings.Contains(rendered.String(), "keep working") {
		t.Fatalf("ordinary agent disclosure did not render the explanation:\n%s", rendered.String())
	}
}

func TestEditorAndGitFactsLiveInHeaderNotFooterHints(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 120, 28
	app.launcher.screen = nil
	path := filepath.Join(t.TempDir(), "main.go")
	if err := os.WriteFile(path, []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ed := editor.New(app.Theme)
	if err := ed.Open(path); err != nil {
		t.Fatal(err)
	}
	defer ed.Close()
	app.EditorState.Editor, app.EditorState.ActiveView = ed, path
	ed.SetGitAnnotation(ed.Revision(), ed.Value(), nil, []editor.GitBlameLine{{Line: 1, Hash: "abcdef123456", ShortHash: "abcdef1", Author: "Ada", When: time.Now().Add(-2 * time.Hour), Subject: "test"}}, false)
	app.git.panel.SetSnapshot(gitrepo.Snapshot{Branch: "main", Ahead: 1, Behind: 2, Changes: []gitrepo.Change{{Path: "one"}, {Path: "two"}}})
	app.paintShellFrame()
	header, footer := rowText(app, 0), rowText(app, app.height-1)
	for _, fact := range []string{"main", "1:1", "Ada", "abcdef1"} {
		if !strings.Contains(header, fact) {
			t.Fatalf("header missing %q: %q", fact, header)
		}
	}
	for _, hint := range []string{"Ctrl+F", "Ctrl+]"} {
		if !strings.Contains(footer, hint) {
			t.Fatalf("footer missing useful editor hint %q: %q", hint, footer)
		}
	}
	// The branch identity owns the repo state: changed-file count and
	// ahead/behind tracking paint next to the branch in the header, not in
	// the footer hint row.
	for _, fact := range []string{"2", "↑1 ↓2"} {
		if !strings.Contains(header, fact) {
			t.Fatalf("header missing Git workspace fact %q: %q", fact, header)
		}
		if strings.Contains(footer, fact) {
			t.Fatalf("footer retained Git workspace fact %q (lives in the header branch segment): %q", fact, footer)
		}
	}
	// One-sided tracking paints like the Git panel: no "↑0" noise.
	app.git.panel.SetSnapshot(gitrepo.Snapshot{Branch: "main", Behind: 1})
	app.paintShellFrame()
	if header = rowText(app, 0); !strings.Contains(header, "↓1") || strings.Contains(header, "↑0") {
		t.Fatalf("header tracking for a branch only behind: %q", header)
	}
	if strings.Contains(header, "Git main") {
		t.Fatalf("header spells out Git instead of using the shared branch symbol: %q", header)
	}
	for _, clutter := range []string{"main.go", "1:1", "Ctrl+S", "undo", "redo"} {
		if strings.Contains(footer, clutter) {
			t.Fatalf("footer retained editor clutter %q: %q", clutter, footer)
		}
	}
}

func firstTextColumn(row string) int {
	for index, r := range []rune(row) {
		if r != ' ' {
			return index
		}
	}
	return -1
}

func lastTextColumn(row string) int {
	runes := []rune(row)
	for index, rune := range slices.Backward(runes) {
		if rune != ' ' {
			return index
		}
	}
	return -1
}
