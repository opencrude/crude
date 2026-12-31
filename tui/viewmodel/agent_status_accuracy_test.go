package viewmodel

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
	"crude/types/statuscenter"
)

func TestAgentTabInkTracksStatusWithoutMovingTheCloseTarget(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 81, 24
	app.AddOrchestrator("alpha")
	app.AddOrchestrator("beta")
	node := app.ws.AgentMgr().Node("alpha")
	node.Label = "Alpha"
	app.syncAgentWindowTabs()
	app.paintShellFrame()
	for _, style := range []struct {
		preset string
		nerd   bool
	}{{"dark", false}, {"dark", true}, {"light", true}, {"light", false}} {
		nerd := style.nerd
		settings := app.ws.AppDefaults()
		settings.UI.UseNerdFont = &nerd
		wsOf(app).SetAppDefaults(settings)
		app.ApplyThemePreset(style.preset)
		app.paintShellFrame()
		tabs := app.panes.tabs.TabsControl()
		tabs.SetTokens(app.rootHost.Tokens())
		closeX := -1
		head := app.chatIcon(node)
		for _, tc := range []struct {
			phase  statuscenter.AgentPhase
			icon   string
			moving bool
		}{
			// Idle shows the logo of the agent quietly, never a dash; working
			// breathes; each momentary block has its own icon in the same place.
			{statuscenter.AgentIdle, head, false}, {statuscenter.AgentPreparing, head, true},
			{statuscenter.AgentThinking, head, true}, {statuscenter.AgentTool, head, true},
			{statuscenter.AgentResponding, head, true}, {statuscenter.AgentWaiting, head, true},
			{statuscenter.AgentChildren, "\uf0e8", false}, {statuscenter.AgentRetrying, "\uf021", false},
			{statuscenter.AgentRecovering, "\uf021", false}, {statuscenter.AgentCompacting, "\uf066", false},
			{statuscenter.AgentQuestion, "\uf128", false}, {statuscenter.AgentApproval, "\uf132", false},
			{statuscenter.AgentNeedsAttention, "\uf0f3", false}, {statuscenter.AgentFailed, "\uf00d", false},
			{statuscenter.AgentBackground, ui.JobsIcon.Nerd, false},
			{statuscenter.AgentCompleted, "\ueab2", false}, {statuscenter.AgentCancelling, "\uf04d", false},
			{statuscenter.AgentCancelled, "\uf04c", false}, {statuscenter.AgentInterrupted, "\uf04c", false},
		} {
			wsOf(app).Status.SetAgent(statuscenter.AgentStatusSnapshot{Ref: statuscenter.ResourceRef{ID: "alpha"}, Phase: tc.phase})
			text := paintedTabStrip(t, app, 81)
			want := newChatTitle
			if nerd {
				want = tc.icon + " " + want
			}
			if !strings.HasPrefix(strings.TrimSpace(text), want) {
				t.Fatalf("nerd %v %s: %q, want %q", nerd, tc.phase, text, want)
			}
			if closeX < 0 {
				closeX = tabs.CloseLocalX(0)
			}
			if idx, close := tabs.HitTest(closeX); !close || idx != 0 || tabs.CloseLocalX(0) != closeX {
				t.Fatal("status moved the close target")
			}
			buf := surface.NewCellBuffer(81, 2)
			tabs.Paint(buf, 0, 0, ui.PaintContext{})
			x := tabs.LabelInset()
			first := buf.Get(x, 0).FG
			if tc.moving && !first.Equal(app.rootHost.Tokens().Color(ui.ColorAccent)) {
				t.Fatalf("%s nerd %v %s: working ink does not match the theme accent", style.preset, nerd, tc.phase)
			}
			tabs.Paint(buf, 0, 0, ui.PaintContext{Frame: 1400})
			if first.Equal(buf.Get(x, 0).FG) == tc.moving {
				t.Fatalf("nerd %v %s pulse=%v", nerd, tc.phase, !first.Equal(buf.Get(x, 0).FG))
			}
			if tc.phase == statuscenter.AgentQuestion && !first.Equal(app.rootHost.Tokens().Color(ui.ColorWarning)) {
				t.Fatal("question lost its warning ink")
			}
		}
	}
}

func TestWideAgentHeadKeepsNameAndCloseTargetInPlace(t *testing.T) {
	head := ui.AgentIcon.Nerd
	ansi.SetTerminalWidthProfile(ansi.TerminalWidthProfile{Exact: map[string]int{head: 2}})
	t.Cleanup(func() { ansi.SetTerminalWidthProfile(ansi.TerminalWidthProfile{}) })
	app := newFullTestApp(t)
	app.Theme.Tree.Config.UseNerdFont = new(true)
	app.rootHost.SetTheme(app.Theme)
	app.AddOrchestrator("alpha")
	app.ws.AgentMgr().Node("alpha").Label = "Alpha"
	app.syncAgentWindowTabs()
	app.paintShellFrame()
	tabs := app.panes.tabs.TabsControl()
	closeX := -1
	for _, phase := range []statuscenter.AgentPhase{statuscenter.AgentIdle, statuscenter.AgentPreparing, statuscenter.AgentCompleted} {
		wsOf(app).Status.SetAgent(statuscenter.AgentStatusSnapshot{Ref: statuscenter.ResourceRef{ID: "alpha"}, Phase: phase})
		text := paintedTabStrip(t, app, 40)
		if phase == statuscenter.AgentPreparing && !strings.Contains(text, head) {
			t.Fatalf("missing wide agent icon: %q", text)
		}
		if closeX < 0 {
			closeX = tabs.CloseLocalX(0)
		}
		if !strings.HasPrefix(strings.TrimLeft(string([]rune(text)[tabs.LabelInset()+2:]), " "), newChatTitle) || tabs.CloseLocalX(0) != closeX {
			t.Fatalf("%s moved the name or close button (%d, was %d): %q", phase, tabs.CloseLocalX(0), closeX, text+"|"+strings.Repeat("w", rendering.VisibleWidth(head)))
		}
	}
}

func TestAgentStatusAutoAllowedTagsNeverRequestApproval(t *testing.T) {
	app := newFullTestApp(t)
	app.AddOrchestrator("root")
	state := app.ws.AgentMgr().Node("root").State
	state.Running, state.Thinking = true, true
	for _, decision := range []string{"auto", "allowed", "always", "denied", "reviewer-allowed", "reviewer-denied"} {
		state.PendingPermTool, state.PendingPermTag = "execute_command", decision
		app.syncAgentStatusEvent(AgentEventMsg{AgentID: "root", Type: "blocking_auto"})
		app.syncAgentStatusInventory()
		status, _ := app.ws.Status().Agent("root")
		if status.NeedsAction || status.Phase == statuscenter.AgentApproval || !strings.HasPrefix(formatAgentState(status), "Working") {
			t.Fatalf("permission result %q became approval: %+v", decision, status)
		}
	}
}

func TestAgentStatusYoloAndQuestionLifecycle(t *testing.T) {
	app := newFullTestApp(t)
	id := addBackendTestOrchestrator(t, app)
	state := app.ws.AgentMgr().Node(id).State
	state.Running = true
	state.PendingBlockID = "block-1"
	if !app.ws.SetYoloForAgent(id, true) {
		t.Fatal("could not enable backend YOLO")
	}
	app.syncAgentStatusEvent(AgentEventMsg{AgentID: id, Type: "blocking", Data: map[string]any{"operation": "execute"}})
	app.syncAgentStatusInventory()
	status, _ := app.ws.Status().Agent(id)
	if status.NeedsAction || status.Phase == statuscenter.AgentApproval {
		t.Fatalf("YOLO agent incorrectly needs approval: %+v", status)
	}
	// YOLO bypasses permission requests, not genuine questions to the user.
	app.syncAgentStatusEvent(AgentEventMsg{AgentID: id, Type: "blocking", Data: map[string]any{"operation": "questions"}})
	app.syncAgentStatusInventory()
	status, _ = app.ws.Status().Agent(id)
	if !status.NeedsAction || status.Phase != statuscenter.AgentQuestion || formatAgentState(status) != "Needs answer" {
		t.Fatalf("question lost its input state under YOLO: %+v", status)
	}
	state.PendingBlockID = ""
	app.syncAgentStatusEvent(AgentEventMsg{AgentID: id, Type: "blocking_complete"})
	app.syncAgentStatusInventory()
	status, _ = app.ws.Status().Agent(id)
	if status.NeedsAction || status.Phase == statuscenter.AgentQuestion {
		t.Fatalf("answered question still needs input: %+v", status)
	}
	if !app.ws.SetYoloForAgent(id, false) {
		t.Fatal("could not disable backend YOLO")
	}
	state.PendingBlockID = "block-2"
	app.syncAgentStatusEvent(AgentEventMsg{AgentID: id, Type: "blocking", Data: map[string]string{"operation": "execute"}})
	app.syncAgentStatusInventory()
	status, _ = app.ws.Status().Agent(id)
	if !status.NeedsAction || status.Phase != statuscenter.AgentApproval {
		t.Fatalf("real approval request was hidden: %+v", status)
	}
	state.PendingBlockID = ""
	app.syncAgentStatusEvent(AgentEventMsg{AgentID: id, Type: "permission_resolved"})
	app.syncAgentStatusInventory()
	status, _ = app.ws.Status().Agent(id)
	if status.NeedsAction || status.Phase == statuscenter.AgentApproval {
		t.Fatalf("resolved approval remained pending: %+v", status)
	}
}

func TestAgentStatusUsesOwningSessionsYoloPolicy(t *testing.T) {
	app := newFullTestApp(t)
	id := addBackendTestOrchestrator(t, app)
	if !app.ws.SetYoloForAgent(id, true) {
		t.Fatal("could not enable backend YOLO")
	}
	app.AddOrchestrator("foreground")
	state := app.ws.AgentMgr().Node(id).State
	state.Running, state.PendingBlockID = true, "background-block"
	app.syncAgentStatusEvent(AgentEventMsg{AgentID: id, Type: "blocking"})
	app.syncAgentStatusInventory()
	status, _ := app.ws.Status().Agent(id)
	if status.NeedsAction || status.Phase == statuscenter.AgentApproval {
		t.Fatalf("foreground policy replaced owning session's YOLO: %+v", status)
	}
}

func TestAgentStatusInventoryPreservesPhasesAndStableRow(t *testing.T) {
	app := newFullTestApp(t)
	app.AddOrchestrator("root")
	state := app.ws.AgentMgr().Node("root").State
	state.Running, state.Thinking = true, true
	started := time.Now().Add(-10 * time.Second)
	for _, phase := range []statuscenter.AgentPhase{statuscenter.AgentPreparing, statuscenter.AgentUploading, statuscenter.AgentWaiting, statuscenter.AgentThinking, statuscenter.AgentResponding, statuscenter.AgentTool, statuscenter.AgentChildren, statuscenter.AgentRetrying} {
		wsOf(app).Status.SetAgent(statuscenter.AgentStatusSnapshot{Ref: statuscenter.ResourceRef{ID: "root"}, Phase: phase, Detail: "phase detail", StartedAt: started})
		for range 3 {
			app.syncAgentStatusInventory()
			status, _ := app.ws.Status().Agent("root")
			if status.Phase != phase || !status.StartedAt.Equal(started) {
				t.Fatalf("inventory overwrote event phase %s: %+v", phase, status)
			}
			if phase != statuscenter.AgentRetrying && formatAgentState(status) != "Working · 10s" {
				t.Fatalf("subsecond phase leaked into row: %q", formatAgentState(status))
			}
		}
	}
}

func TestFailedChildStatusesNeverRenderAsCompleted(t *testing.T) {
	app := newFullTestApp(t)
	app.AddOrchestrator("root")
	for _, status := range []string{"failed_error", "failed_timeout", "failed_quota", "failed_policy", "crashed"} {
		app.syncAgentStatusEvent(AgentEventMsg{AgentID: "root", Type: "sub_agent_completed", Data: map[string]string{"status": status}})
		got, _ := app.ws.Status().Agent("root")
		if got.Phase != statuscenter.AgentFailed {
			t.Fatalf("%s rendered as %s", status, got.Phase)
		}
	}
}

func TestSafetyNoticeDoesNotReplaceLiveOrFinishedAgentStatus(t *testing.T) {
	const reason = "Command targets system files: /tmp/crude-tide-review-160"
	for _, outcome := range []string{"completed", "cancelled", "error"} {
		t.Run(outcome, func(t *testing.T) {
			app := newFullTestApp(t)
			app.AddOrchestrator("root")
			app.handleAgentEvent(AgentEventMsg{AgentID: "root", Type: "phase", Data: map[string]any{"name": "waiting_provider"}})
			beforeNotice, _ := app.ws.Status().Agent("root")
			app.handleAgentEvent(AgentEventMsg{AgentID: "root", Type: "safety_alert", Data: map[string]any{
				"risk": "destructive", "reason": reason,
			}})
			if afterNotice, _ := app.ws.Status().Agent("root"); afterNotice != beforeNotice {
				t.Errorf("safety notification changed the live status: %+v", afterNotice)
			}
			app.handleAgentEvent(AgentEventMsg{AgentID: "root", Type: "stream_token", Data: "Finished checking."})
			app.syncAgentStatusInventory()
			live, _ := app.ws.Status().Agent("root")
			if live.NeedsAction || live.Phase != statuscenter.AgentResponding || live.Detail == reason {
				t.Errorf("historical warning replaced live response status: %+v", live)
			}
			wantPhase, wantText := statuscenter.AgentCompleted, "Completed"
			event := AgentEventMsg{AgentID: "root", Type: "done", Data: map[string]any{"reason": outcome}}
			switch outcome {
			case "cancelled":
				wantPhase, wantText = statuscenter.AgentCancelled, "Stopped"
			case "error":
				event.Type, event.Data = "error", "Provider connection failed"
				wantPhase, wantText = statuscenter.AgentFailed, "Turn failed · details in transcript"
			}
			app.handleAgentEvent(event)
			for _, frame := range []int{1000, 8000, 20000} {
				app.SpinFrame = frame
				app.syncAgentStatusInventory()
				status, _ := app.ws.Status().Agent("root")
				if status.NeedsAction || status.Phase != wantPhase || status.Detail == reason {
					t.Errorf("terminal status overwritten by old warning: %+v", status)
				}
				if outcome == "error" && status.Detail != "Provider connection failed" {
					t.Errorf("concise presentation discarded the diagnostic: %+v", status)
				}
				app.paintShellFrame()
				line := shellBufferRow(app, app.chat.rect.Y+app.chat.rect.H-1)
				if strings.Contains(line, "Command targets") || !strings.Contains(line, wantText) {
					t.Errorf("finished strip=%q, want %q", line, wantText)
				}
			}
			notices := app.ws.Status().Notifications(false)
			found := false
			for _, notice := range notices {
				if notice.Source == "safety" && notice.Owner.ID == "root" && notice.Summary == reason {
					found = true
					if notice.Severity != statuscenter.SeverityWarning {
						t.Error("reviewable command warning was classified as a hard block")
					}
					if notice.Read || notice.Dismissed {
						t.Error("turn completion acknowledged the user's notification")
					}
				}
			}
			if !found {
				t.Fatal("safety notice was lost from notification history")
			}
			for _, issue := range app.ws.Status().Issues() {
				if issue.ID == "safety:root" && issue.ResolvedAt.IsZero() {
					t.Error("completed command assessment left an actionable issue")
				}
			}
		})
	}
}

func TestSafetyNoticesPreserveRealPermissionRequests(t *testing.T) {
	app := newFullTestApp(t)
	app.AddOrchestrator("root")
	app.syncAgentStatusEvent(AgentEventMsg{AgentID: "root", Type: "safety_alert", Data: map[string]any{
		"risk": "blocked", "reason": "Blocked disk write",
	}})
	notice, ok := wsOf(app).Status.LatestUnread(statuscenter.SeverityCritical)
	if !ok || notice.Owner.ID != "root" || notice.Summary != "Blocked disk write" {
		t.Fatal("hard block did not retain its critical notification")
	}
	state := app.ws.AgentMgr().Node("root").State
	state.Running, state.PendingBlockID = true, "permission-1"
	app.syncAgentStatusEvent(AgentEventMsg{AgentID: "root", Type: "blocking", Data: map[string]any{"operation": "execute"}})
	app.syncAgentStatusInventory()
	status, _ := app.ws.Status().Agent("root")
	if !status.NeedsAction || status.Phase != statuscenter.AgentApproval {
		t.Fatal("safety notice hid the real permission request")
	}
	state.PendingBlockID = ""
	app.syncAgentStatusEvent(AgentEventMsg{AgentID: "root", Type: "permission_resolved"})
	app.syncAgentStatusInventory()
	status, _ = app.ws.Status().Agent("root")
	if status.NeedsAction || status.Phase == statuscenter.AgentApproval {
		t.Fatal("resolved permission remained actionable")
	}
}
