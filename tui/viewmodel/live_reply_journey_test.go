package viewmodel

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/agent/session"
	"crude/internal/providersim"
	"crude/types/conversation"
)

const liveReplyText = "I will stay here until you need me."

func TestConnectedReplyIsVisibleBeforeWaitFinishes(t *testing.T) {
	for _, protocol := range []struct {
		name string
		wire providersim.Wire
	}{
		{"openai", providersim.Chat},
		{"anthropic", providersim.Messages},
	} {
		t.Run(protocol.name, func(t *testing.T) {
			testConnectedReplyBeforeWait(t, protocol.name, protocol.wire)
		})
	}
}

func testConnectedReplyBeforeWait(t *testing.T, standard string, wire providersim.Wire) {
	t.Helper()
	for _, tt := range []struct {
		name     string
		progress bool
		size     tea.WindowSizeMsg
	}{
		{"assistant text, wide", false, tea.WindowSizeMsg{Width: 132, Height: 34}},
		{"assistant text, narrow", false, tea.WindowSizeMsg{Width: 76, Height: 24}},
		{"progress reply, wide", true, tea.WindowSizeMsg{Width: 132, Height: 34}},
		{"progress reply, narrow", true, tea.WindowSizeMsg{Width: 76, Height: 24}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var calls atomic.Int32
			shell, id := liveReplyShell(t, standard, wire, tt.progress, &calls)
			_, sizeCmd := shell.app.Update(tt.size)
			runAppCommand(t, shell.app, sizeCmd)
			shell.app.composer.input.SetInput("Please reply, then wait.")
			shell.app.setFocusInput()
			_, cmd := shell.app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
			runAppCommand(t, shell.app, cmd)
			remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
				return liveReplyWaiting(shell.app, id) && liveReplyShown(shell.app.View())
			})
			if calls.Load() != 1 {
				t.Fatalf("paint arrived only after the wait returned: %d provider requests", calls.Load())
			}
		})
	}
}

func liveReplyShell(t *testing.T, standard string, wire providersim.Wire, progress bool, calls *atomic.Int32) (remoteJourneyShell, string) {
	t.Helper()
	server := providersim.New(t)
	wait := providersim.ToolCall{ID: "wait", Name: "agent_wait", Arguments: `{"timeout_seconds":60}`}
	reply := providersim.Text(liveReplyText).WithTools(wait)
	if progress {
		args, err := json.Marshal(map[string]string{"content": liveReplyText})
		if err != nil {
			t.Fatal(err)
		}
		reply = providersim.CallTools(providersim.ToolCall{ID: "progress", Name: "reply", Arguments: string(args)}, wait)
	}
	server.Respond(func(providersim.Request) providersim.Turn {
		if calls.Add(1) == 1 {
			return reply
		}
		return providersim.Text("I received your follow-up.")
	})
	runtime := remoteJourneyRuntimeConfig(t, server.BaseURL(wire), func(cfg *session.Config) {
		account := cfg.Accounts["test"]
		account.ProviderID = "custom"
		account.Connection.APIStandard = standard
		cfg.Accounts["test"] = account
	})
	shell := newRemoteJourneyShell(t, runtime, t.TempDir())
	return shell, remoteJourneyCreate(t, shell)
}

func liveReplyWaiting(app *App, id string) bool {
	for _, message := range app.ws.AgentMgr().Node(id).State.Messages.Messages() {
		if message.ToolName == "agent_wait" && message.ToolStatus == conversation.ToolStatusCalling {
			return true
		}
	}
	return false
}

func liveReplyShown(frame tea.View) bool {
	// A narrow pane wraps the same reply over several terminal rows.
	text := strings.Join(strings.Fields(ansi.Strip(frame.RenderContent())), " ")
	return strings.Count(text, liveReplyText) == 1 && strings.Contains(text, "Waiting for an update") &&
		!strings.Contains(text, "Running reply")
}

// TestLiveReplyNativeVisualAcceptance drives the real Bubble Tea program over
// the connected core. The assertion observes the frame being returned to the
// program; it does not call View again or enqueue a redraw to make it appear.
func TestLiveReplyNativeVisualAcceptance(t *testing.T) {
	scenario := os.Getenv("CRUDE_LIVE_REPLY_VISUAL")
	if scenario == "" {
		t.Skip("drive with the dedicated tuishot terminal")
	}
	evidence := os.Getenv("CRUDE_CAPTURE_EVIDENCE")
	if evidence == "" || scenario != "text" && scenario != "progress" {
		t.Fatal("set CRUDE_CAPTURE_EVIDENCE and a text or progress scenario")
	}
	var calls atomic.Int32
	shell, id := liveReplyShell(t, "anthropic", providersim.Messages, scenario == "progress", &calls)
	app := shell.app
	app.onboarding.trust.askedOwner = app.ws
	app.onboarding.trust.askedGen = app.workspaces.switchGen.Load()
	app.setFocusInput()
	shown, stopped, recorded := make(chan struct{}, 1), make(chan struct{}), make(chan error, 1)
	go func() {
		select {
		case <-shown:
			recorded <- os.WriteFile(evidence, []byte("reply-visible-before-wait-end\n"), 0600)
		case <-stopped:
			recorded <- errors.New("no reply was painted while the wait was live")
		}
	}()
	model := &liveReplyVisual{App: app, agent: id, evidence: shown}
	program := tea.NewProgram(model, tea.WithWidthMethod(ansi.GraphemeWidth))
	app.SetProgram(program)
	_, err := program.Run()
	app.SetProgram(nil)
	app.StopAsyncIO()
	close(stopped)
	if err := errors.Join(err, <-recorded); err != nil {
		t.Fatal(err)
	}
	if !model.shown || calls.Load() != 1 {
		t.Fatalf("no single live reply before follow-up: shown=%t, provider requests=%d", model.shown, calls.Load())
	}
}

type liveReplyVisual struct {
	*App
	agent    string
	evidence chan<- struct{}
	shown    bool
}

func (v *liveReplyVisual) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := message.(tea.KeyPressMsg); ok && key.Code == tea.KeyF12 {
		return v, tea.Quit
	}
	_, cmd := v.App.Update(message)
	return v, cmd
}

func (v *liveReplyVisual) View() tea.View {
	frame := v.App.View()
	if !v.shown && liveReplyWaiting(v.App, v.agent) && liveReplyShown(frame) {
		v.shown = true
		v.evidence <- struct{}{}
	}
	return frame
}
