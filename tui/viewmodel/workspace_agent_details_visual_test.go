package viewmodel

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"golang.org/x/term"

	"crude/tui/screens/termdock"
	"crude/tui/screens/workspacehub"
	"crude/workspace/projectstore"
)

// TestWorkspaceAgentDetailsVisualAcceptance shows a saved agent's details
// page in the Workspace panel. F4 opens the Agents page, F5 opens the
// details and checks the first charts, F6 scrolls one page, F9 exits. The
// evidence file reads "PASS agent details".
func TestWorkspaceAgentDetailsVisualAcceptance(t *testing.T) {
	if os.Getenv("CRUDE_VISUAL_AGENT_DETAILS") != "1" {
		t.Skip("dedicated native capture")
	}
	if _, _, err := term.GetSize(int(os.Stdout.Fd())); err != nil {
		t.Fatal(err)
	}
	app := newTransitionApp(t)
	t.Cleanup(wsOf(app).Close)
	nerd := true
	settings := app.ws.AppDefaults()
	settings.UI.UseNerdFont, settings.UI.ShowIcons = &nerd, &nerd
	wsOf(app).SetAppDefaults(settings)
	app.ApplyThemePreset("dark")
	seedSavedAgent(t, app, "saved-session", "Fix compiler warnings")
	restrictFixture(t, wsOf(app))
	app.onboarding.trust.askedOwner = app.ws
	app.onboarding.trust.askedGen = app.workspaces.switchGen.Load()
	app.ws = &hubFixtureWorkspace{Workspace: app.ws, agents: map[string]projectstore.AgentReport{"saved-session": hubFixtureAgentReport(time.Now(), "saved-session")}}
	model := &agentDetailsVisual{App: app}
	program := tea.NewProgram(model, tea.WithWidthMethod(ansi.GraphemeWidth))
	app.SetProgram(program)
	restore := installDetachedMessageSinkForTest(app, program.Send)
	defer restore()
	_, err := program.Run()
	app.StopAsyncIO()
	if err != nil || model.failure != nil || !model.checked {
		t.Fatalf("agent details capture: checked=%v failure=%v error=%v", model.checked, model.failure, err)
	}
	if path := os.Getenv("CRUDE_CAPTURE_EVIDENCE"); path != "" {
		if err := os.WriteFile(path, []byte("PASS agent details\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

type agentDetailsVisual struct {
	captureShell
	checked bool
	failure error
}

func (*agentDetailsVisual) Init() tea.Cmd { return tickCmd() }

func (m *agentDetailsVisual) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyPressMsg); ok {
		switch key.Code {
		case tea.KeyF4:
			if !m.App.panelShown(termdock.PanelWorkspace) {
				m.App.toggleWorkspacePanel(termdock.PanelWorkspace)
			}
			m.App.hub.screen.SetActive(workspacehub.TabAgents)
			m.App.syncWorkspacePanels()
			return m, nil
		case tea.KeyF5:
			for _, item := range m.App.workspaceAgentItems() {
				if strings.HasPrefix(item.ID, sidebarItemPreviousPrefix) {
					return m, m.App.openWorkspaceAgentDetails(item)
				}
			}
			m.failure = fmt.Errorf("no saved agent row")
			return m, tea.Quit
		case tea.KeyF6:
			if m.checked {
				_, cmd := m.App.Update(tea.KeyPressMsg{Code: tea.KeyPgDown})
				return m, cmd
			}
			frame := ansi.Strip(m.App.View().RenderContent())
			m.checked = true
			for _, want := range []string{"Fix compiler warnings", "$8.22", "\uf155 Spent"} {
				if !strings.Contains(frame, want) {
					m.failure = fmt.Errorf("details do not show %q:\n%s", want, frame)
					return m, tea.Quit
				}
			}
			_, cmd := m.App.Update(tea.KeyPressMsg{Code: tea.KeyPgDown})
			return m, cmd
		case tea.KeyF9:
			return m, tea.Quit
		}
	}
	_, cmd := m.App.Update(msg)
	return m, cmd
}
