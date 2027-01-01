package viewmodel

import (
	tea "charm.land/bubbletea/v2"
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
	wantActions := []string{"problems", "terminals", "git", "performance", "workspace"}
	if len(segments) != len(wantActions) {
		t.Fatalf("footer status group has %d segments, want %d: %+v", len(segments), len(wantActions), segments)
	}
	for index, segment := range segments {
		if !segment.Pill || segment.Action != wantActions[index] {
			t.Fatalf("footer control %d=%+v want action %q", index, segment, wantActions[index])
		}
	}
	wantFills := []ui.SemanticColor{ui.ColorAccent2, ui.ColorDiffHunk, ui.ColorStatusGit, ui.ColorMuted, ui.ColorAccent}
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

func TestFooterDestinationsHaveDistinctIcons(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 160, 28
	for _, nerd := range []bool{false, true} {
		app.Theme.Tree.Config.UseNerdFont = &nerd
		seen := map[string]bool{}
		for _, segment := range app.footerStatusSegments() {
			if !nerd {
				if segment.Icon != "" {
					t.Fatalf("label %q has redundant icon %q", segment.Text, segment.Icon)
				}
				continue
			}
			if segment.Icon == "" || seen[segment.Icon] {
				t.Fatalf("nerd=%v: missing or repeated icon for %s: %q", nerd, segment.Action, segment.Icon)
			}
			want := map[string]string{"problems": "\uf071", "terminals": "\U000f018d", "performance": "\uf21e", "workspace": "\uf0b1", "git": "\uf418"}
			if segment.Icon != want[segment.Action] {
				t.Fatalf("%s: unexpected icon %q", segment.Action, segment.Icon)
			}
			seen[segment.Icon] = true
		}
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
		_, bg := tokens.StatusStripColors(segment.FillRole, segment.Active, segment.Attention)
		painted := buf.Get(x, y)
		// A chip beside one of the same fill is a step lighter.
		beside := tokens.StatusStripFillBeside(segment.FillRole, segment.Active, segment.Attention, bg)
		if !painted.BG.Equal(bg) && !painted.BG.Equal(beside) {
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
	workspace := len(idle) - 1
	_, quiet := tokens.StatusStripColors(idle[workspace].FillRole, idle[workspace].Active, idle[workspace].Attention)
	noticeID := app.ws.Status().Notify(statuscenter.NotificationRecord{Summary: "Build finished", Source: "test"})
	// The notices have a chip of their own, so Workspace stays quiet.
	unread := app.footerStatusSegments()[workspace]
	_, same := tokens.StatusStripColors(unread.FillRole, unread.Active, unread.Attention)
	if unread.Attention || !quiet.Equal(same) {
		t.Fatal("an unread notice changed the color of Workspace")
	}
	app.ws.Status().MarkRead(noticeID, true)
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

func TestBoardAndMemoryLiveInsideWorkspace(t *testing.T) {
	app := newFullTestApp(t)
	for _, item := range app.chatRows(&app.agents.chats, false) {
		if item.ID == "board.open" || item.Label == "Board" {
			t.Fatalf("Board remained in Agents sidebar: %#v", item)
		}
	}

	app.width, app.height = 108, 40 // without the bar at the right edge the footer has the counts
	app.ws.Status().Notify(statuscenter.NotificationRecord{Summary: "Unread before opening Workspace"})
	app.View()
	r, ok := app.footerSegmentRect("workspace")
	if _, mounted := app.footerSegmentRect("workspace.notices"); !ok || !mounted || strings.Contains(rowText(app, r.Y), "Workspace (") {
		t.Fatal("no unread count on Workspace")
	}
	rowJourneyClick(t, app, r.X+1, r.Y, tea.MouseLeft)
	if !app.workspacePageShown(workspacehub.TabNotices) || app.ws.Status().UnreadCount() != 0 {
		t.Fatal("opening Workspace did not read Notices")
	}
	clickHubTab(t, app, "Board")
	if !app.workspacePageShown(workspacehub.TabBoard) || app.rootHost.Component(app.boardBrowser.ID()) != app.boardBrowser {
		t.Fatal("Board not mounted inside Workspace")
	}
	clickHubTab(t, app, "Memory")
	if !app.memoryBrowserVisible() || app.rootHost.Component(app.memoryBrowser.ID()) != app.memoryBrowser {
		t.Fatal("Memory not mounted inside Workspace")
	}

}

// Clicking the bottom-row Workspace control opens the Notices page, even
// when the retained hub last showed another page. It still toggles closed and
// reopens on the same default. Previous agents live in the Agents view.
func TestFooterWorkspaceOpensNoticesByDefault(t *testing.T) {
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
		if got := app.hub.screen.Active(); got != workspacehub.TabNotices {
			t.Fatalf("Workspace opened on %q, want %q", got, workspacehub.TabNotices)
		}
	}
	open()
	app.paintShellFrame()
	found := false
	for y := range app.height {
		if strings.Contains(rowText(app, y), "Notices") {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("Workspace did not paint the Notices page")
	}
	app.hub.screen.SetActive(workspacehub.TabStorage)
	_, cmd := app.Update(shellfooter.ActionMsg{Action: "workspace"})
	runAppCommand(t, app, cmd)
	if app.panelShown(termdock.PanelWorkspace) {
		t.Fatal("a second Workspace click did not close the panel")
	}
	open()
}

func TestFooterDiagnosticCountsFollowFont(t *testing.T) {
	app := newFullTestApp(t)
	app.problems.errors, app.problems.warnings, app.problems.info = 2, 1, 1
	for _, nerd := range []bool{false, true, false} {
		app.Theme.Tree.Config.UseNerdFont = &nerd
		seg := app.footerStatusSegments()[0]
		want := "2E 1W 1I Problems"
		if nerd {
			want = "\uf00d 2 \uf071 1 \uf129 1 Problems"
		}
		if !strings.HasPrefix(seg.Text, want) || seg.Icon != "" || !seg.Attention {
			t.Fatalf("nerd=%t: %+v", nerd, seg)
		}
	}
}
