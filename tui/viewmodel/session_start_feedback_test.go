package viewmodel

import (
	"os"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/types/conversation"
	"crude/workspace"
)

func launcherApp(t *testing.T) *App {
	t.Helper()
	app := newTestApp(t)
	app.AgentView.ClearActive()
	app.ws.AgentMgr().Remove("agent-1")
	app.width, app.height = 120, 30
	app.openLauncher()
	app.paintShellFrame()
	if !app.shellSlotActive(shellLauncherSlot) {
		t.Fatal("precondition: launcher slot active")
	}
	return app
}

func notices(app *App) string {
	var out []string
	for _, record := range app.ws.Status().Notifications(true) {
		out = append(out, record.Summary)
	}
	return strings.Join(out, "\n")
}

// A slow core held a requested session for 8 s. The launcher looked idle and
// further clicks were dropped silently. While a requested session opens, the
// New Session action shows progress; another request says to wait; the action
// returns when the session settles. The same holds when the user came to the
// launcher by hiding every agent or by restarting the shell.
func TestLauncherShowsSessionStartUntilItSettles(t *testing.T) {
	app := launcherApp(t)
	text := bufferPlain(app.mainSurf.Buffer())
	if !strings.Contains(text, "New Session") || strings.Contains(text, "Starting session") {
		t.Fatalf("idle launcher:\n%s", text)
	}
	// A request is in flight: the core has not answered yet.
	app.sessions.lifecyclePending = true
	app.sessions.lifecycleSequence++
	app.sessions.noteSessionRequested()
	app.paintShellFrame()
	text = bufferPlain(app.mainSurf.Buffer())
	if !strings.Contains(text, "Starting session") || !strings.Contains(text, "Please wait") || strings.Contains(text, "New Session") {
		t.Fatalf("pending launcher does not show progress:\n%s", text)
	}
	if cmd := app.remoteSessionCommand(""); cmd != nil {
		t.Fatal("a second request started another session while one was opening")
	}
	if !strings.Contains(notices(app), "A session is already starting") {
		t.Fatalf("the second request was dropped silently; notices: %q", notices(app))
	}
	app.applyRemoteSession(remoteSessionReadyMsg{owner: app.ws, sequence: app.sessions.lifecycleSequence,
		result: &workspace.NewSessionResult{Error: "core unavailable"}})
	app.paintShellFrame()
	text = bufferPlain(app.mainSurf.Buffer())
	if strings.Contains(text, "Starting session") || !strings.Contains(text, "New Session") {
		t.Fatalf("settled launcher still shows progress:\n%s", text)
	}
}

// A request that waits for the automatic Errand open is also visible: it is
// the user's request, not background work.
func TestLauncherShowsSessionRequestQueuedBehindErrand(t *testing.T) {
	app := launcherApp(t)
	app.sessions.lifecyclePending, app.errand.ensureInFlight = true, true
	app.paintShellFrame()
	if text := bufferPlain(app.mainSurf.Buffer()); strings.Contains(text, "Starting session") {
		t.Fatalf("the automatic Errand open alone shows user progress:\n%s", text)
	}
	if cmd := app.remoteSessionCommand(""); cmd != nil {
		t.Fatal("request did not wait for the Errand open")
	}
	app.paintShellFrame()
	if text := bufferPlain(app.mainSurf.Buffer()); !strings.Contains(text, "Starting session") {
		t.Fatalf("queued request shows no progress:\n%s", text)
	}
}

// Away from the launcher, a session that takes longer than a second tells the
// user to wait, once.
func TestSlowSessionStartNoticeOutsideLauncher(t *testing.T) {
	app := askCrudeApp(t, 120, 30, map[string]string{"notes.txt": "blue widget"})
	openEditorTabs(t, app, "notes.txt")
	app.EditorState.Editor.SetSelection(0, 0, 0, 11)
	app.paintShellFrame()
	if app.launcherHostVisible() {
		t.Fatal("precondition: the editor is visible")
	}
	_, cmd := app.Update(tea.KeyPressMsg{Code: 'k', Mod: tea.ModCtrl})
	start := app.sessions.requestedAt
	if start.IsZero() || cmd == nil || !app.userSessionStarting() {
		t.Fatal("Ask Crude did not start tracking the requested chat")
	}
	app.noticeSlowSessionStart(start.Add(500 * 1e6))
	if strings.Contains(notices(app), "Starting the session") {
		t.Fatal("a fast start was announced")
	}
	app.noticeSlowSessionStart(start.Add(1500 * 1e6))
	app.noticeSlowSessionStart(start.Add(2500 * 1e6))
	if got := strings.Count(notices(app), "Starting the session…"); got != 1 || strings.Contains(notices(app), "Please wait") {
		t.Fatalf("slow start notices = %d, want 1: %q", got, notices(app))
	}
	runAppCommand(t, app, cmd)
	if app.userSessionStarting() || !app.sessions.requestedAt.IsZero() || askComposerRef(t, app).Content != "blue widget" {
		t.Fatal("the slow start did not settle with the selected text")
	}
}

// The typing caret follows the last streamed character in the real shell
// paint, also after a completed paragraph whose row is padded to the width.
func TestStreamingCaretPaintsAfterTheLastToken(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 120, 30
	app.AddOrchestrator("first")
	app.ws.AgentMgr().Node("first").State.Messages.AppendMessage(conversation.Message{Role: conversation.RoleUser, Content: "check the prune"})
	app.handleAgentEvent(AgentEventMsg{AgentID: "first", Type: "stream_token", Data: "I am checking whether the history prune is the cause, then I will set it aside.\n\n"})
	app.paintShellFrame()
	buf := app.mainSurf.Buffer()
	for y := 0; y < buf.Height(); y++ {
		row := shellBufferRow(app, y)
		if found := strings.Contains(row, "set it aside."); found {
			if !strings.Contains(row, "set it aside.\u2588") {
				t.Fatalf("caret is not after the last token: %q", row)
			}
			return
		}
	}
	t.Fatalf("streamed text not painted:\n%s", bufferPlain(buf))
}

// TestSessionStartNativeCapture shows the same states in a dedicated terminal.
// F4 checks the launcher progress, F5 streams an answer, F6 checks the caret
// and F9 exits. Run the compiled test binary through scripts/tuishot.ps1 with
// CRUDE_VISUAL_SESSION_START set to the proof file.
func TestSessionStartNativeCapture(t *testing.T) {
	out := os.Getenv("CRUDE_VISUAL_SESSION_START")
	if out == "" {
		t.Skip("requires tuishot")
	}
	app := newFullTestApp(t)
	wsOf(app).Logger = stubLogger{}
	app.AgentView.ClearActive()
	app.openLauncher()
	app.sessions.lifecyclePending = true
	app.sessions.lifecycleSequence++
	app.sessions.noteSessionRequested()
	v := &sessionStartCapture{App: app}
	p := tea.NewProgram(v)
	app.SetProgram(p)
	defer app.SetProgram(nil)
	if _, err := p.Run(); err != nil {
		t.Fatal(err)
	}
	app.StopAsyncIO()
	if !v.launcher || !v.caret {
		t.Fatalf("native capture: launcher progress=%t caret=%t", v.launcher, v.caret)
	}
	if err := os.WriteFile(out, []byte("PASS\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

type sessionStartCapture struct {
	captureShell
	launcher, caret bool
}

func (v *sessionStartCapture) Init() tea.Cmd { return tickCmd() }
func (v *sessionStartCapture) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if k, ok := msg.(tea.KeyPressMsg); ok {
		switch k.Code {
		case tea.KeyF4:
			text := bufferPlain(v.App.mainSurf.Buffer())
			v.launcher = strings.Contains(text, "Starting session") && strings.Contains(text, "Please wait")
			return v, nil
		case tea.KeyF5:
			v.App.sessions.lifecyclePending = false
			v.App.AddOrchestrator("capture")
			v.App.ws.AgentMgr().Node("capture").State.Messages.AppendMessage(conversation.Message{Role: conversation.RoleUser, Content: "Why did the agent button freeze?"})
			v.App.handleAgentEvent(AgentEventMsg{AgentID: "capture", Type: "stream_token", Data: "Local History retention held its only database connection, so the workspace waited. I will set it aside.\n\n"})
			return v, nil
		case tea.KeyF6:
			v.caret = strings.Contains(bufferPlain(v.App.mainSurf.Buffer()), "set it aside.\u2588")
			return v, nil
		case tea.KeyF9:
			return v, tea.Quit
		}
	}
	_, cmd := v.App.Update(msg)
	return v, cmd
}
