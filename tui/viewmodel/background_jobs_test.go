package viewmodel

import (
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/internal/providersim"
	"crude/tui/rendering"
	"crude/tui/screens/backgroundjobs"
	"crude/tui/ui"
	"crude/types/setting"
	"crude/types/statuscenter"
	"crude/workspace"
	"crude/workspace/agentstate"
	"crude/workspace/commandrun"
)

func TestBackgroundJobMouseTerminationKeepsOtherJobsAndSessionAlive(t *testing.T) {
	helper := fmt.Sprintf(`CRUDE_JOB_UI_HELPER=1 %q -test.run=^TestBackgroundJobCommandHelperProcess$`, os.Args[0])
	if runtime.GOOS == "windows" {
		helper = fmt.Sprintf(`set "CRUDE_JOB_UI_HELPER=1"&&"%s" -test.run=^TestBackgroundJobCommandHelperProcess$`, os.Args[0])
	}
	var requests atomic.Int32
	server := providersim.New(t, providersim.WithModels(providersim.Chat, "test-model"))
	server.Respond(func(providersim.Request) providersim.Turn {
		if requests.Add(1) == 1 {
			return simulatedCalls(
				simulatedCall("selected-job", "async_execute_command", map[string]string{"command": helper, "handle": "selected-job"}),
				simulatedCall("neighbor-job", "async_execute_command", map[string]string{"command": helper, "handle": "neighbor-job"}),
			)
		}
		return simulatedAnswer("Session remains usable")
	})
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	app := newFullTestApp(t)
	wsOf(app).Logger = &testLogger{}
	wsOf(app).RootPath, wsOf(app).WorkspaceDir = t.TempDir(), t.TempDir()
	wsOf(app).SetAppDefaults(setting.App{LocalHistory: setting.LocalHistory{Enabled: "off"}})
	config := testAccountConfig()
	account := config.Accounts["test"]
	template := account.Connection
	template.ProviderURL = server.BaseURL(providersim.Chat)
	account.Connection = template
	config.Accounts["test"] = account
	profile := config.Agents.Profiles[config.Agents.ActiveProfile]
	main := profile.Categories[session.CategoryDefault]
	main.ModelSupportsTools = true
	profile.Categories[session.CategoryDefault] = main
	config.Agents.Profiles[config.Agents.ActiveProfile] = profile
	config.Memory = setting.Memory{AutoRecall: "off", AutoExtract: "off", Consolidation: "off"}
	if runtime.GOOS == "windows" {
		config.Agents.Shell = "cmd" // the helper command is a cmd.exe command line
	}
	wsOf(app).SessionsByID = make(map[string]*workspace.Session)
	wsOf(app).SessionsByAgent = make(map[string]*workspace.Session)
	owner, err := wsOf(app).CreateSession(config, home)
	if err != nil {
		t.Fatal(err)
	}
	defer wsOf(app).CloseAllSessions()
	sender := &latencyEventSender{ctx: t.Context(), events: make(chan AgentEventMsg, 4096)}
	orchestrator, err := wsOf(app).StartOrchestrator(owner.SessionID, sender)
	if err != nil {
		t.Fatal(err)
	}
	app.AddOrchestrator(orchestrator.ID)
	backend := app.ws.BackendSession(owner.SessionID)
	backend.SetYolo(true)
	if !backend.SubmitInput(orchestrator.ID, provider.PlainInput("start independent commands")) {
		t.Fatal("turn not admitted")
	}
	commands := make(map[string]commandrun.Info)
	turnEnded := false
	consume := func(event AgentEventMsg) {
		if event.Type == workspace.NoticeAsyncCommandStatus {
			wsOf(app).ApplyAgentNotice(workspace.AgentNotice{AgentID: event.AgentID, Type: event.Type, Commands: event.Data.([]commandrun.Info)})
		}
		app.handleAgentEvent(event)
		if event.Type == "done" {
			turnEnded = true
			status, _ := app.ws.Status().Agent(orchestrator.ID)
			if status.Phase != statuscenter.AgentBackground || app.ws.AgentActivity(orchestrator.ID).Active {
				t.Fatalf("finished check while commands can wake the agent: %+v", status)
			}
		}
		if event.Type == "error" {
			t.Fatalf("backend error: %v", event.Data)
		}
		if event.Type == "async_command_status" {
			for _, command := range event.Data.([]commandrun.Info) {
				commands[command.Handle] = command
			}
		}
	}
	deadline := time.After(10 * time.Second)
	for len(commands) != 2 || !turnEnded {
		select {
		case event := <-sender.events:
			consume(event)
		case <-deadline:
			t.Fatal("background commands did not appear")
		}
	}
	app.width, app.height = 120, 35
	app.compositor.Resize(app.width, app.height)
	app.Tree.Visible = false
	projection := app.activeSessionProjection()
	app.View()
	if tab := app.tabStatus(*app.Win.ActiveTab()); tab.NerdIcon != ui.JobsIcon.Nerd || tab.Pulse || app.agentStatus(orchestrator.ID) != "2 background commands running" {
		t.Fatalf("tab does not distinguish background commands from an active or finished turn: %+v", tab)
	}
	if rows := app.chatRows(&app.agents.chats, false); len(rows) < 2 || rows[1].Detail != agentBackgroundIcon.ForFont(app.rootHost.Tokens().NerdFont()) || !strings.Contains(strings.ToLower(rows[1].Tooltip), "background") {
		t.Fatalf("Agents list lost the running commands: %+v", rows)
	}
	var button ui.Component
	for _, child := range app.activeSessionProjection().backgroundJobs.Children() {
		if strings.Contains(child.Semantics().Label, "selected-job") {
			button = child
		}
	}
	if button == nil {
		t.Fatal("selected command has no terminate button")
	}
	bounds, _ := projection.deckHost.ScreenRect(button.ID())
	click := tea.MouseClickMsg{X: app.sessions.deckRect.X + bounds.X + 1, Y: app.sessions.deckRect.Y + bounds.Y, Button: tea.MouseLeft}
	_, command := app.dispatchMouseClick(click)
	if command == nil {
		t.Fatal("mouse activation dropped termination command")
	}
	if !projection.deckFocused {
		t.Fatal("button click failed to retain keyboard focus")
	}
	// The row answers the press itself, before the stop reaches the owner.
	app.forceFrame()
	if shown := rendering.StripAnsi(app.View().RenderContent()); !strings.Contains(shown, "Stopping") {
		t.Fatalf("Stop shows no effect:\n%s", shown)
	}
	app.dispatchMouseRelease(tea.MouseReleaseMsg{X: click.X, Y: click.Y, Button: tea.MouseLeft})
	app.ActiveSession = &workspace.Session{SessionID: "other-session"}
	command()
	if app.ActiveSession == owner {
		t.Fatal("inactive termination changed the active session")
	}
	app.ActiveSession = owner
	for commands["selected-job"].Status != commandrun.AsyncKilled {
		select {
		case event := <-sender.events:
			consume(event)
		case <-deadline:
			t.Fatal("selected command was not terminated")
		}
	}
	if commands["neighbor-job"].Status != commandrun.AsyncRunning || app.ws.AgentMgr().Node(orchestrator.ID) == nil {
		t.Fatal("termination killed another command or its session")
	}
	if app.agentStatus(orchestrator.ID) != "Background command running" {
		t.Fatal("stopping one command hid its neighbor")
	}
	app.forceFrame()
	view := app.View()
	painted := rendering.StripAnsi(view.RenderContent())
	if !strings.Contains(painted, "Stopped") || !strings.Contains(painted, "neighbor-job") {
		t.Fatalf("owning panel did not show the individual terminal status:\n%s", painted)
	}
	if !backend.SubmitInput(orchestrator.ID, provider.PlainInput("continue this session")) {
		t.Fatal("terminated command made session unable to accept another turn")
	}
	for requests.Load() < 3 || orchestrator.TurnActive() {
		select {
		case event := <-sender.events:
			consume(event)
		case <-time.After(time.Millisecond):
		case <-deadline:
			t.Fatal("session follow-up turn did not finish")
		}
	}
}

func TestBackgroundJobCommandHelperProcess(t *testing.T) {
	if os.Getenv("CRUDE_JOB_UI_HELPER") == "1" {
		time.Sleep(30 * time.Second)
	}
}

func TestBackgroundJobRejectsWrongProjectionOrSettledRow(t *testing.T) {
	app := newFullTestApp(t)
	owner := &workspace.Session{SessionID: "session"}
	app.ws.AgentMgr().AddOrchestrator("root", &agentstate.State{})
	wsOf(app).SessionsByAgent = map[string]*workspace.Session{"root": owner}
	app.ActiveSession = owner
	now := time.Now()
	command := commandrun.Info{Handle: "job", PID: 123, StartedAt: now, Status: commandrun.AsyncRunning}
	app.updateSessionBackgroundJobs("root", []commandrun.Info{command}, now)
	job := backgroundjobs.Job{SessionID: owner.SessionID, OwnerID: "root", Handle: command.Handle, PID: command.PID, StartedAt: now, Status: "running"}
	wrong := backgroundjobs.New(app.Theme)
	wrong.SetJobs([]backgroundjobs.Job{job}, now)
	if app.currentJob(wrong, job) {
		t.Fatal("another table claimed the execution")
	}
	local, all := app.activeSessionProjection().backgroundJobs, app.sessions.projections.jobs
	if !app.currentJob(local, job) || !app.currentJob(all, job) {
		t.Fatal("job not actionable in both tables")
	}
	command.Status, command.EndedAt = commandrun.AsyncCompleted, now
	app.updateSessionBackgroundJobs("root", []commandrun.Info{command}, now)
	if app.currentJob(local, job) || app.currentJob(all, job) {
		t.Fatal("settled row retained Stop")
	}
	job.Status = "completed"
	if !app.currentJob(local, job) || !app.currentJob(all, job) {
		t.Fatal("recent job lost output")
	}
	command.StartedAt = now.Add(time.Second)
	app.updateSessionBackgroundJobs("root", []commandrun.Info{command}, now)
	if app.currentJob(local, job) || app.currentJob(all, job) {
		t.Fatal("handle and PID reuse retargeted the old action")
	}
}

func TestBackgroundJobNoticesOnlyUpdateShellProjection(t *testing.T) {
	app := newFullTestApp(t)
	owner := &workspace.Session{SessionID: "session"}
	app.ws.AgentMgr().AddOrchestrator("root", &agentstate.State{})
	wsOf(app).SessionsByAgent = map[string]*workspace.Session{"root": owner}
	app.ActiveSession = owner
	now := time.Now()
	commands := []commandrun.Info{
		{Handle: "failed-job", Command: "test failed command", PID: 123, StartedAt: now.Add(-time.Second), EndedAt: now, Status: commandrun.AsyncFailed, Error: "exit status 1"},
		{Handle: "running-job", Command: "test running command", PID: 124, StartedAt: now, Status: commandrun.AsyncRunning},
	}
	center := wsOf(app).Status
	version := center.Version()
	for range 200 {
		app.presentAgentNotice(workspace.AgentNotice{Type: workspace.NoticeAsyncCommandStatus, AgentID: "root", Commands: commands})
	}
	if center.Version() != version || len(center.Notifications(true)) != 0 || len(center.Operations()) != 0 {
		t.Fatalf("shell projection wrote canonical command status: version %d -> %d; notices=%d operations=%d",
			version, center.Version(), len(center.Notifications(true)), len(center.Operations()))
	}
	p := app.activeSessionProjection()
	if p.backgroundJobs == nil || p.backgroundJobs.VisibleCount() != 2 || app.sessions.projections.jobs.RunningCount() != 1 {
		t.Fatal("command status was not projected into the background jobs panel")
	}
	app.width, app.height = 120, 35
	app.compositor.Resize(app.width, app.height)
	app.Tree.Visible = false
	app.forceFrame()
	painted := rendering.StripAnsi(app.View().RenderContent())
	if !strings.Contains(painted, "failed-job") || !strings.Contains(painted, "Failed") || !strings.Contains(painted, "running-job") {
		t.Fatalf("projected command rows missing from rendered panel:\n%s", painted)
	}
}
