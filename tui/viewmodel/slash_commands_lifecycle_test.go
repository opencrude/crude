package viewmodel

import (
	"strings"
	"testing"

	"crude/tui/rendering"
	"crude/tui/ui"
)

// /compact is not in this list: the owning session accepts it during a turn
// (see TestRemoteAppJourneyCompactDuringActiveTurnIsAccepted).
func TestSlashMutationsRejectActiveTurnWithoutStartingAsyncWork(t *testing.T) {
	app := newFullTestApp(t)
	wsOf(app).Logger = stubLogger{}
	app.AddOrchestrator(
		"agent")

	node := app.ws.AgentMgr().Node("agent")
	node.State.Running = true
	node.State.Thinking = true

	for _, command := range []string{"/undo"} {
		if cmd := app.executeSlashCommand(command); cmd != nil {
			t.Fatalf("%s scheduled backend work during an active turn", command)
		}
		status := rendering.StripAnsi(testStatusText(app))
		if !strings.Contains(status, "Stop the active turn") {
			t.Fatalf("%s status = %q", command, status)
		}
	}
}

func TestYoloSlashRemainsAvailableDuringActiveTurn(t *testing.T) {
	app, projection := setupSessionDeckApp(t)
	wsOf(app).Logger = stubLogger{}
	paneJourneySize(app, 110, 32)

	node := app.ws.AgentMgr().Node("agent")
	node.State.Running = true
	node.State.Thinking = true

	if cmd := app.executeSlashCommand("/YOLO"); cmd != nil {
		t.Fatal("/yolo prompt should open synchronously")
	}
	if projection.deck.Active() == nil || projection.deck.Active().ID != sessionDecisionPanelID {
		t.Fatal("/yolo did not open its confirmation during the active turn")
	}
	app.paintShellFrame()
	warning := ui.ConfirmPromptWarning.Icon(app.rootHost.Tokens().NerdFont())
	if text := paneJourneyText(app, app.sessions.deckRect); !strings.Contains(text, warning+" Enable Full Access") {
		t.Fatalf("missing warning on /yolo:\n%s", text)
	}
}
