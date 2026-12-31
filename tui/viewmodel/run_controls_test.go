package viewmodel

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/tui/rendering"
	"crude/tui/screens/agentrail"
	"crude/tui/screens/workspacehub"
	"crude/tui/ui"
	"crude/types/conversation"
	"crude/types/setting"
	"crude/types/statuscenter"
	"crude/workspace"
	"crude/workspace/commandrun"
)

func clickActivityControl(t *testing.T, app *App, label string) {
	t.Helper()
	app.View()
	chat := app.ensureMainPanes().agentView(app.activeAgentTabID()).chat
	for _, b := range chat.Children() {
		if b.Semantics().Label != label {
			continue
		}
		r, ok := app.screenRectOf(b.ID())
		if !ok || r.Empty() {
			t.Fatal("unmounted action", label)
		}
		rowJourneyClick(t, app, r.X+r.W/2, r.Y, tea.MouseLeft)
		return
	}
	t.Fatalf("missing %s: %s", label, rendering.StripAnsi(app.View().RenderContent()))
}

func TestActivityStopKeepsDraftAndTargetsShownTurn(t *testing.T) {
	app, p := setupSessionDeckApp(t)
	app.Tree.Visible = false
	app.setFocusInput()
	state := app.ws.AgentMgr().Node("agent").State
	state.Running = true
	app.composer.input.SetInput("preserve my follow-up")
	app.forceFrame()
	clickActivityControl(t, app, "Stop agent")
	if !p.deckFocused || len(app.agents.stopping) != 1 || state.Cancelling {
		t.Fatal("missing safe Stop confirmation")
	}
	confirmStop(t, app, state)
	if !state.Cancelling || app.composer.input.Value() != "preserve my follow-up" {
		t.Fatal("Stop consumed the draft or did not cancel")
	}
	app.View()
	for _, b := range app.ensureMainPanes().agentView("agent").chat.Children() {
		if b.Semantics().Label == "Stop agent" {
			t.Fatal("stopping still has a Stop action")
		}
	}
}

func TestActivityStopRejectsReplacedTurnAndDoesNotDuplicatePhoneStop(t *testing.T) {
	app, _ := setupSessionDeckApp(t)
	app.Tree.Visible = false
	app.setFocusInput()
	state := app.ws.AgentMgr().Node("agent").State
	state.Running = true
	state.TurnIdentity.Generation = 1
	paneJourneySize(app, 32, 20)
	app.View()
	if app.compactPrimary().Action != "phone.stop" {
		t.Fatal("empty compact draft has no Stop target")
	}
	chat := app.ensureMainPanes().agentView("agent").chat
	for _, b := range chat.Children() {
		if b.Semantics().Label == "Stop agent" {
			t.Fatal("Stop appears in both the activity row and the empty composer")
		}
	}
	app.composer.input.SetInput("a new note")
	app.forceFrame()
	app.View()
	var stale *ui.Action
	for _, b := range chat.Children() {
		if b.Semantics().Label == "Stop agent" {
			stale = b.Handle(ui.EventContext{}, ui.KeyEvent(tea.KeyPressMsg{Code: tea.KeyEnter})).Action
		}
	}
	if stale == nil || app.compactPrimary().Action != "phone.send" {
		t.Fatal("writing a note should keep Stop and submission independently reachable")
	}
	state.TurnIdentity.Generation++
	app.handleHostAction(stale)
	if len(app.agents.stopping) != 0 || state.Cancelling || app.composer.input.Value() != "a new note" {
		t.Fatal("stale Stop affected the next turn")
	}
}

func TestActivityJobsAcrossSessionsCompactAndReachable(t *testing.T) {
	app, _ := setupSessionDeckApp(t)
	now := time.Now()
	list := make([]commandrun.Info, 22)
	for i := range list {
		list[i] = commandrun.Info{Handle: fmt.Sprintf("job-%02d", i), PID: 100 + i, Command: fmt.Sprintf("check %02d", i), Status: commandrun.AsyncRunning, StartedAt: now.Add(time.Duration(i) * time.Millisecond)}
	}
	app.updateSessionBackgroundJobs("agent", list, now)
	other := &workspace.Session{SessionID: "second", Settings: workspace.NewSessionSettingsState(setting.Settings{}, setting.Settings{}, nil)}
	selectDeckSession(t, app, other, "second-agent")
	app.updateSessionBackgroundJobs("second-agent", []commandrun.Info{{Handle: "job-00", PID: 200, Command: "watch final", StartedAt: now.Add(time.Second), Status: commandrun.AsyncRunning}}, now)
	app.Tree.Visible = false
	paneJourneySize(app, 92, 20)
	app.setFocusInput()
	app.composer.input.SetInput("keep draft")
	app.ws.Status().Notify(statuscenter.NotificationRecord{Summary: "Check the project"})
	app.forceFrame()
	before := rendering.StripAnsi(app.View().RenderContent())
	p := app.activeSessionProjection()
	if app.sessions.deckRect.Empty() || p.deckFocused || !strings.Contains(before, "watch final") || strings.Contains(before, "check 00") {
		t.Fatalf("the chat needs its own passive table:\n%s", before)
	}
	clickWorkspaceCount(t, app, "workspace.jobs", "23")
	jobs := app.sessions.projections.jobs
	if !app.workspacePageShown(workspacehub.TabJobs) || app.ws.Status().UnreadCount() != 1 || jobs == p.backgroundJobs || !p.deck.IsOpen() {
		t.Fatal("Jobs replaced the session table or read Notices")
	}
	for i := range 30 {
		r, ok := app.mountedRowRect(jobs)
		if !ok || r.Empty() {
			t.Fatal("workspace table is not mounted")
		}
		painted := paneJourneyText(app, r)
		if i == 0 && !strings.Contains(painted, "check 00") {
			t.Fatalf("missing first session: %s", painted)
		}
		if strings.Contains(painted, "watch final") {
			break
		}
		if i == 29 {
			t.Fatalf("cannot reach final job: %s", painted)
		}
		var next ui.Rect
		for _, c := range jobs.Children() {
			if c.Semantics().Label == "Next jobs" {
				next, _ = app.screenRectOf(c.ID())
			}
		}
		if next.Empty() {
			t.Fatalf("no next control: %s", painted)
		}
		rowJourneyClick(t, app, next.X+1, next.Y, tea.MouseLeft)
	}
	clickWorkspaceCount(t, app, "workspace.notices", "1")
	if !app.workspacePageShown(workspacehub.TabNotices) || app.ws.Status().UnreadCount() != 0 {
		t.Fatal("notice indicator did not open Notices")
	}
	rowJourneyKey(t, app, tea.KeyEsc)
	if app.workspaceHubShown() || !p.deck.IsOpen() || app.composer.input.Value() != "keep draft" {
		t.Fatal("closing workspace lost the table or consumed the draft")
	}
}

// clickWorkspaceCount presses a workspace count: its footer control, or on a
// phone the drawer row that carries the count as its badge.
func clickWorkspaceCount(t *testing.T, app *App, action, count string) {
	t.Helper()
	app.View()
	if app.phoneChrome() {
		label := map[string]string{"workspace.jobs": "Jobs", "workspace.tools": "MCP servers", "workspace.notices": "Notices"}[action]
		app.openNavigationDrawer()
		settleDrawer(t, app)
		r := drawerRow(t, app, label)
		for _, row := range app.drawer.screen.Children() {
			if sem := row.Semantics(); sem.Label == label && sem.Value == count {
				rowJourneyClick(t, app, r.X+r.W/2, r.Y, tea.MouseLeft)
				return
			}
		}
		t.Fatalf("the drawer has no %s row with %s: %s", label, count, rendering.StripAnsi(app.View().RenderContent()))
	}
	if id := strings.TrimPrefix(action, "workspace."); app.agentRailWidth() > 0 {
		// The bar at the right edge has these pages, and its tooltip the count.
		r, ok := app.screenRectOf(ui.NewID(agentrail.ScreenID, id))
		rail, _ := app.screenRectOf(agentrail.ScreenID)
		if place, shown := app.activity.rail.PlaceAt(r.Y - rail.Y); !ok || !shown || !strings.Contains(place.Label, strings.TrimPrefix(count, "@")) {
			t.Fatalf("the rail has no %s with %s: %+v", id, count, place)
		}
		rowJourneyClick(t, app, r.X+2, r.Y+r.H-1, tea.MouseLeft)
		return
	}
	r, ok := app.footerSegmentRect(action)
	if !ok || r.Empty() || !strings.Contains(paneJourneyText(app, r), count) {
		t.Fatalf("missing %s %s: %s", action, count, rendering.StripAnsi(app.View().RenderContent()))
	}
	rowJourneyClick(t, app, r.X+r.W/2, r.Y+r.H/2, tea.MouseLeft)
}

func TestWorkspaceJobsFromFile(t *testing.T) {
	for _, width := range []int{120, 44, 32} {
		app, _ := setupSessionDeckApp(t)
		wsOf(app).RootPath = t.TempDir()
		openEditorTabs(t, app, "current.txt")
		file := app.Win.ActiveTab().ID
		now := time.Now()
		jobs := []commandrun.Info{{Handle: "first", Command: "go test", StartedAt: now, Status: commandrun.AsyncRunning}, {Handle: "second", Command: "build", StartedAt: now, EndedAt: now, Status: commandrun.AsyncCompleted}}
		app.updateSessionBackgroundJobs("agent", jobs, now)
		app.ws.Status().Notify(statuscenter.NotificationRecord{Summary: "One notice"})
		paneJourneySize(app, width, 24)
		if width == 32 {
			useFinger(t, app, true)
		}
		clickWorkspaceCount(t, app, "workspace.jobs", "1")
		if app.Win.ActiveTab().ID != file || !app.workspacePageShown(workspacehub.TabJobs) || app.ws.Status().UnreadCount() != 1 {
			t.Fatalf("%d: lost the file or opened Notices", width)
		}
		jobs[0].Status, jobs[0].EndedAt = commandrun.AsyncCompleted, now
		app.updateSessionBackgroundJobs("agent", jobs, now)
		app.View()
		if _, ok := app.footerSegmentRect("workspace.jobs"); ok || app.sessions.projections.jobs.VisibleCount() != 2 {
			t.Fatal("settled work counted as running or disappeared too soon")
		}
		app.refreshSessionBackgroundJobs(now.Add(16 * time.Second))
		app.View()
		if !strings.Contains(shellText(app), "No background jobs") {
			t.Fatal("expiry left stale rows")
		}
	}
}

// TestRunControlsVisualAcceptance shows real chat controls without a provider,
// microphone or child process. F2 opens Workspace Jobs and F9 exits the fixture.
func TestRunControlsVisualAcceptance(t *testing.T) {
	if os.Getenv("CRUDE_VISUAL_RUN_CONTROLS") != "1" {
		t.Skip("requires tuishot")
	}
	app, _ := setupSessionDeckApp(t)
	wsOf(app).Logger = stubLogger{}
	app.Tree.Visible = false
	app.onboarding.trust.askedOwner, app.onboarding.trust.askedGen = app.ws, app.workspaces.switchGen.Load()
	settings := app.ws.AppDefaults()
	settings.UI.UseNerdFont, settings.UI.ShowIcons = new(true), new(true)
	wsOf(app).SetAppDefaults(settings)
	app.ApplyThemePreset("dark")
	app.setFocusInput()
	now := time.Now()
	state := app.ws.AgentMgr().Node("agent").State
	state.Running = true
	state.Messages.AppendMessage(conversation.Message{Role: conversation.RoleUser, Content: "Check the project before release.", Time: now})
	state.Messages.AppendMessage(conversation.Message{Role: conversation.RoleAssistant, Content: "The build and tests are running. I am checking the documentation.", Time: now})
	app.syncAgentMessages("agent", true)
	wsOf(app).Status.SetAgent(statuscenter.AgentStatusSnapshot{Ref: statuscenter.ResourceRef{ID: "agent", SessionID: "session"}, Phase: statuscenter.AgentWaiting, StartedAt: now})
	var jobs []commandrun.Info
	for i, name := range []string{"go test ./...", "go build ./cmd/editor", "npm run docs", "npm run preview", "go vet ./...", "npm run lint", "npm run watch"} {
		jobs = append(jobs, commandrun.Info{Handle: []string{"tests", "build", "docs", "preview", "vet", "lint", "watch"}[i], Command: name, Status: commandrun.AsyncRunning, StartedAt: now.Add(time.Duration(i-10) * time.Second)})
	}
	if os.Getenv("CRUDE_VISUAL_SINGLE_JOB") == "1" {
		jobs = jobs[:1]
		app.applyObservedCapabilitySnapshot(activitySnapshot("agent"), nil, false)
	}
	app.updateSessionBackgroundJobs("agent", jobs, now)
	app.ws.Status().Notify(statuscenter.NotificationRecord{Summary: "Review the release notes"})
	app.composer.input.SetInput("Check the release notes too.")
	model := &runControlsVisual{App: app}
	program := tea.NewProgram(model, tea.WithWidthMethod(ansi.GraphemeWidth))
	app.SetProgram(program)
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
	if app.composer.input.Value() != "Check the release notes too." || state.Cancelling {
		t.Fatal("draft or agent changed")
	}
}

type runControlsVisual struct{ captureShell }

func (m *runControlsVisual) Init() tea.Cmd { return tickCmd() }
func (m *runControlsVisual) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyPressMsg); ok {
		switch key.Code {
		case tea.KeyF9:
			return m, tea.Quit
		case tea.KeyF3:
			return m, m.App.showWorkspacePage(workspacehub.TabTools)
		case tea.KeyF2:
			return m, m.App.showWorkspacePage(workspacehub.TabJobs)
		}
	}
	_, cmd := m.App.Update(msg)
	return m, cmd
}

func TestJobsPaletteAndSessionRemoval(t *testing.T) {
	app, p := setupSessionDeckApp(t)
	if app.paletteCommandAvailable("view.jobs") {
		t.Fatal("empty Jobs command")
	}
	now := time.Now()
	app.updateSessionBackgroundJobs("agent", []commandrun.Info{{Handle: "queue", Command: "watch queue", PID: 1, StartedAt: now, Status: commandrun.AsyncRunning}}, now)
	if !app.paletteCommandAvailable("view.jobs") {
		t.Fatal("missing Jobs command")
	}
	app.executePaletteCommand("view.jobs")
	app.View()
	if !app.termDockOwnsKeys() || !app.workspacePageShown(workspacehub.TabJobs) || !p.deck.IsOpen() {
		t.Fatal("palette did not focus Workspace Jobs alongside the session deck")
	}
	rowJourneyKey(t, app, tea.KeyTab)
	if !strings.Contains(string(app.rootHost.Focused()), "command/") {
		t.Fatalf("Tab did not enter the list: %v", app.rootHost.Focused())
	}
	rowJourneyKey(t, app, tea.KeyEsc)
	if !p.deck.IsOpen() || app.workspaceHubShown() || !app.paletteCommandAvailable("view.jobs") {
		t.Fatal("Esc must hide Workspace, not the live table")
	}
	app.sessions.projections.Remove(app.ActiveSession)
	if app.paletteCommandAvailable("view.jobs") {
		t.Fatal("removed session left jobs behind")
	}
}

func TestJobsDeckHugsShortTables(t *testing.T) {
	app, projection := setupSessionDeckApp(t)
	now := time.Now()
	jobs := []commandrun.Info{{Handle: "build", Command: "go build", StartedAt: now, Status: commandrun.AsyncRunning},
		{Handle: "lint", Command: "go vet", StartedAt: now, Status: commandrun.AsyncRunning}}
	for _, n := range []int{1, 2, 1} {
		app.updateSessionBackgroundJobs("agent", jobs[:n], now)
		paneJourneySize(app, 124, 36)
		text := shellText(app)
		if bounds := projection.backgroundJobs.Bounds(); bounds.H != 1+n || app.sessions.deckRect.H != 2+n || !strings.Contains(text, "go build") {
			t.Fatalf("%d jobs: deck %v body %v should end at last job\n%s", n, app.sessions.deckRect, bounds, text)
		}
	}
}

func TestJobsJoinedDeckAndRowMenu(t *testing.T) {
	app, p := setupSessionDeckApp(t)
	paneJourneySize(app, 130, 38)
	app.openSessionSettings()
	now := time.Now()
	app.updateSessionBackgroundJobs("agent", []commandrun.Info{{Handle: "verify", Command: "go test", StartedAt: now, Status: commandrun.AsyncRunning}}, now)
	if p.deck.Count() != 2 || p.deck.Active().Content != p.settings {
		t.Fatal("Jobs did not join the open settings deck")
	}
	clickPresentedPromptText(t, app, "Background jobs")
	if p.deck.Active().Content != p.backgroundJobs || !strings.Contains(shellText(app), "go test") {
		t.Fatalf("job tab is not usable: %s", shellText(app))
	}
	for _, button := range []tea.MouseButton{tea.MouseLeft, tea.MouseRight} {
		x, y, ok := presentedTextAt(app, "Running")
		if !ok {
			t.Fatal("no status")
		}
		rowJourneyClick(t, app, x+2, y, button)
		if app.LastContextMenu == nil || app.LastContextMenu.Title != "verify" {
			t.Fatalf("%v: status menu missed the session job", button)
		}
		rowJourneyKey(t, app, tea.KeyEsc)
	}
	clickPresentedPromptText(t, app, "Session Settings")
	if p.deck.Active().Content != p.settings {
		t.Fatal("could not return to Settings")
	}
	app.updateSessionBackgroundJobs("agent", nil, now)
	if p.deck.Count() != 1 || p.deck.Active().Content != p.settings {
		t.Fatal("empty inventory closed another panel")
	}
}

func TestJobsWorkspaceKeyboardAndStatusMenu(t *testing.T) {
	app, _ := setupSessionDeckApp(t)
	paneJourneySize(app, 124, 40)
	now := time.Now()
	app.updateSessionBackgroundJobs("agent", []commandrun.Info{{Handle: "verify", Command: "go test", StartedAt: now, Status: commandrun.AsyncRunning}}, now)
	clickWorkspaceCount(t, app, "workspace.jobs", "1")
	for range 4 {
		rowJourneyKey(t, app, tea.KeyTab)
	}
	if app.rootHost.Focused() != workspacehub.StripID {
		t.Errorf("could not Tab back to Workspace: %s", app.rootHost.Focused())
	}
	jobs := app.sessions.projections.jobs
	r, ok := app.mountedRowRect(jobs)
	if !ok {
		t.Fatal("no Jobs page")
	}
	for y := 0; y < r.H; y++ {
		if job, ok := jobs.JobAtRow(y); ok {
			anchor := jobs.MenuAnchor(job)
			rowJourneyClick(t, app, r.X+anchor.X, r.Y+anchor.Y, tea.MouseLeft)
			if app.LastContextMenu == nil || app.LastContextMenu.Title != "verify · Main Agent" {
				t.Fatal("did not open workspace status menu")
			}
			return
		}
	}
	t.Fatal("could not find job")
}

func TestJobsIndicatorsAndAgentActionsFit(t *testing.T) {
	for _, size := range [][2]int{{109, 32}, {44, 18}, {32, 20}} {
		app, p := setupSessionDeckApp(t)
		settings := app.ws.AppDefaults()
		settings.UI.UseNerdFont, settings.UI.ShowIcons = new(true), new(true)
		wsOf(app).SetAppDefaults(settings)
		app.ApplyThemePreset("dark")
		app.setFocusInput()
		app.ws.AgentMgr().Node("agent").State.Running = true
		app.composer.input.SetInput("check this")
		now := time.Now()
		jobs := make([]commandrun.Info, 7)
		for i := range jobs {
			jobs[i] = commandrun.Info{Handle: fmt.Sprintf("tests-%d", i), Command: fmt.Sprintf("go test ./pkg%d", i), StartedAt: now, Status: commandrun.AsyncRunning}
		}
		app.updateSessionBackgroundJobs("agent", jobs, now)
		app.ws.Status().Notify(statuscenter.NotificationRecord{Summary: "Review this"})
		app.applyObservedCapabilitySnapshot(activitySnapshot("agent"), nil, false)
		paneJourneySize(app, size[0], size[1])
		if !strings.Contains(shellText(app), "Running") || !strings.Contains(shellText(app), "check this") {
			t.Fatalf("%v: status or composer clipped:\n%s", size, shellText(app))
		}
		for action, want := range map[string]string{"workspace.jobs": "7", "workspace.notices": "1", "workspace.tools": "@1"} {
			r, ok := app.footerSegmentRect(action)
			if !ok || !strings.Contains(paneJourneyText(app, r), want) {
				t.Errorf("%v: missing %s", size, action)
			}
		}
		if app.compactShell() {
			if _, ok := app.footerSegmentRect("phone.send"); !ok {
				t.Errorf("%v: follow-up not reachable", size)
			}
		}
		if len(p.backgroundJobs.Children()) < 3 || p.deckFocused {
			t.Fatal("lost live controls or stole keyboard focus")
		}
		clickWorkspaceCount(t, app, "workspace.jobs", "7")
		if !strings.Contains(shellText(app), "check this") || !strings.Contains(shellText(app), "Running") {
			t.Fatalf("%v: Workspace obscured the draft or lost the table:\n%s", size, shellText(app))
		}
		if !app.compactShell() && (!strings.Contains(shellText(app), "Agent") || !strings.Contains(shellText(app), "Output") || !strings.Contains(shellText(app), "Stop")) {
			t.Fatalf("wide table lost agent or labeled actions:\n%s", shellText(app))
		}
	}
}
