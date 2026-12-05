package viewmodel

import (
	"strings"
	"testing"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/screens/shellfooter"
	"crude/tui/screens/termdock"
	"crude/tui/screens/workspacehub"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/statuscenter"
)

func TestFooterControlsContainOnlyPanelToggles(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 160, 28
	app.AddOrchestrator("root")

	segments := app.footerStatusSegments()
	wantActions := []string{"problems", "notices", "terminals", "git", "board", "memory", "performance", "workspace"}
	if len(segments) != len(wantActions) {
		t.Fatalf("footer status group has %d segments, want %d: %+v", len(segments), len(wantActions), segments)
	}
	for index, segment := range segments {
		if !segment.Pill || segment.Action != wantActions[index] {
			t.Fatalf("footer control %d=%+v want action %q", index, segment, wantActions[index])
		}
	}
	wantFills := []ui.SemanticColor{ui.ColorAccent2, ui.ColorAccent, ui.ColorDiffHunk, ui.ColorDiffFile, ui.ColorAccent2, ui.ColorStatusMemory, ui.ColorMuted, ui.ColorAccent}
	for index, segment := range segments {
		if segment.FillRole != wantFills[index] {
			t.Fatalf("control %s lost its vivid hue: %v", segment.Text, segment.FillRole)
		}
	}
	// Two neighbouring controls never share a fill, in any theme.
	for _, th := range theme.AllPresets() {
		tokens := ui.NewTokenSet(th)
		for index := 1; index < len(segments); index++ {
			if tokens.Color(segments[index].FillRole) == tokens.Color(segments[index-1].FillRole) {
				t.Fatalf("%s: %s and %s share one fill", th.Name, segments[index-1].Text, segments[index].Text)
			}
		}
	}
	if segments[len(segments)-1].Priority >= segments[0].Priority {
		t.Fatal("Workspace should survive before status tools on narrow screens")
	}
}

func TestFooterControlsMarkOnlyTheOpenView(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 160, 28
	app.AddOrchestrator("root")
	app.toggleWorkspacePanel(termdock.PanelProblems)
	active := ""
	for _, segment := range app.footerStatusSegments() {
		if segment.Active {
			if active != "" {
				t.Fatal("multiple footer controls marked active")
			}
			active = segment.Action
		}
	}
	if active != "problems" {
		t.Fatalf("active footer control=%q want problems", active)
	}
}

func TestFooterControlsHavePersistentFillsAndDistinctActiveState(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 160, 28
	app.AddOrchestrator("root")
	app.toggleWorkspacePanel(termdock.PanelProblems)
	app.paintShellFrame()

	y := app.height - 1
	buf := app.mainSurf.Buffer()
	row := rowText(app, y)
	tokens := ui.NewTokenSet(app.Theme)
	// Guidance keeps its room (shellfooter's contract); destinations that do
	// not fit are reachable from More. Every control is in one of the two.
	overflow := map[string]bool{}
	for _, segment := range app.footerScreen.Overflow() {
		overflow[segment.Action] = true
	}
	if len(overflow) > 0 && !strings.Contains(row, "More") {
		t.Fatalf("hidden footer controls have no More entry: %q", row)
	}
	for _, segment := range app.footerStatusSegments() {
		if overflow[segment.Action] {
			continue
		}
		x := strings.Index(row, segment.Text)
		if x < 0 {
			t.Fatalf("missing footer control %q in %q", segment.Text, row)
		}
		x = rendering.VisibleWidth(row[:x])
		fg, bg := tokens.StatusStripColors(segment.FillRole, segment.Active, segment.Attention)
		painted := buf.Get(x, y)
		if !painted.BG.Equal(bg) || !painted.FG.Equal(fg) {
			t.Fatalf("%s has incorrect fill/ink: %+v", segment.Text, painted)
		}
		if segment.Active && painted.Attr&cell.AttrBold == 0 {
			t.Fatalf("active control needs bold ink: %+v", painted)
		}
	}
	if strings.Contains(row, "Previous Sessions") {
		t.Fatalf("session command leaked back into footer: %q", row)
	}
}

func TestFooterColorsFollowAttentionInsteadOfPermanentAlarms(t *testing.T) {
	app := newFullTestApp(t)
	app.AddOrchestrator("root")
	idle := app.footerStatusSegments()
	if idle[0].FillRole == ui.ColorError || idle[0].FillRole == ui.ColorWarning || idle[0].Attention {
		t.Fatal("healthy Problems must not paint an alarm")
	}
	tokens := ui.NewTokenSet(app.Theme)
	_, quiet := tokens.StatusStripColors(idle[1].FillRole, idle[1].Active, idle[1].Attention)
	noticeID := app.ws.Status().Notify(statuscenter.NotificationRecord{Summary: "Build finished", Source: "test"})
	unread := app.footerStatusSegments()[1]
	_, alert := tokens.StatusStripColors(unread.FillRole, unread.Active, unread.Attention)
	if !unread.Attention || quiet.Equal(alert) {
		t.Fatal("unread notice did not strengthen its fill")
	}
	app.ws.Status().MarkRead(noticeID, true)
	if app.footerStatusSegments()[1].Attention {
		t.Fatal("read notice retained attention fill")
	}
	wsOf(app).Status.SetAgent(statuscenter.AgentStatusSnapshot{Ref: statuscenter.ResourceRef{ID: "background"}, Phase: statuscenter.AgentTool})
	segments := app.footerStatusSegments()
	working := segments[len(segments)-1]
	if !working.Attention || working.FillRole != ui.ColorAccent2 {
		t.Fatal("background work did not change Workspace color")
	}
	wsOf(app).Status.SetAgent(statuscenter.AgentStatusSnapshot{Ref: statuscenter.ResourceRef{ID: "background"}, Phase: statuscenter.AgentQuestion, NeedsAction: true})
	segments = app.footerStatusSegments()
	if needsInput := segments[len(segments)-1]; !needsInput.Attention || needsInput.FillRole != ui.ColorWarning {
		t.Fatal("genuine input request did not change Workspace color")
	}
}

func TestBoardMovedFromAgentsSidebarToFooter(t *testing.T) {
	app := newFullTestApp(t)
	for _, item := range app.agentSidebarItems() {
		if item.ID == "board.open" || item.Label == "Board" {
			t.Fatalf("Board remained in Agents sidebar: %#v", item)
		}
	}

	var boardFound bool
	for _, segment := range app.footerStatusSegments() {
		if segment.Action == "board" {
			boardFound = segment.Text == "Board" && segment.Pill
		}
	}
	if !boardFound {
		t.Fatal("footer has no Board panel control")
	}

	_, command := app.update(shellfooter.ActionMsg{Action: "board"})
	if command == nil || app.terminals.dock == nil || !app.terminals.dock.IsOpen() || app.terminals.dock.ActivePanel() != termdock.PanelBoard {
		t.Fatal("footer Board control did not open the retained Board panel")
	}
	_, command = app.update(shellfooter.ActionMsg{Action: "board"})
	if command != nil || app.terminals.dock.IsOpen() {
		t.Fatal("active footer Board control did not hide the panel")
	}
}

// Clicking the bottom-row Workspace control opens the Overview page, even
// when the retained hub last showed another page. It still toggles closed and
// reopens on the same default. Previous agents live in the Agents view.
func TestFooterWorkspaceOpensOverviewByDefault(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 160, 36
	app.AddOrchestrator("root")
	app.hub.screen.SetActive(workspacehub.TabStorage)

	open := func() {
		t.Helper()
		_, cmd := app.Update(shellfooter.ActionMsg{Action: "workspace"})
		runAppCommand(t, app, cmd)
		if !app.panelShown(termdock.PanelWorkspace) {
			t.Fatal("Workspace footer control did not open the panel")
		}
		if got := app.hub.screen.Active(); got != workspacehub.TabOverview {
			t.Fatalf("Workspace opened on %q, want %q", got, workspacehub.TabOverview)
		}
	}
	open()
	app.paintShellFrame()
	found := false
	for y := range app.height {
		if strings.Contains(rowText(app, y), "Cost and use") {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("Workspace did not paint the Overview page")
	}
	app.hub.screen.SetActive(workspacehub.TabStorage)
	_, cmd := app.Update(shellfooter.ActionMsg{Action: "workspace"})
	runAppCommand(t, app, cmd)
	if app.panelShown(termdock.PanelWorkspace) {
		t.Fatal("a second Workspace click did not close the panel")
	}
	open()
}
