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

func TestConnectedTranscriptKeepsLiveOrderAfterColdReopen(t *testing.T) {
	wires := map[string]providersim.Wire{
		"openai": providersim.Chat, "anthropic": providersim.Messages, "openai-responses": providersim.Responses,
		"codex": providersim.Codex, "gemini": providersim.Gemini, "gemini-interactions": providersim.Interactions, "ollama": providersim.Ollama,
	}
	for _, protocol := range provider.ProtocolList() {
		id := protocol.Info().ID
		wire, ok := wires[id]
		if !ok {
			t.Fatalf("wire %q has no transcript fixture", id)
		}
		for _, mode := range []string{"progress reply", "assistant text"} {
			t.Run(id+"/"+mode, func(t *testing.T) {
				runColdTranscriptOrder(t, id, wire, mode == "progress reply")
			})
		}
	}
}

func runColdTranscriptOrder(t *testing.T, standard string, wire providersim.Wire, progress bool) {
	t.Helper()
	var calls atomic.Int32
	server := transcriptProvider(t, progress, &calls)
	root := t.TempDir()
	newRuntime := func() *core.Runtime {
		return remoteJourneyRuntimeConfig(t, server.BaseURL(wire), func(cfg *session.Config) {
			account := cfg.Accounts["test"]
			account.ProviderID = "custom"
			account.Connection.APIStandard = standard
			account.Connection.Protocol = &provider.ProtocolSettings{Store: new(false)}
			cfg.Accounts["test"] = account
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
			strings.Contains(transcriptFrame(shell.app.View()), orderingAnswer)
	})
	order := []string{orderingPrompt, orderingReply, orderingNote, orderingAnswer}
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
		return restored.app.AgentView.ActiveID() == id && strings.Contains(transcriptFrame(restored.app.View()), orderingAnswer)
	})
	if err := transcriptOrder(transcriptFrame(restored.app.View()), order); err != nil {
		t.Fatalf("cold reopen: %v", err)
	}
	if got := transcriptKinds(restored.app, id); !slices.Equal(got, live) {
		t.Fatalf("restored visible rows changed order: live=%q reopened=%q", live, got)
	}
	if calls.Load() != 2 {
		t.Fatalf("cold reopen replayed a provider request: %d calls", calls.Load())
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

func transcriptProvider(t testing.TB, progress bool, calls *atomic.Int32) *providersim.Server {
	t.Helper()
	server := providersim.New(t)
	wait := providersim.ToolCall{ID: "ordering-wait", Name: "agent_wait", Arguments: `{"timeout_seconds":60}`}
	server.Respond(func(providersim.Request) providersim.Turn {
		if calls.Add(1) != 1 {
			return providersim.Text(orderingAnswer)
		}
		if progress {
			return providersim.CallTools(providersim.ToolCall{ID: "ordering-reply", Name: "reply",
				Arguments: `{"content":"` + orderingReply + `"}`}, wait)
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
