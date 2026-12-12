package viewmodel

import (
	"strings"
	"testing"

	"crude/workspace/agentstate"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
)

// confirmStop selects Stop from the safe default. It fails when
// the stop did not ask first, or when the agent stopped before the answer.
func confirmStop(t *testing.T, app *App, agent *agentstate.State) {
	t.Helper()
	if app.overlayHost == nil || !app.overlayHost.IsOpen(stopAgentOverlay) {
		t.Fatal("stopping the agent did not ask first")
	}
	if agent != nil && agent.Cancelling {
		t.Fatal("the agent stopped before the user answered")
	}
	_, _ = app.Update(tea.KeyPressMsg{Code: tea.KeyLeft})
	_, _ = app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if app.overlayHost.IsOpen(stopAgentOverlay) {
		t.Fatal("Enter did not answer Stop agent?")
	}
}

func TestStopConsentDoesNotFollowTheAgentIntoAnotherRun(t *testing.T) {
	app := setupChatInputApp(t, 80, 24, false)
	state := app.ws.AgentMgr().Node("agent").State
	state.Running = true
	state.TurnIdentity.Generation = 1
	app.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	state.TurnIdentity.Generation++
	confirmStop(t, app, state)
	if state.Cancelling || !state.Running {
		t.Fatal("confirmation for the previous run stopped its replacement")
	}
	app.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	state.Running = false
	app.handleTick()
	if app.overlayHost.IsOpen(stopAgentOverlay) {
		t.Fatal("Stop stayed open after the run finished")
	}
}

func cancelNotices(app *App) []string {
	var out []string
	for _, notice := range app.ws.Status().Notifications(true) {
		if strings.Contains(notice.Summary, "Stopping") || strings.Contains(notice.Summary, "Nothing to stop") {
			out = append(out, notice.Summary)
		}
	}
	return out
}

// An idle session's root agent keeps an uncollapsed pane for its whole life.
// Esc and Cancel Agent must treat it as idle: no stopping boundary that no
// terminal acknowledgement will ever clear, no false "Stopping" notice, and
// no 60 Hz repaint while nothing runs.
func TestCancelOnIdleAgentIsGraceful(t *testing.T) {
	app := setupChatInputApp(t, 80, 24, false)
	node := app.ws.AgentMgr().Node("agent")
	if node == nil || node.State == nil {
		t.Fatal("test setup: no agent state")
	}
	if pane := app.ws.PaneMgr().Get("agent"); pane == nil || pane.Done {
		t.Fatal("precondition: the idle root agent keeps an open pane")
	}
	if app.wantsFastTick() {
		t.Fatal("an idle session repaints at frame rate")
	}
	for range 3 {
		_, _ = app.dispatchKeyPress(tea.KeyPressMsg{Code: tea.KeyEsc})
	}
	if node.State.Cancelling {
		t.Fatal("Esc entered the stopping boundary of an idle agent")
	}
	if notices := cancelNotices(app); len(notices) != 0 {
		t.Fatalf("Esc on an idle session reported %q", notices)
	}
}

// A running turn is stopped once; further presses while it stops are no-ops.
func TestCancelRunningTurnOnceThenQuiet(t *testing.T) {
	app := setupChatInputApp(t, 80, 24, false)
	node := app.ws.AgentMgr().Node("agent")
	node.State.Running = true
	if !app.wantsFastTick() {
		t.Fatal("a running agent must repaint at frame rate")
	}
	_, _ = app.dispatchKeyPress(tea.KeyPressMsg{Code: tea.KeyEsc})
	confirmStop(t, app, node.State)
	if !node.State.Cancelling {
		t.Fatal("Esc did not stop the running turn")
	}
	if !app.wantsFastTick() {
		t.Fatal("a stopping turn must keep animating until acknowledged")
	}
	if app.cancelAgentTurn("agent") {
		t.Fatal("a turn already stopping was cancelled again")
	}
	_, _ = app.dispatchKeyPress(tea.KeyPressMsg{Code: tea.KeyEsc})
	if notices := cancelNotices(app); len(notices) != 0 {
		t.Fatalf("repeated Esc while stopping reported %q", notices)
	}
}

func TestOnlyPlainEscapeStopsRunningAgent(t *testing.T) {
	app := setupChatInputApp(t, 80, 24, false)
	node := app.ws.AgentMgr().Node("agent")
	node.State.Running = true
	decoder := uv.EventDecoder{}
	press := func(sequence string) {
		t.Helper()
		_, _ = app.Update(decodeShortcutPress(t, &decoder, sequence))
	}
	for _, sequence := range []string{
		"\x1b[27;5u",           // Ctrl+Esc, Kitty
		"\x1b[27;6u",           // Ctrl+Shift+Esc, Kitty
		"\x1b[27;1;27;1;8;1_",  // Ctrl+Esc, Win32
		"\x1b[27;1;27;1;24;1_", // Ctrl+Shift+Esc, Win32
		"\x1b[27;137u",         // Win+Esc with Num Lock, as the Windows reader marks it
		"\x1b[27;9u",           // Win+Esc without the kitty protocol, as the reader marks it
	} {
		press(sequence)
		if node.State.Cancelling || app.overlayHost.IsOpen(stopAgentOverlay) {
			t.Fatalf("modified Escape stopped or asked to stop the running agent: %q", sequence)
		}
	}
	press("\x1b[27;129u") // Escape with Num Lock on is still plain Escape.
	confirmStop(t, app, node.State)
	if !node.State.Cancelling {
		t.Fatal("plain Escape did not stop the running agent")
	}
}

func decodeShortcutPress(t *testing.T, decoder *uv.EventDecoder, sequence string) tea.KeyPressMsg {
	t.Helper()
	n, event := decoder.Decode([]byte(sequence))
	key, ok := event.(uv.KeyPressEvent)
	if n != len(sequence) || !ok {
		t.Fatalf("did not decode keypress %q: %v", sequence, event)
	}
	return tea.KeyPressMsg(key)
}

// With several agents side by side, Esc stops only the agent whose pane has
// focus, after the user confirms. A second Esc keeps it running. Pressing Esc
// while that agent stops, or on an idle agent, never stops another agent.
func TestEscStopsOnlyTheFocusedAgent(t *testing.T) {
	app := setupChatInputApp(t, 120, 30, false)
	app.AddOrchestrator("second")
	app.AddOrchestrator("idle")
	focused, other, idle := app.ws.AgentMgr().Node("agent"), app.ws.AgentMgr().Node("second"), app.ws.AgentMgr().Node("idle")
	focused.State.Running, other.State.Running = true, true
	app.switchToAgentView("agent")
	_, _ = app.dispatchKeyPress(tea.KeyPressMsg{Code: tea.KeyEsc})
	if !app.overlayHost.IsOpen(stopAgentOverlay) {
		t.Fatal("Esc did not ask before stopping")
	}
	_, _ = app.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	if focused.State.Cancelling || app.overlayHost.IsOpen(stopAgentOverlay) {
		t.Fatal("Esc on Stop agent? did not keep the agent running")
	}
	_, _ = app.dispatchKeyPress(tea.KeyPressMsg{Code: tea.KeyEsc})
	confirmStop(t, app, focused.State)
	_, _ = app.dispatchKeyPress(tea.KeyPressMsg{Code: tea.KeyEsc})
	if app.overlayHost.IsOpen(stopAgentOverlay) {
		t.Fatal("Esc asked again while the agent was stopping")
	}
	if !focused.State.Cancelling {
		t.Fatal("Esc did not stop the focused agent")
	}
	if other.State.Cancelling {
		t.Fatal("Esc stopped the agent in another pane")
	}
	app.switchToAgentView("idle")
	_, _ = app.dispatchKeyPress(tea.KeyPressMsg{Code: tea.KeyEsc})
	if other.State.Cancelling || idle.State.Cancelling {
		t.Fatal("Esc on an idle agent stopped another agent")
	}
	if notices := cancelNotices(app); len(notices) != 0 {
		t.Fatalf("Esc reported %q", notices)
	}
}
