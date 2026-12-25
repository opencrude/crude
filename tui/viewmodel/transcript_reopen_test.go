package viewmodel

import (
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/core"
	"crude/internal/providersim"
	"crude/types/conversation"
	"crude/types/statuscenter"
)

const (
	orderingPrompt = "Start and wait."
	orderingNote   = "Please finish now."
	orderingReply  = "I am ready."
	orderingAnswer = "The agent finished."
)

var transcriptWires = map[string]providersim.Wire{
	"openai": providersim.Chat, "anthropic": providersim.Messages, "openai-responses": providersim.Responses,
	"codex": providersim.Codex, "gemini": providersim.Gemini, "gemini-interactions": providersim.Interactions, "ollama": providersim.Ollama,
}

func TestConnectedTranscriptKeepsLiveOrderAfterColdReopen(t *testing.T) {
	for _, protocol := range provider.ModelAPIProtocols() {
		id := protocol.Info().ID
		wire, ok := transcriptWires[id]
		if !ok {
			t.Fatalf("wire %q has no transcript fixture", id)
		}
		t.Run(id, func(t *testing.T) {
			var calls atomic.Int32
			runColdTranscriptOrder(t, id, wire, "test-model", transcriptProvider(t, &calls),
				[]string{orderingPrompt, orderingReply, orderingNote, orderingAnswer})
			if calls.Load() != 2 {
				t.Fatalf("cold reopen replayed a provider request: %d calls", calls.Load())
			}
		})
	}
}

const (
	hiddenAnswer = "Yes, both keys are swapped."
	hiddenFinal  = "The work is complete."
)

// Newer Claude models return the text beside their tool calls as thinking, so
// the user saw only "Thought for 3s" where the answer to a question was. Such
// a model must have another way to talk while it works. On every wire its
// words must reach the screen while the tool still runs, and stay after a
// restart.
func TestTextOfAModelThatHidesItReachesTheUserOnEveryWire(t *testing.T) {
	for _, protocol := range provider.ModelAPIProtocols() {
		id := protocol.Info().ID
		t.Run(id, func(t *testing.T) {
			wire := transcriptWires[id]
			var calls atomic.Int32
			server := providersim.New(t)
			server.Respond(func(request providersim.Request) providersim.Turn {
				switch calls.Add(1) {
				case 1:
					return besideTools(request, orderingReply, providersim.ToolCall{ID: "ordering-wait", Name: "agent_wait", Arguments: `{"timeout_seconds":60}`})
				case 2:
					return besideTools(request, hiddenAnswer, providersim.ToolCall{ID: "plan", Name: "get_plan", Arguments: `{}`})
				}
				return providersim.Text(hiddenFinal)
			})
			runColdTranscriptOrder(t, id, wire, "claude-opus-5-6", server,
				[]string{orderingPrompt, orderingReply, orderingNote, hiddenAnswer, hiddenFinal})
			if calls.Load() != 3 {
				t.Fatalf("got %d provider requests, want 3", calls.Load())
			}
		})
	}
}

// besideTools is what such a model does with text and a tool call in one
// response: the text goes through the reply tool, or it becomes thinking.
func besideTools(request providersim.Request, text string, work providersim.ToolCall) providersim.Turn {
	for _, tool := range request.Tools {
		if tool.Name == "reply" {
			return providersim.CallTools(providersim.ToolCall{ID: "reply-" + work.ID, Name: "reply", Arguments: fmt.Sprintf(`{"content":%q}`, text)}, work)
		}
	}
	return providersim.Reasoning(text, "c2lnbmF0dXJl", "ZW5jcnlwdGVk").WithTools(work)
}

// runColdTranscriptOrder sends a prompt, and a second message while the agent
// waits. The rows must have the given order live and after a cold reopen.
func runColdTranscriptOrder(t *testing.T, standard string, wire providersim.Wire, model string, server *providersim.Server, order []string) {
	t.Helper()
	answer := order[len(order)-1]
	root := t.TempDir()
	newRuntime := func() *core.Runtime {
		return remoteJourneyRuntimeConfig(t, server.BaseURL(wire), func(cfg *session.Config) {
			account := cfg.Accounts["test"]
			account.ProviderID = "custom"
			account.Connection.APIStandard = standard
			account.Connection.Protocol = &provider.ProtocolSettings{Store: new(false)}
			cfg.Accounts["test"] = account
			category := cfg.Agents.Profiles["default"].Categories["default"]
			category.Model = model
			cfg.Agents.Profiles["default"].Categories["default"] = category
		})
	}
	wide := tea.WindowSizeMsg{Width: 132, Height: 44}
	runtime := newRuntime()
	shell := newRemoteJourneyShell(t, runtime, root)
	id := remoteJourneyCreate(t, shell)
	_, cmd := shell.app.Update(wide)
	runAppCommand(t, shell.app, cmd)
	sessionID := shell.app.ActiveSession.SessionID
	send := func(text string) {
		t.Helper()
		shell.app.composer.input.SetInput(text)
		shell.app.setFocusInput()
		_, cmd := shell.app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		runAppCommand(t, shell.app, cmd)
	}
	send(orderingPrompt)
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		return liveReplyWaiting(shell.app, id) && strings.Contains(transcriptFrame(shell.app.View()), orderingReply)
	})
	send(orderingNote)
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		return shell.app.ws.AgentActivity(id).Status.Phase == statuscenter.AgentCompleted &&
			strings.Contains(transcriptFrame(shell.app.View()), answer)
	})
	if err := transcriptOrder(transcriptFrame(shell.app.View()), order); err != nil {
		t.Fatalf("live: %v", err)
	}
	live := transcriptKinds(shell.app, id)
	shell.app.StopAsyncIO()
	if err := shell.app.CloseWorkspaceAttachment(); err != nil {
		t.Fatal(err)
	}
	if err := runtime.Close(); err != nil {
		t.Fatal(err)
	}

	restored := newRemoteJourneyShell(t, newRuntime(), root)
	_, cmd = restored.app.Update(wide)
	runAppCommand(t, restored.app, cmd)
	runAppCommand(t, restored.app, restored.app.launcherResumeSession(sessionID, nil))
	remoteJourneyUntil(t, []remoteJourneyShell{restored}, func() bool {
		return restored.app.AgentView.ActiveID() == id && strings.Contains(transcriptFrame(restored.app.View()), answer)
	})
	if err := transcriptOrder(transcriptFrame(restored.app.View()), order); err != nil {
		t.Fatalf("cold reopen: %v", err)
	}
	if got := transcriptKinds(restored.app, id); !slices.Equal(got, live) {
		t.Fatalf("restored visible rows changed order: live=%q reopened=%q", live, got)
	}
}

func transcriptKinds(app *App, id string) []string {
	var out []string
	for _, row := range app.ws.AgentMgr().Node(id).State.Messages.Messages() {
		switch row.Role {
		case conversation.RoleUser, conversation.RoleAssistant:
			out = append(out, row.Content)
		case conversation.RoleTool:
			out = append(out, row.ToolName)
		}
	}
	return out
}

func transcriptProvider(t testing.TB, calls *atomic.Int32) *providersim.Server {
	t.Helper()
	server := providersim.New(t)
	wait := providersim.ToolCall{ID: "ordering-wait", Name: "agent_wait", Arguments: `{"timeout_seconds":60}`}
	server.Respond(func(providersim.Request) providersim.Turn {
		if calls.Add(1) != 1 {
			return providersim.Text(orderingAnswer)
		}
		return providersim.Text(orderingReply).WithTools(wait)
	})
	return server
}

func transcriptFrame(frame tea.View) string {
	return strings.Join(strings.Fields(ansi.Strip(frame.RenderContent())), " ")
}

func transcriptOrder(frame string, order []string) error {
	prior := -1
	for _, text := range order {
		current := strings.Index(frame, text)
		if current <= prior || strings.Count(frame, text) != 1 {
			return fmt.Errorf("expected exactly one %q in order in %q", text, frame)
		}
		prior = current
	}
	return nil
}
