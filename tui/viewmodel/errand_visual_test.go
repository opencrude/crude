package viewmodel

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/internal/providersim"
	"crude/tui/screens/termdock"
	"crude/tui/ui"
)

// Run sequentially with scripts/tuishot.sh and a prebuilt viewmodel test image
// (CRUDE_VISUAL_ERRAND=1). The pointer rests on the file tab and F4 checks its
// tooltip. F3 releases the fixture provider and F4 checks Errand's modal
// question over the unchanged main tab. Its own Cancel action closes it with the
// normal question behavior and F4 checks that it closed. F5 opens Workspace.
// Clicking its panel header link and F4
// checks its normal agent tab and composer. F9 checks all four and exits.
func TestErrandAndTabTooltipVisualAcceptance(t *testing.T) {
	if os.Getenv("CRUDE_VISUAL_ERRAND") != "1" {
		t.Skip("dedicated sequential Errand and tooltip capture")
	}
	gate := providersim.NewGate()
	server := simulatedChat(t, errandToolReply("question", map[string]any{"questions": []map[string]any{{
		"header": "Install", "question": "Install the YAML language server for this user only?", "options": []string{"This user", "All users"},
	}}}, 1).WithGate(gate))
	server.Respond(func(providersim.Request) providersim.Turn {
		return simulatedAnswer("Setup stopped. Nothing was installed.")
	})
	root := t.TempDir()
	file := filepath.Join(root, "settings.yaml")
	if err := os.WriteFile(file, []byte("name: crude\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, server.BaseURL(providersim.Chat)), root)
	app := shell.app
	main := remoteJourneyCreate(t, shell)
	runAppCommand(t, app, app.ensureWorkspaceErrand())
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return app.workspaceErrandAgent() != "" })
	if _, err := app.openEditorTab(file); err != nil {
		t.Fatal(err)
	}
	app.activateAgentWindowTab(main)
	app.composer.input.SetInput("Main session draft stays here.")
	runAppCommand(t, app, app.taskWorkspaceErrand("<tool_setup_task>Set up YAML</tool_setup_task>", "Set up 1 code intelligence tool: yaml-language-server."))
	model := &errandVisualModel{captureShell: captureShell{App: app}, release: gate.Release, file: file}
	program := tea.NewProgram(model, tea.WithWidthMethod(ansi.GraphemeWidth))
	model.App.SetProgram(program)
	ctx, cancel := context.WithCancel(t.Context())
	var pump sync.WaitGroup
	pump.Go(func() {
		for {
			select {
			case message := <-shell.fifo:
				program.Send(message)
			case <-ctx.Done():
				return
			}
		}
	})
	_, err := program.Run()
	cancel()
	pump.Wait()
	if err != nil {
		t.Fatal(err)
	}
	result := "ERRAND_VISUAL_SUCCESS: tooltip, modal question, closed, Errand tab\n"
	if model.failure != nil || model.phase != 4 {
		result = fmt.Sprintf("ERRAND_VISUAL_FAILURE: reached %d/4 boundaries: %v\n", model.phase, model.failure)
	}
	if path := os.Getenv("CRUDE_ERRAND_VISUAL_RESULT"); path != "" {
		if err := os.WriteFile(path, []byte(result), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if model.failure != nil || model.phase != 4 {
		t.Fatal(result)
	}
}

type errandVisualModel struct {
	captureShell
	release func()
	file    string
	phase   int
	failure error
}

func (m *errandVisualModel) Init() tea.Cmd { return nil }

func (m *errandVisualModel) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := message.(tea.KeyPressMsg); ok {
		switch key.Code {
		case tea.KeyF3:
			m.release()
			return m, nil
		case tea.KeyF5:
			// Show Workspace without a pointer path the capture
			// cannot know in advance.
			m.App.toggleWorkspacePanel(termdock.PanelWorkspace)
			m.App.forceFrame()
			return m, nil
		case tea.KeyF4:
			ok := false
			draft := m.App.composer.input.Value() == "Main session draft stays here."
			// Errand never takes the user's tab: it stays minimized and its
			// tab is not selected.
			errand := m.App.workspaceErrandAgent()
			kept := m.App.AgentView.IsHidden(errand) && m.App.Win.ActiveTab() != nil && m.App.Win.ActiveTab().Title != m.App.agentTabTitle(errand)
			switch m.phase {
			case 0:
				// The painted tooltip, not only its state, must show the path.
				ok = m.App.overlayHost.IsOpen(ui.OverlayTooltip) && strings.Contains(strings.Join(strings.Fields(strings.ReplaceAll(tooltipText(m.App), "│", "")), ""), m.file)
			case 1:
				ok = m.App.overlayHost.IsOpen(ui.OverlayAgentPrompt) && len(m.App.agents.prompts) == 1 && !m.App.agents.prompts[0].inline &&
					kept && draft
			case 2:
				ok = len(m.App.agents.prompts) == 0 && !m.App.overlayHost.IsOpen(ui.OverlayAgentPrompt) && kept && draft
			case 3:
				ok = m.App.AgentView.ActiveID() == errand && m.App.ActiveSession == m.App.ws.SessionsByAgent()[errand] &&
					!strings.Contains(ansi.Strip(m.View().RenderContent()), "Give Errand a task")
			}
			if !ok {
				m.failure = fmt.Errorf("phase %d: required state was not reached (prompt=%v prompts=%d active=%q kept=%v draft=%q)",
					m.phase, m.App.overlayHost.IsOpen(ui.OverlayAgentPrompt), len(m.App.agents.prompts), m.App.AgentView.ActiveID(), kept, m.App.composer.input.Value())
			} else {
				m.phase++
			}
			return m, nil
		case tea.KeyF9:
			return m, tea.Quit
		}
	}
	_, command := m.App.Update(message)
	return m, command
}
