package viewmodel

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/agent/session"
	"crude/core/shellport"
	"crude/internal/providersim"
	"crude/tui/ui"
	"crude/types/control"
)

func sessionMemoryModels(cfg *session.Config) {
	roles := cfg.Agents.Profiles[cfg.Agents.ActiveProfile].Categories
	errand := roles[session.CategoryErrand]
	errand.Model = "errand-model"
	roles[session.CategoryErrand] = errand
	cfg.Memory.MemoryCategory.ThinkingEffort = "high"
}

func TestConnectedSessionMemorySettingsJourney(t *testing.T) {
	server := providersim.New(t)
	runtime := remoteJourneyRuntimeConfig(t, server.BaseURL(providersim.Chat), sessionMemoryModels)
	root := t.TempDir()
	one := newRemoteJourneyShell(t, runtime, root)
	id := remoteJourneyCreate(t, one)
	two := newRemoteJourneyShell(t, runtime, root)
	shells := []remoteJourneyShell{one, two}
	remoteJourneyUntil(t, shells, func() bool {
		return two.app.ws.SessionForAgent(id) != nil
	})
	one.app.composer.input.SetInput("/settings")
	one.app.setFocusInput()
	_, cmd := one.app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, one.app, cmd)
	if one.app.sessionSettings() == nil {
		t.Fatal("/settings did not open the active session's form")
	}
	frame := ansi.Strip(one.app.View().RenderContent())
	_, after, found := strings.Cut(frame, "Memory Agent")
	if row, _, _ := strings.Cut(after, "\n"); !found || !strings.Contains(row, "errand-model") {
		t.Fatalf("new session did not show Errand's model for Memory Agent:\n%s", frame)
	}
	gateway := analysisControlGateway(t, runtime, one, root, []control.Effect{control.Read, control.Write})
	for _, step := range []struct {
		id string
		op ui.ControlOperation
	}{
		{"session-settings/form/memory-enabled", ui.ControlOperation{Verb: "set_value", Value: json.RawMessage(`"off"`)}},
		{"session-settings/actions/save", ui.ControlOperation{Verb: "activate"}},
	} {
		_, desc, node := invokeDeckControl(t, one, step.id, step.op)
		if desc.HumanOnly || desc.Effect != control.Write {
			t.Fatalf("Memory is not an ordinary setting: %+v", desc)
		}
		if result := gateway(node, step.op, desc.ID); result.State != control.Applied {
			t.Fatalf("Memory setting did not save: %+v", result)
		}
	}
	remoteJourneyUntil(t, shells, func() bool {
		for _, shell := range shells {
			owner := shell.app.ws.SessionForAgent(id)
			if owner == nil || owner.Settings == nil || owner.Settings.Effective.SessionMemoryEnabled == nil || *owner.Settings.Effective.SessionMemoryEnabled {
				return false
			}
		}
		return true
	})
	sessionID := one.app.ws.SessionForAgent(id).SessionID
	if cmd := one.app.recordSessionPrompt(sessionID, "do not retain", nil); cmd != nil {
		t.Fatal("the composer submitted a prompt to history with Memory off")
	}
	// A stale shell cannot make the owner retain a prompt.
	history := two.app.ws.(shellport.PromptHistory)
	entries, err := history.RecordPromptHistory(t.Context(), sessionID, "stale shell", nil)
	if err != nil || len(entries) != 0 {
		t.Fatalf("Memory off retained a prompt: %d entries, %v", len(entries), err)
	}
	one.app.openSessionSettings()
	if frame := ansi.Strip(one.app.View().RenderContent()); !strings.Contains(frame, "Memory") || !strings.Contains(frame, "‹ Off ›") {
		t.Fatalf("reopened settings did not paint the stored Off state:\n%s", frame)
	}
}

// TestSessionMemoryVisualAcceptance opens a real connected session form and
// checks the final frame after the user reaches Memory and toggles it.
func TestSessionMemoryVisualAcceptance(t *testing.T) {
	if os.Getenv("CRUDE_VISUAL_SESSION_MEMORY") != "1" {
		t.Skip("dedicated terminal capture")
	}
	server := providersim.New(t)
	runtime := remoteJourneyRuntimeConfig(t, server.BaseURL(providersim.Chat), sessionMemoryModels)
	shell := newRemoteJourneyShell(t, runtime, t.TempDir())
	remoteJourneyCreate(t, shell)
	shell.app.openSessionSettings()
	model := &sessionMemoryVisualModel{App: shell.app}
	program := tea.NewProgram(model, tea.WithWidthMethod(ansi.GraphemeWidth))
	shell.app.SetProgram(program)
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
	if !model.off || !model.painted {
		t.Fatalf("the terminal did not show Memory Off: changed=%v painted=%v", model.off, model.painted)
	}
}

type sessionMemoryVisualModel struct {
	captureShell
	off, painted bool
}

func (m *sessionMemoryVisualModel) Init() tea.Cmd { return tickCmd() }

func (m *sessionMemoryVisualModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyPressMsg); ok && key.Code == tea.KeyF9 {
		if screen := m.App.sessionSettings(); screen != nil {
			enabled := screen.ToSettings().SessionMemoryEnabled
			m.off = enabled != nil && !*enabled
		}
		if m.App.mainSurf != nil {
			for y := range m.App.mainSurf.Buffer().Height() {
				row := shellBufferRow(m.App, y)
				if strings.Contains(row, "Memory") && strings.Contains(row, "‹ Off ›") {
					m.painted = true
				}
			}
		}
		return m, tea.Quit
	}
	_, cmd := m.App.Update(msg)
	return m, cmd
}
