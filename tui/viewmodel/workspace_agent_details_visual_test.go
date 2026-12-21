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
	prompt := "Find the warnings in the Windows build. Fix the source without disabling the checks.\nRun the tests and explain any remaining warnings."
	if err := wsOf(app).WorkspaceDB.UpdateSessionMeta("saved-session", 23, 73, prompt, "Run the tests", 8.22); err != nil {
		t.Fatal(err)
	}
	seedSavedAgent(t, app, "saved-review", "Review the changes")
	seedSavedAgent(t, app, "saved-docs", "Update the guide")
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
		case tea.KeyF2:
			m.App.showPreviousAgents()
			return m, nil
		case tea.KeyF3:
			frame := ansi.Strip(m.App.View().RenderContent())
			if strings.Contains(frame, "0 selected") || !strings.Contains(frame, "Previous agents") {
				m.failure = fmt.Errorf("unexpected sidebar heading:\n%s", frame)
				return m, tea.Quit
			}
			x, y, found := presentedTextAt(m.App, "Review the changes")
			if !found {
				m.failure = fmt.Errorf("saved row is missing:\n%s", frame)
				return m, tea.Quit
			}
			_, press := m.App.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft, Mod: tea.ModCtrl})
			_, release := m.App.Update(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft, Mod: tea.ModCtrl})
			hx, hy, header := presentedTextAt(m.App, "[-] 1")
			rx, ry, checked := presentedTextAt(m.App, "[x]")
			if !header || !checked || hx != rx || hy >= ry || ry != y {
				m.failure = fmt.Errorf("selection header %d,%d and checked row %d,%d do not match the clicked row %d", hx, hy, rx, ry, y)
				return m, tea.Quit
			}
			return m, tea.Batch(press, release)
		case tea.KeyF4:
			if !m.App.panelShown(termdock.PanelWorkspace) {
				m.App.toggleWorkspacePanel(termdock.PanelWorkspace)
			}
			m.App.hub.screen.SetActive(workspacehub.TabAgents)
			m.App.syncWorkspacePanels()
			return m, nil
		case tea.KeyF7:
			m.App.rootHost.Focus(m.App.hub.agents.FocusOrder()[1])
			_, move := m.App.Update(tea.KeyPressMsg{Code: tea.KeyEnd})
			_, mark := m.App.Update(tea.KeyPressMsg{Code: tea.KeySpace})
			return m, tea.Batch(move, mark)
		case tea.KeyF8:
			frame := ansi.Strip(m.App.View().RenderContent())
			if !strings.Contains(frame, "[-] 1 selected") || !strings.Contains(frame, "[x]") {
				m.failure = fmt.Errorf("missing agent selection:\n%s", frame)
				return m, tea.Quit
			}
			_, cmd := m.App.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
			return m, cmd
		case tea.KeyF5:
			// Enter on the saved row is the same activation as one click.
			m.App.rootHost.Focus(m.App.hub.agents.FocusOrder()[1])
			var cmds []tea.Cmd
			for _, key := range []tea.KeyPressMsg{{Code: tea.KeyEnd}, {Code: tea.KeyEnter}} {
				_, cmd := m.App.Update(key)
				cmds = append(cmds, cmd)
			}
			if m.App.hub.agents.detail == nil {
				m.failure = fmt.Errorf("enter on the saved agent row did not open its details")
				return m, tea.Quit
			}
			return m, tea.Batch(cmds...)
		case tea.KeyF6:
			if m.checked {
				_, cmd := m.App.Update(tea.KeyPressMsg{Code: tea.KeyPgDown})
				return m, cmd
			}
			frame := ansi.Strip(m.App.View().RenderContent())
			m.checked = true
			for _, want := range []string{"Fix compiler warnings", "$8.22", "\uf155  Spent", "[ Back ]", "[ Open agent ]", "[ Delete ]"} {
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
