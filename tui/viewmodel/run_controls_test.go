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
	clickActivityControl(t, app, "Stop current run")
	if !p.deckFocused || len(app.agents.stopping) != 1 || state.Cancelling {
		t.Fatal("missing safe Stop confirmation")
	}
	confirmStop(t, app, state)
	if !state.Cancelling || app.composer.input.Value() != "preserve my follow-up" {
		t.Fatal("Stop consumed the draft or did not cancel")
	}
	app.View()
	for _, b := range app.ensureMainPanes().agentView("agent").chat.Children() {
		if b.Semantics().Label == "Stop current run" {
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
		if b.Semantics().Label == "Stop current run" {
			t.Fatal("Stop appears in both the activity row and the empty composer")
		}
	}
	app.composer.input.SetInput("a new note")
	app.forceFrame()
	app.View()
	var stale *ui.Action
	for _, b := range chat.Children() {
		if b.Semantics().Label == "Stop current run" {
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
	before := rendering.StripAnsi(app.View().RenderContent())
	if !app.sessions.deckRect.Empty() || !strings.Contains(before, "Jobs 23") || strings.Contains(before, "watch final") {
		t.Fatalf("jobs are not compact:\n%s", before)
	}
	clickActivityControl(t, app, "Background jobs")
	if app.sessions.deckRect.Empty() {
		t.Fatal("job list did not open")
	}
	for i := range 30 {
		painted := rendering.StripAnsi(app.View().RenderContent())
		if strings.Contains(painted, "watch final") {
			break
		}
		if i == 29 {
			t.Fatalf("cannot reach final job: %s", painted)
		}
		var next ui.Rect
		p := app.activeSessionProjection()
		for _, c := range p.deck.Active().Content.(ui.Parent).Children() {
			if c.Semantics().Label == "Next jobs" {
				next, _ = p.deckHost.ScreenRect(c.ID())
			}
		}
		if next.Empty() {
			t.Fatalf("no next control: %s", painted)
		}
		rowJourneyClick(t, app, app.sessions.deckRect.X+next.X+1, app.sessions.deckRect.Y+next.Y, tea.MouseLeft)
	}
	clickActivityControl(t, app, "Background jobs")
	if !app.sessions.deckRect.Empty() || app.composer.input.Value() != "keep draft" {
		t.Fatal("closing jobs left the deck open or consumed the draft")
	}
}

// TestRunControlsVisualAcceptance shows real chat controls without a provider,
// microphone or child process. F2 toggles the list and F9 exits the fixture.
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
	app.updateSessionBackgroundJobs("agent", jobs, now)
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
		case tea.KeyF2:
			m.App.toggleJobs()
			return m, nil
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
	if !app.sessionDeckCapturesInput() || app.sessions.projections.jobsDock != p {
		t.Fatal("palette did not focus jobs")
	}
	questionDockSend(t, app, tea.KeyPressMsg{Code: tea.KeyTab})
	if !strings.Contains(string(p.deckHost.Focused()), "command/") {
		t.Fatalf("Tab did not enter the list: %v", p.deckHost.Focused())
	}
	questionDockSend(t, app, tea.KeyPressMsg{Code: tea.KeyEsc})
	if p.deck.IsOpen() || !app.paletteCommandAvailable("view.jobs") {
		t.Fatal("Esc must hide the panel, not stop the job")
	}
	app.sessions.projections.Remove(app.ActiveSession)
	if app.paletteCommandAvailable("view.jobs") {
		t.Fatal("removed session left jobs behind")
	}
}
