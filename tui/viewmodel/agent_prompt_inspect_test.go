package viewmodel

import (
	"fmt"
	"testing"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"

	"crude/tui/screens/confirmation"
	"crude/tui/screens/question"
	"crude/tui/ui"
	"crude/types/setting"
	"crude/workspace"
)

// presentedTextAt reports where text is painted on the shell surface.
func presentedTextAt(app *App, text string) (int, int, bool) {
	app.forceFrame()
	app.View()
	src := app.compositor.CurrentSurface()
	grid := uv.NewScreenBuffer(src.Bounds().Dx(), src.Bounds().Dy())
	src.Draw(grid, grid.Bounds())
	runes := []rune(text)
	for y := range grid.Height() {
		for x := 0; x+len(runes) <= grid.Width(); x++ {
			found := true
			for i, r := range runes {
				if grid.CellAt(x+i, y).Content != string(r) {
					found = false
					break
				}
			}
			if found {
				return x, y, true
			}
		}
	}
	return 0, 0, false
}

func clickPresentedPromptText(t *testing.T, app *App, text string) {
	t.Helper()
	if x, y, ok := presentedTextAt(app, text); ok {
		questionDockClick(t, app, x+1, y)
		return
	}
	t.Fatalf("no painted %q control", text)
}

func TestInspectPromptMovesTheExactRetainedRequest(t *testing.T) {
	for _, size := range [][2]int{{160, 40}, {80, 24}} {
		for _, errand := range []bool{false, true} {
			for _, questions := range []bool{false, true} {
				t.Run(fmt.Sprintf("%dx%d/errand=%v/question=%v", size[0], size[1], errand, questions), func(t *testing.T) {
					app := newPromptFamilyApp(t)
					wsOf(app).Logger = stubLogger{}
					questionDockSend(t, app, tea.WindowSizeMsg{Width: size[0], Height: size[1]})
					target := "child-a"
					if errand {
						target = "alpha"
						wsOf(app).SessionsByAgent[target].Settings = &workspace.SessionSettingsState{
							Effective: setting.Settings{SessionMainAgent: "errand"},
						}
					}
					app.switchToAgentView("beta")
					app.composer.input.SetInput("keep the other session draft")
					app.MinimizeAgent(target)
					app.syncAgentWindowTabs()
					req := agentPromptRequest{agentID: target, blockID: "inspect-this-request", kind: agentPromptConfirmation,
						question: "Allow the exact request?", tool: "read_file", target: "fixture"}
					if questions {
						req.kind = agentPromptQuestions
						req.questionsJSON = `[{"header":"Evidence","question":"Describe what happened"}]`
						app.enqueueAgentQuestions(req)
					} else {
						app.enqueueAgentConfirmation(req)
					}
					state := app.agents.prompt
					if state == nil || state.inline {
						t.Fatal("background request did not start in a modal")
					}
					if questions {
						questionDockSend(t, app, tea.PasteMsg{Content: "answer before inspection"})
						if state.question.Answer(0) != "answer before inspection" {
							t.Fatal("question draft was not entered through the modal")
						}
					}
					clickPresentedPromptText(t, app, "Inspect agent")
					if app.agents.prompt != nil || app.overlayHost.IsOpen(ui.OverlayAgentPrompt) || !state.inline || !state.inspected {
						t.Fatal("inspection did not transfer the modal to the deck")
					}
					if len(app.agents.prompts) != 1 || app.agents.prompts[0] != state || app.AgentView.ActiveID() != target || app.AgentView.IsHidden(target) {
						t.Fatal("inspection replaced the request or selected a different agent")
					}
					panel := state.projection.deck.Active()
					if panel == nil || panel.ID != state.panelID() {
						t.Fatal("the original pending request is not the active deck")
					}
					if questions && (panel.Content != state.question || state.question.Answer(0) != "answer before inspection") {
						t.Fatal("transfer lost the exact question editor or draft")
					}
					if !questions && panel.Content != state.confirmation {
						t.Fatal("transfer rebuilt the permission screen")
					}
					// In the deck the request already sits with its agent:
					// Inspect agent belongs to the floating window only.
					if _, _, painted := presentedTextAt(app, "Inspect agent"); painted {
						t.Fatal("the deck still offers Inspect agent")
					}
					app.openNextAgentPrompt()
					if app.overlayHost.IsOpen(ui.OverlayAgentPrompt) {
						t.Fatal("the inspected request returned to a modal")
					}
					app.switchToAgentView("beta")
					questionDockPaint(app)
					if app.composer.input.Value() != "keep the other session draft" {
						t.Fatal("inspection consumed the previous session's composer")
					}
					app.switchToAgentView(target)
					questionDockPaint(app)
					if len(app.agents.prompts) != 1 || !state.inline {
						t.Fatal("tab switches lost or re-modalized the request")
					}
					app.removeAgentPrompt(state)
					app.switchToAgentView("beta")
					var action ui.Action
					if questions {
						action = ui.Action{ID: question.InspectAgentAction, Payload: state.question}
					} else {
						action = ui.Action{ID: confirmation.InspectAgentAction, Payload: state.confirmation}
					}
					app.handleHostAction(&action)
					if app.AgentView.ActiveID() != "beta" {
						t.Fatal("a retired request navigated the shell")
					}
				})
			}
		}
	}
}
