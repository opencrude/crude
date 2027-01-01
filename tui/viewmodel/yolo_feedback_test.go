package viewmodel

import (
	"strings"
	"testing"

	"crude/tui/screens/decision"
	"crude/types/setting"
	"crude/workspace"
	"crude/workspace/agentstate"
	"crude/workspace/subpane"

	"crude/tui/ui"
)

func TestYoloTransitionsUseOnePathAndStayOutOfTheChat(t *testing.T) {
	app := newFullTestApp(t)
	wsOf(app).Logger = stubLogger{}
	id := addBackendTestOrchestrator(t, app)
	t.Cleanup(wsOf(app).CloseAllSessions)
	app.ActiveSession = app.ws.SessionsByAgent()[id]
	app.AgentView.SetActive(id)
	state := app.ws.AgentMgr().Node(id).State
	app.executeSlashCommand("/yolo")
	projection := app.activeSessionProjection()
	app.resolveSessionDecision(decision.ResultMsg{Target: projection.decision, Purpose: "yolo", Confirmed: true})
	if !app.ws.YoloForAgent(id) {
		t.Fatal("confirmed policy did not reach backend")
	}
	app.executeSlashCommand("/yolo")
	if app.ws.YoloForAgent(id) {
		t.Fatal("/yolo did not restore the owning session's approval policy")
	}
	if messages := state.Messages.Messages(); len(messages) != 0 {
		t.Fatalf("the chat has rows about its access: %+v", messages)
	}
	app.executeSlashCommand("/yolo")
	app.resolveSessionDecision(decision.ResultMsg{Target: projection.decision, Purpose: "yolo", Confirmed: false})
	app.resolveSessionDecision(decision.ResultMsg{Target: projection.decision, Purpose: "yolo", Confirmed: true})
	if len(state.Messages.Messages()) != 0 || app.ws.YoloForAgent(id) {
		t.Fatal("cancel or stale confirmation changed policy/transcript")
	}
}

// Full Access in one chat reaches the others and the next one, until a person
// takes it back in any of them. Security can keep it in one chat.
func TestFullAccessIsForAllChatsUnlessSecurityKeepsItInOne(t *testing.T) {
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, "http://127.0.0.1:1", func(ws *workspace.Workspace) {
		ws.OnAppPreferencesCommit = func(edits []setting.Edit) (setting.App, error) {
			next := ws.AppDefaults()
			err := setting.ApplyEdits(&next, edits)
			return next, err
		}
	}), t.TempDir())
	app, shells := shell.app, []remoteJourneyShell{shell}
	first, second := remoteJourneyCreate(t, shell), remoteJourneyCreate(t, shell)
	set := func(id string, enabled bool) { t.Helper(); runAppCommand(t, app, app.setAgentYolo(id, enabled)) }

	set(first, true)
	remoteJourneyUntil(t, shells, func() bool { return app.ws.YoloForAgent(first) && app.ws.YoloForAgent(second) })
	later := remoteJourneyCreate(t, shell)
	remoteJourneyUntil(t, shells, func() bool { return app.ws.YoloForAgent(later) })
	if question, _ := app.fullAccessQuestion(); !strings.Contains(question, "all chats") {
		t.Fatalf("the question hides its reach: %q", question)
	}
	set(later, false)
	remoteJourneyUntil(t, shells, func() bool {
		return !app.ws.YoloForAgent(first) && !app.ws.YoloForAgent(second) && !app.ws.YoloForAgent(later)
	})

	before := app.ws.AppDefaults()
	after := setting.CloneApp(before)
	after.Safety.FullAccessIn = setting.FullAccessOneChat
	runAppCommand(t, app, app.saveSettingsShortcut(setting.ScopeApplication, setting.Edits(before, after), "", nil, 0))
	remoteJourneyUntil(t, shells, func() bool { return !app.ws.AppDefaults().Safety.FullAccessShared() })
	set(first, true)
	remoteJourneyUntil(t, shells, func() bool { return app.ws.YoloForAgent(first) })
	if app.ws.YoloForAgent(second) || app.ws.AppDefaults().Safety.FullAccess {
		t.Fatal("one chat gave its Full Access to others")
	}
}

func TestYoloScopesToOwningRootAndCompleteDescendantTree(t *testing.T) {
	app := newFullTestApp(t)
	wsOf(app).Logger = stubLogger{}
	first := addBackendTestOrchestrator(t, app)
	second := addBackendTestOrchestrator(t, app)
	t.Cleanup(wsOf(app).CloseAllSessions)
	pane := app.ws.PaneMgr().Ensure("child", subpane.PaneAgent, "child")
	childState := agentstate.New("child", pane.Messages, app.ws.Logger())
	app.ws.AgentMgr().AddSubAgent("child", first, "Child", "model", "researcher", childState)

	if !app.ws.SetYoloForAgent("child", true) {
		t.Fatal("could not enable YOLO through child owner")
	}
	if !app.ws.YoloForAgent(first) || !app.ws.YoloForAgent("child") || app.ws.YoloForAgent(second) {
		t.Fatal("YOLO did not stay within the first root's session tree")
	}
	app.enqueueAgentConfirmation(agentPromptRequest{kind: agentPromptConfirmation, agentID: "child", blockID: "child-yolo", question: "Allow write?"})
	if app.agents.prompt != nil || app.overlayHost.IsOpen(ui.OverlayAgentPrompt) {
		t.Fatal("YOLO descendant still presented a confirmation")
	}
	if !app.ws.SetYoloForAgent(second, true) || !app.ws.SetYoloForAgent(first, false) {
		t.Fatal("could not update independent session policies")
	}
	if app.ws.YoloForAgent(first) || app.ws.YoloForAgent("child") || !app.ws.YoloForAgent(second) {
		t.Fatal("changing the first session leaked into the second session")
	}
}

func TestAgentFailurePublishesOneNoticeForItsActualOwner(t *testing.T) {
	app := newFullTestApp(t)
	app.AddOrchestrator("background")
	app.ws.AgentMgr().Node("background").State.Running = true
	app.AddOrchestrator("foreground")
	cmd := app.handleAgentEvent(AgentEventMsg{AgentID: "background", Type: "error", Data: "history sync failed"})
	if cmd != nil {
		cmd()
	}
	notices := app.ws.Status().Notifications(false)
	if len(notices) != 1 || notices[0].Owner.ID != "background" || strings.Contains(notices[0].Detail, "history sync failed") || len(notices[0].Actions) != 1 || notices[0].Actions[0].ID != "status.switch" {
		t.Fatalf("diagnostic was duplicated or attributed to foreground: %+v", notices)
	}
	messages := app.ws.AgentMgr().Node("background").State.Messages.Messages()
	if len(messages) == 0 || messages[len(messages)-1].Content != "history sync failed" {
		t.Fatal("the canonical transcript lost the original diagnostic")
	}
}
