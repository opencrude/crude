package viewmodel

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/rendering"
	"crude/types/statuscenter"
)

func TestPermissionDenyImmediatelyClearsApprovalWithoutWaitingForBackend(t *testing.T) {
	app, alpha, beta, channels := newBackendPromptFamilyApp(t)
	const draft = "Keep this draft exactly.\n  Including whitespace."
	for _, size := range []struct{ w, h int }{{160, 40}, {80, 24}} {
		for _, route := range []string{"dock-key", "dock-click", "dock-tab-close", "modal-key"} {
			t.Run(fmt.Sprintf("%dx%d/%s", size.w, size.h, route), func(t *testing.T) {
				app.width, app.height = size.w, size.h
				app.switchToAgentView(alpha)
				app.composer.input.SetInput(draft)
				if route == "modal-key" {
					app.switchToAgentView(beta)
					app.composer.input.SetInput(draft)
				}
				emitTestPermission(app, "child-a", "denied-block")
				if route == "modal-key" {
					letPromptAppear(app)
					if app.agents.prompt == nil {
						t.Fatal("background permission did not open after the input pause")
					}
				}
				app.paintShellFrame()
				status, _ := app.ws.Status().Agent("child-a")
				if !status.NeedsAction || status.Phase != statuscenter.AgentApproval {
					t.Fatal("fixture did not reproduce a pending approval")
				}
				request := app.agents.prompts[0]
				switch route {
				case "dock-click":
					var cmd tea.Cmd
					for y := 1; y < app.height; y++ { // the header has the path of this test
						line := shellBufferRow(app, y)
						if before, _, ok := strings.Cut(line, "Deny"); ok {
							_, cmd = app.dispatchMouseClick(tea.MouseClickMsg{
								X: rendering.VisibleWidth(before), Y: y, Button: tea.MouseLeft,
							})
							break
						}
					}
					if cmd == nil {
						t.Fatal("painted Deny button did not dispatch")
					}
					app.Update(cmd())
				case "dock-key":
					app.setFocusInput()
					_, focus := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
					runAppCommand(t, app, focus)
					app.paintShellFrame()
					app.dispatchKeyPress(tea.KeyPressMsg{Code: tea.KeyTab})
					_, cmd := app.dispatchKeyPress(tea.KeyPressMsg{Code: 'n', Text: "n"})
					if cmd == nil {
						t.Fatal("Deny key did not dispatch")
					}
					app.Update(cmd())
				case "dock-tab-close":
					app.closeAgentPromptTab(request.panelID())
				case "modal-key":
					app.dispatchKeyPress(tea.KeyPressMsg{Code: tea.KeyTab})
					_, cmd := app.dispatchKeyPress(tea.KeyPressMsg{Code: tea.KeyEnter})
					if cmd != nil {
						app.Update(cmd())
					}
				}
				select {
				case response := <-channels["child-a"]:
					if response.RequestID != "denied-block" || response.Value != "deny" {
						t.Fatalf("wrong backend response: %+v", response)
					}
				default:
					t.Fatal("denial did not reach the exact backend")
				}
				if app.ws.AgentMgr().Node("child-a").State.PendingBlockID != "" {
					t.Error("accepted denial left the approval pending until a backend event")
				}
				// No backend event has arrived yet. Immediate and settled frames,
				// including a return to the owner tab, must not revive approval.
				for _, owner := range []string{"child-a", alpha, "child-a"} {
					app.switchToAgentView(owner)
					app.syncAgentStatusInventory()
					app.paintShellFrame()
					status, _ = app.ws.Status().Agent("child-a")
					if status.NeedsAction || status.Phase == statuscenter.AgentApproval {
						t.Errorf("Deny resurfaced approval: %+v", status)
					}
					if strip := shellBufferRow(app, app.chat.rect.Y+app.chat.rect.H-1); strings.Contains(strip, "Needs approval") {
						t.Errorf("painted stale approval: %q", strip)
					}
				}
				if len(app.agents.prompts) != 0 || app.OverlayState.IsBlocking() || request.projection.deck.IsOpen() {
					t.Error("Deny retained its blocking UI")
				}
				// Return to the composer that owned the draft.
				if route == "modal-key" {
					app.switchToAgentView(beta)
				}
				if app.composer.input.Value() != draft {
					t.Errorf("Deny changed the draft: %q", app.composer.input.Value())
				}
				emitTestPermission(app, "child-a", "new-block")
				app.handleAgentEvent(AgentEventMsg{AgentID: "child-a", Type: "blocking_complete", Data: map[string]string{"block_id": "denied-block"}})
				if app.ws.AgentMgr().Node("child-a").State.PendingBlockID != "new-block" || len(app.agents.prompts) != 1 {
					t.Error("late denial completion removed a newer request")
				}
				app.resolvePromptConfirmation(app.agents.prompts[0].confirmation, "deny")
				<-channels["child-a"]
			})
		}
	}
}
