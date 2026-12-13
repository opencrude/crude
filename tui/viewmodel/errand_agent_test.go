package viewmodel

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/session"
	"crude/internal/providersim"
	"crude/tui/ui"
	"crude/types/setting"
)

func errandToolReply(name string, arguments any, round int) providersim.Turn {
	return simulatedTool(fmt.Sprintf("errand-call-%d", round), name, arguments)
}

// Click the actually painted header link, not a direct restore helper.
func openErrandHeader(t *testing.T, app *App) {
	t.Helper()
	assertErrandMenu(t, app, app.visibleSuggestionEditor())
	_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, app, cmd)
}

// Errand opens from its header link as a normal agent tab, with the normal composer, and
// runs real commands and settings changes through the connected core. The
// session's system prompt carries the workspace-agent contract.
func TestErrandOpensAsAgentTabAndRunsTools(t *testing.T) {
	for _, size := range [][2]int{{160, 40}, {80, 24}} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			root := t.TempDir()
			commandPath := filepath.Join(root, "fixture-language-server")
			var calls, reviews atomic.Int32
			var sawContract atomic.Bool
			server := providersim.New(t)
			server.Respond(func(r providersim.Request) providersim.Turn {
				if r.Model == "review-model" {
					reviews.Add(1)
					if len(r.Messages) != 1 || !strings.Contains(simulatedText(r.Messages[0].Parts), `"workspace_agent":true`) {
						t.Error("reviewer did not receive the workspace role")
					}
					return providersim.Text(`{"risk_level":"low","user_authorization":"high","outcome":"allow","rationale":"Requested fixture configuration."}`)
				}
				round := int(calls.Add(1))
				if strings.Contains(simulatedText(r.System), "<workspace_agent>") {
					sawContract.Store(true)
				}
				lastTool := ""
				for _, message := range r.Messages {
					if message.Role == "tool" {
						lastTool = simulatedText(message.Parts)
					}
				}
				switch round {
				case 1:
					return errandToolReply("execute_command", map[string]any{"command": "echo ERRAND_COMMAND_WORKS"}, round)
				case 2:
					if !strings.Contains(lastTool, "ERRAND_COMMAND_WORKS") {
						t.Errorf("Errand's command did not run: %s", lastTool)
					}
					return errandToolReply("crude_control", map[string]any{"command": "settings.set",
						"arguments": map[string]any{"scope": "workspace", "path": "lsp.languages.errand-fixture.command", "value": commandPath}}, round)
				default:
					if !strings.Contains(lastTool, `"state":"committed"`) {
						t.Errorf("Errand cannot configure the tool it set up: %s", lastTool)
					}
					return simulatedAnswer("ERRAND_OK")
				}
			})
			runtime := remoteJourneyRuntimeConfig(t, server.BaseURL(providersim.Chat), func(cfg *session.Config) {
				cfg.Safety.AutoPermission = setting.AutoPermission{Enabled: "on", AccountID: "test", Model: "review-model", ModelType: "chat"}
				profile := cfg.Agents.Profiles["default"]
				role := session.DefaultAgentsConfig().Profiles["default"].Categories[session.CategoryErrand]
				role.AccountID, role.Model, role.ModelSupportsTools = "test", "test-model", true
				role.ModelContextWindow = 200_000
				profile.Categories[session.CategoryErrand] = role
				cfg.Agents.Profiles["default"] = profile
			})
			shell := newRemoteJourneyShell(t, runtime, root)
			remoteJourneyCreate(t, shell)
			app := shell.app
			app.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			runAppCommand(t, app, app.ensureWorkspaceErrand())
			remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return app.workspaceErrandAgent() != "" })
			errand := app.workspaceErrandAgent()
			if !app.AgentView.IsHidden(errand) {
				t.Fatal("the background Errand took a tab before the user opened it")
			}

			openErrandHeader(t, app)
			if app.ws.YoloForAgent(errand) {
				t.Fatal("opening Errand enabled YOLO")
			}
			if app.AgentView.ActiveID() != errand || app.Win.ActiveTab() == nil || app.Win.ActiveTab().Title != app.agentTabTitle(errand) {
				t.Fatal("opening Errand did not select its agent tab")
			}
			if app.ActiveSession != app.ws.SessionsByAgent()[errand] {
				t.Fatal("the normal composer does not send to Errand")
			}
			// The tab and tooltip name the same agent, not its
			// generated session name.
			requireErrandAbsentFromAgentList(t, app)
			if app.Win.ActiveTab().DisplayTitle != "Errand" || !strings.HasPrefix(app.tabTooltip(app.Win.ActiveTab().ID), "Errand\n") {
				t.Fatalf("Errand is not named Errand in its tab: %q", app.Win.ActiveTab().DisplayTitle)
			}
			app.paintShellFrame()
			for _, gone := range []string{"Give Errand a task", "Esc back"} {
				if strings.Contains(app.View().Content, gone) {
					t.Fatalf("the removed sidebar page is still painted: %q", gone)
				}
			}

			app.Update(tea.PasteMsg{Content: "Check the command and configure the fixture tool"})
			_, send := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
			runAppCommand(t, app, send)
			remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
				return app.agentStatus(errand) == "finished"
			})
			if got := app.ws.LoadAppSettings().LSP.Languages["errand-fixture"].Command; got != commandPath {
				t.Fatalf("the configured command did not reach workspace settings: %q", got)
			}
			if !sawContract.Load() {
				t.Fatal("Errand's system prompt has no workspace-agent contract")
			}
			if reviews.Load() == 0 {
				t.Fatal("Errand changed settings without review")
			}
			if calls.Load() != 3 {
				t.Fatalf("the task was submitted more than once: %d requests", calls.Load())
			}
		})
	}
}

// Errand's question is a modal prompt even when its own tab is open, and the
// user's draft and tab stay as they were.
func TestErrandQuestionIsAModalPrompt(t *testing.T) {
	server := providersim.New(t)
	server.Respond(func(providersim.Request) providersim.Turn {
		return errandToolReply("question", map[string]any{"questions": []map[string]any{{
			"header": "Choice", "question": "Choose a fixture answer", "options": []string{"Yes", "No"},
		}}}, 1)
	})
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, server.BaseURL(providersim.Chat)), t.TempDir())
	app := shell.app
	main := remoteJourneyCreate(t, shell)
	app.composer.input.SetInput("MAIN DRAFT STAYS")
	runAppCommand(t, app, app.taskWorkspaceErrand("<tool_setup_task>Ask a question</tool_setup_task>", "Set up the fixture tool."))
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return len(app.agents.prompts) == 1 })
	if !app.overlayHost.IsOpen(ui.OverlayAgentPrompt) || app.agents.prompts[0].inline {
		t.Fatal("Errand's question is not shown as a modal prompt")
	}
	if app.AgentView.ActiveID() != main || app.composer.input.Value() != "MAIN DRAFT STAYS" {
		t.Fatal("Errand's question changed the user's tab or draft")
	}
	if fw := app.overlayHost.Window(ui.OverlayAgentPrompt); fw == nil || !strings.Contains(fw.Title, "Questions") {
		t.Fatal("the modal is not the question prompt")
	}

	// Opening Errand's own tab keeps the question in the modal; it never moves
	// into the tab's deck.
	app.restoreAgent(app.workspaceErrandAgent())
	app.openNextAgentPrompt()
	if !app.overlayHost.IsOpen(ui.OverlayAgentPrompt) || app.agents.prompts[0].inline {
		t.Fatal("Errand's question moved out of the modal when its tab opened")
	}
}

// Errand works in the background, so its question must not open under the
// user's keys while the user types; it opens at the next tick after a pause.
func TestErrandQuestionWaitsWhileTheUserTypes(t *testing.T) {
	server := providersim.New(t)
	server.Respond(func(providersim.Request) providersim.Turn {
		return errandToolReply("question", map[string]any{"questions": []map[string]any{{
			"header": "Fix", "question": "Fix the configuration?", "options": []string{"Fix it", "Not now"},
		}}}, 1)
	})
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, server.BaseURL(providersim.Chat)), t.TempDir())
	app := shell.app
	remoteJourneyCreate(t, shell)
	runAppCommand(t, app, app.taskWorkspaceErrand("Crude found a problem in this workspace: clangd failed. Investigate it.", "Investigate"))
	app.LastInteractionTime = time.Now().Add(time.Hour) // the user keeps typing
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return len(app.agents.prompts) == 1 })
	if app.overlayHost.IsOpen(ui.OverlayAgentPrompt) {
		t.Fatal("Errand's question opened while the user was typing")
	}
	app.LastInteractionTime = time.Now().Add(-shellQuietPeriod)
	app.tickAgentPrompts(time.Now())
	if !app.overlayHost.IsOpen(ui.OverlayAgentPrompt) || app.agents.prompts[0].inline {
		t.Fatal("Errand's question did not open after the user paused")
	}
}
