package viewmodel

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/session"
	"crude/tui/screens/launcher"
)

// Issue 21: a slow gateway sends its own in-progress ID before upstream
// replies. Errand's outstanding request must not block New Session or cause
// the first human turn to be retried.
func TestRemoteNewSessionWhileErrandAwaitsUpstream(t *testing.T) {
	var calls atomic.Int32
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"type\":\"response.in_progress\",\"response\":{\"id\":\"resp_keepalive_omniroute_stub\",\"status\":\"in_progress\",\"output\":[]}}\n\n")
		w.(http.Flusher).Flush()
		if n == 1 {
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		fmt.Fprintf(w, "data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_%d\",\"status\":\"in_progress\"}}\n\n", n)
		fmt.Fprintf(w, "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_%d\",\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"reply number %d\"}]}]}}\n\n", n, n)
	}))
	t.Cleanup(server.Close)
	runtime := remoteJourneyRuntimeConfig(t, server.URL, func(c *session.Config) {
		account := c.Accounts["test"]
		account.Connection.APIStandard = "openai-responses"
		c.Accounts["test"] = account
	})
	shell := newRemoteJourneyShell(t, runtime, t.TempDir())
	defer close(release)
	app := shell.app
	runAppCommand(t, app, app.taskWorkspaceErrand("inspect", "Inspect"))
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return calls.Load() == 1 })
	app.paintShellFrame()
	card, ok := app.rootHost.ScreenRect(launcher.NewSessionID)
	if !ok || card.Empty() {
		t.Fatal("New Session is not visible during background work")
	}
	mouse := tea.Mouse{X: card.X + card.W/2, Y: card.Y + 1, Button: tea.MouseLeft}
	for _, event := range []tea.Msg{tea.MouseClickMsg(mouse), tea.MouseReleaseMsg(mouse), tea.KeyPressMsg{Code: tea.KeyEnter}} {
		_, cmd := app.Update(event)
		runAppCommand(t, app, cmd)
	}
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		id := app.AgentView.ActiveID()
		return id != "" && !app.isErrandAgent(id)
	})
	assertAgentIsPaintedView(t, app, app.AgentView.ActiveID())
	app.composer.input.SetInput("hello")
	app.setFocusInput()
	_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, app, cmd)
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		return calls.Load() > 2 || strings.Contains(app.View().RenderContent(), "reply number 2")
	})
	if calls.Load() != 2 {
		t.Fatalf("gateway heartbeat caused a retry: %d requests", calls.Load())
	}
}

// The automatic open of the workspace Errand is background work. On a slow
// link its reply can take seconds; a New Session click in that time must
// still open the user's session when the open settles, never be lost.
func TestRemoteNewSessionClickWaitsForAutomaticErrandOpen(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	runtime := remoteJourneyRuntime(t, "http://127.0.0.1:1")
	shell := newRemoteJourneyShell(t, runtime, t.TempDir())
	app := shell.app
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return len(shell.fifo) == 0 })

	app.requestWorkspaceErrandEnsure()
	app.errand.ensureEarliest = time.Now().Add(-time.Millisecond)
	app.LastInteractionTime = time.Now().Add(-shellQuietPeriod - time.Second)
	errandOpen := app.workspaceErrandTick(time.Now())
	if errandOpen == nil || !app.errand.ensureInFlight {
		t.Fatal("the automatic Errand open did not start")
	}

	// The open's reply has not reached Update yet: the user clicks the
	// painted New Session action now.
	app.paintShellFrame()
	action, ok := app.rootHost.ScreenRect(launcher.NewSessionID)
	if !ok || action.Empty() {
		t.Fatal("the launcher does not paint New Session")
	}
	x, y := action.X+action.W/2, action.Y
	sequence := app.sessions.lifecycleSequence
	_, press := app.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	runAppCommand(t, app, press)
	_, release := app.Update(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
	runAppCommand(t, app, release)
	_, enter := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, app, enter)
	if app.sessions.lifecycleSequence != sequence || !app.errand.ensureInFlight {
		t.Fatal("the click started a second session request beside the Errand open")
	}

	runAppCommand(t, app, errandOpen)
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		active := app.AgentView.ActiveID()
		return active != "" && !app.isErrandAgent(active)
	})
	assertAgentIsPaintedView(t, app, app.AgentView.ActiveID())
	errand := app.workspaceErrandAgent()
	if errand == "" || !app.AgentView.IsHidden(errand) {
		t.Fatalf("the workspace Errand did not open in the background: id=%q", errand)
	}
	if app.sessions.lifecyclePending || app.sessions.lifecycleAfterErrand != nil {
		t.Fatal("the session request did not settle")
	}
}

// Opening another workspace while the automatic Errand open is in flight waits
// for that reply and then switches; it does not refuse the user's choice.
func TestRemoteWorkspaceSwitchWaitsForAutomaticErrandOpen(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	runtime := remoteJourneyRuntime(t, "http://127.0.0.1:1")
	root, target := t.TempDir(), t.TempDir()
	shell := newRemoteJourneyShell(t, runtime, root)
	app := shell.app
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return len(shell.fifo) == 0 })

	app.requestWorkspaceErrandEnsure()
	app.errand.ensureEarliest = time.Now().Add(-time.Millisecond)
	app.LastInteractionTime = time.Now().Add(-shellQuietPeriod - time.Second)
	errandOpen := app.workspaceErrandTick(time.Now())
	if errandOpen == nil || !app.errand.ensureInFlight {
		t.Fatal("the automatic Errand open did not start")
	}
	runAppCommand(t, app, confirmWorkspaceSwitchTest(t, app, target))
	if len(app.issues.pending) != 0 || app.workspaces.switchIntent == nil {
		t.Fatalf("the switch was refused while Errand opened: issues=%+v", app.issues.pending)
	}
	if !sameWorkspaceRoot(app.ws.RootPath(), root) {
		t.Fatal("the switch did not wait for the Errand reply")
	}

	runAppCommand(t, app, errandOpen)
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return sameWorkspaceRoot(app.ws.RootPath(), target) })
	if len(app.issues.pending) != 0 || app.sessions.lifecyclePending {
		t.Fatalf("the switch did not settle cleanly: issues=%+v", app.issues.pending)
	}
}
