package viewmodel

import (
	"os"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/internal/providersim"
	"crude/types/setting"
	"crude/types/statuscenter"
)

// Sequential scripts/tuishot.sh journey: type /fast twice, capturing the
// acknowledgement and the settled guidance row between toggles, then F9.
// The framed core and inference endpoint are private, deterministic fixtures.
func TestFastModeVisualAcceptance(t *testing.T) {
	if os.Getenv("CRUDE_VISUAL_FAST") != "1" {
		t.Skip("dedicated terminal capture")
	}
	server := providersim.New(t)
	server.Respond(func(providersim.Request) providersim.Turn {
		return simulatedAnswer("I’ll review the current implementation and keep the result focused and clear.")
	})
	runtime := remoteJourneyRuntimeConfig(t, server.BaseURL(providersim.Chat), func(cfg *session.Config) {
		profile := cfg.Agents.Profiles["default"]
		main := profile.Categories[session.CategoryDefault]
		main.Model = "gpt-6.1-terra"
		profile.Categories[session.CategoryDefault] = main
		cfg.Agents.Profiles["default"] = profile
	})
	shell := newRemoteJourneyShell(t, runtime, t.TempDir())
	id := remoteJourneyCreate(t, shell)
	shell.app.Tree.Visible = false
	runAppCommand(t, shell.app, shell.app.submitPreparedInput(id, provider.PlainInput("Please review the current implementation."), shell.app.composer.input.DraftRevision()))
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		return shell.app.ws.AgentActivity(id).Status.Phase == statuscenter.AgentCompleted
	})
	shell.app.setFocusInput()
	model := &fastModeVisualModel{captureShell: captureShell{App: shell.app}, t: t, id: id}
	program := tea.NewProgram(model, tea.WithWidthMethod(ansi.GraphemeWidth))
	shell.app.SetProgram(program)
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
	if !model.on || !model.off {
		t.Fatalf("visual journey did not complete both toggles: on=%t off=%t", model.on, model.off)
	}
}

type fastModeVisualModel struct {
	captureShell
	t       *testing.T
	id      string
	on, off bool
}

func (m *fastModeVisualModel) Init() tea.Cmd { return tickCmd() }

func (m *fastModeVisualModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyPressMsg); ok && key.Code == tea.KeyF9 {
		if path := os.Getenv("CRUDE_VISUAL_PROOF"); path != "" && m.on && m.off {
			if err := os.WriteFile(path, []byte("FAST_VISUAL_SUCCESS on and off; connected private core\n"), 0600); err != nil {
				m.t.Error(err)
			}
		}
		return m, tea.Quit
	}
	_, cmd := m.App.Update(msg)
	if result, ok := msg.(selectedSessionSettingsResult); ok && result.result.Err == nil {
		if owner := m.App.ws.SessionForAgent(m.id); owner != nil && owner.Settings != nil {
			if owner.Settings.Effective.Speed == (setting.Speed{Tier: "fast"}) {
				m.on = true
			} else if m.on && owner.Settings.Effective.Speed == (setting.Speed{}) {
				m.off = true
			}
		}
	}
	return m, cmd
}
