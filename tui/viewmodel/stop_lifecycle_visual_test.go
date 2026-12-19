package viewmodel

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/internal/providersim"
	"crude/types/statuscenter"
)

// Driven only through the capture scripts in a dedicated terminal. The core,
// provider, history and session are isolated; no user session is modified.
func TestStopLifecycleVisualAcceptance(t *testing.T) {
	shortcuts := os.Getenv("CRUDE_VISUAL_STOP_LIFECYCLE") == "shortcuts"
	queue := os.Getenv("CRUDE_VISUAL_STOP_LIFECYCLE") == "queue"
	if !shortcuts && !queue && os.Getenv("CRUDE_VISUAL_STOP_LIFECYCLE") != "1" {
		t.Skip("dedicated terminal capture")
	}
	t.Setenv("HOME", t.TempDir())
	var normal, extraction atomic.Int32
	var holdExtraction atomic.Bool
	var held atomic.Pointer[providersim.Gate]
	held.Store(providersim.NewGate())
	server := providersim.New(t)
	server.Respond(func(request providersim.Request) providersim.Turn {
		if string(request.ToolChoice) == `"none"` {
			extraction.Add(1)
			answer := simulatedAnswer("<<<intent>>>\nPreserve all accepted work.\n<<<work>>>\nStopped turns and corrections retained.\n<<<state>>>\nSafe checkpoint.\n<<<continuation>>>\nFollow the new input without replay.")
			if holdExtraction.Load() {
				answer = answer.WithGate(held.Load())
			}
			return answer
		}
		normal.Add(1)
		for _, message := range slices.Backward(request.Messages) {

			if message.Role != "user" {
				continue
			}
			text := simulatedText(message.Parts)
			switch {
			case strings.HasPrefix(text, "Hold "):
				return providersim.Turn{}.WithTextDeltas("Accepted output before Stop.", " Model response finished.").WithoutUsage().WithGateAfter(chatFirstTextEvents, held.Load())
			case strings.Contains(text, `kind="human_steering"`):
				return simulatedAnswer("Your steering reached the model exactly once.")
			case strings.HasPrefix(text, "Follow "):
				return simulatedAnswer("Fresh turn completed. Accepted work remains intact.")
			}
		}
		return simulatedAnswer("Fresh turn completed. Accepted work remains intact.")
	})
	runtime := remoteJourneyRuntimeConfig(t, server.BaseURL(providersim.Chat), func(cfg *session.Config) {
		if queue {
			// Use the connected manual-compaction journey's normal window,
			// not the smaller window that also triggers background extraction.
			return
		}
		profile := cfg.Agents.Profiles["default"]
		category := profile.Categories[session.CategoryDefault]
		percentage := 65
		category.ContextCompactionPercent = &percentage
		category.ModelContextWindow = 80_000
		category.ModelMaxOutput = 2048
		profile.Categories[session.CategoryDefault] = category
		cfg.Agents.Profiles["default"] = profile
	})
	shell := newRemoteJourneyShell(t, runtime, t.TempDir())
	id := remoteJourneyCreate(t, shell)
	shell.app.Tree.Visible = false
	runAppCommand(t, shell.app, shell.app.submitPreparedInput(id, provider.UserInput{
		Text: "Review the original evidence.\n" + strings.Repeat("accepted source evidence\n", 4_000), DisplayText: "Review the saved source evidence and preserve all completed work.",
	}, shell.app.composer.input.DraftRevision()))
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return shell.app.ws.AgentActivity(id).Status.Phase == statuscenter.AgentCompleted })
	model := &stopLifecycleVisualModel{App: shell.app, t: t, id: id, normal: &normal, extraction: &extraction, holdExtraction: &holdExtraction, release: func() { held.Swap(providersim.NewGate()).Release() }}
	if queue {
		model.queue = true
		model.holdExtraction.Store(true)
		defer model.release()
		shell.app.setFocusInput()
	}
	if shortcuts {
		model.shortcuts = true
		defer model.release()
		runAppCommand(t, shell.app, shell.app.submitPreparedInput(id, provider.UserInput{Text: "Hold this run for the shortcut check."}, shell.app.composer.input.DraftRevision()))
		remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return normal.Load() == 2 })
		shell.app.setFocusInput()
	}
	program := tea.NewProgram(model, tea.WithWidthMethod(ansi.GraphemeWidth))
	shell.app.SetProgram(program)
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
	if shortcuts && (!model.sawStop || !model.kept || !model.stopped || model.stray) {
		t.Fatalf("Stop shortcut: asked=%v kept=%v stopped=%v modified Escape changed the prompt=%v", model.sawStop, model.kept, model.stopped, model.stray)
	}
}

type stopLifecycleVisualModel struct {
	captureShell
	t                                        *testing.T
	id                                       string
	normal, extraction                       *atomic.Int32
	holdExtraction                           *atomic.Bool
	release                                  func()
	shortcuts, sawStop, kept, stopped, stray bool
	queue                                    bool
}

func (m *stopLifecycleVisualModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if m.shortcuts {
		key, _ := msg.(tea.KeyPressMsg)
		if key.Code == tea.KeyF9 {
			return m, tea.Quit
		}
		// The deck emits its decision as a message after the key or click.
		before := len(m.App.agents.stopping) > 0
		_, cmd := m.App.Update(msg)
		after := len(m.App.agents.stopping) > 0
		state := m.App.ws.AgentMgr().Node(m.id).State
		if key.Code == tea.KeyEsc && key.String() != "esc" && before != after {
			m.stray = true
		}
		m.sawStop = m.sawStop || after && state.CanStop() && !m.App.overlayHost.IsOpen(stopAgentOverlay)
		m.kept = m.kept || before && !after && state.CanStop()
		m.stopped = m.stopped || before && !after && state.Cancelling
		return m, cmd
	}
	if key, ok := msg.(tea.KeyPressMsg); ok {
		switch key.Code {
		case tea.KeyF5:
			m.holdExtraction.Store(true)
			return m, nil
		case tea.KeyF6:
			m.holdExtraction.Store(false)
			m.release()
			return m, nil
		case tea.KeyF9:
			state := m.App.ws.AgentMgr().Node(m.id).State
			paint := ansi.Strip(m.View().RenderContent())
			if m.queue {
				fmt.Fprintf(os.Stderr, "Queue: normal=%d extraction=%d stopping=%t canStop=%t waiting=%d cancelled=%d\n",
					m.normal.Load(), m.extraction.Load(), state.Cancelling, state.CanStop(), state.Messages.PendingSteeringCount(), strings.Count(paint, " · Cancelled"))
				if m.normal.Load() != 1 || m.extraction.Load() != 1 || state.CanStop() || state.Cancelling ||
					state.Messages.PendingSteeringCount() != 0 || strings.Count(paint, " · Cancelled") != 3 ||
					strings.Contains(paint, " · Waiting") || strings.Contains(paint, "Enter send note") {
					m.t.Errorf("Stop did not settle all three messages: normal=%d extraction=%d\n%s", m.normal.Load(), m.extraction.Load(), paint)
				}
				return m, tea.Quit
			}
			if m.normal.Load() < 6 || m.extraction.Load() < 1 || m.App.composer.input.Value() != "Private draft remains" || state.Cancelling || state.RecoveryStatus().CanRetry() || state.ActiveCompaction.Phase != "" || strings.Contains(paint, "<turn_context>") || strings.Contains(paint, "<workspace_event") {
				m.t.Errorf("visual lifecycle not settled: normal=%d extraction=%d draft=%q cancelling=%v recovery=%+v compaction=%+v", m.normal.Load(), m.extraction.Load(), m.App.composer.input.Value(), state.Cancelling, state.RecoveryStatus(), state.ActiveCompaction)
			}
			if path := os.Getenv("CRUDE_VISUAL_PROOF"); path != "" {
				if err := os.WriteFile(path, fmt.Appendf(nil, "stop/steering/compaction visual acceptance; failed=%v normal=%d extraction=%d\n", m.t.Failed(), m.normal.Load(), m.extraction.Load()), 0600); err != nil {
					m.t.Error(err)
				}
			}
			return m, tea.Quit
		}
	}
	_, cmd := m.App.Update(msg)
	return m, cmd
}
