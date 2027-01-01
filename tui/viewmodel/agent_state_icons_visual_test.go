package viewmodel

import (
	"fmt"
	"os"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"golang.org/x/term"

	"crude/types/statuscenter"
	"crude/workspace/agentstate"
)

// TestAgentStateIconsVisualAcceptance shows agents in several states in the
// Agents view and their tabs. F4 checks the painted order and icons; F9
// exits. The evidence file reads "PASS agent state icons".
func TestAgentStateIconsVisualAcceptance(t *testing.T) {
	if os.Getenv("CRUDE_VISUAL_AGENT_STATES") != "1" {
		t.Skip("dedicated native capture")
	}
	if _, _, err := term.GetSize(int(os.Stdout.Fd())); err != nil {
		t.Fatal(err)
	}
	app := newFullTestApp(t)
	nerd := true
	settings := app.ws.AppDefaults()
	settings.UI.UseNerdFont, settings.UI.ShowIcons = &nerd, &nerd
	wsOf(app).SetAppDefaults(settings)
	app.ApplyThemePreset("dark")
	mgr := app.ws.AgentMgr()
	states := []struct {
		id, label string
		phase     statuscenter.AgentPhase
		running   bool
	}{
		{"idle", "Docs pass", statuscenter.AgentIdle, false},
		{"background", "Build watch", statuscenter.AgentBackground, false},
		{"running", "Refactor", statuscenter.AgentThinking, true},
		{"paused", "Old review", statuscenter.AgentInterrupted, false},
		{"asking", "Release notes", statuscenter.AgentQuestion, false},
	}
	app.onboarding.trust.askedOwner = app.ws
	app.onboarding.trust.askedGen = app.workspaces.switchGen.Load()
	phases := make(map[string]statuscenter.AgentPhase, len(states))
	for _, s := range states {
		node := mgr.AddOrchestrator(s.id, &agentstate.State{Running: s.running})
		node.Label = s.label
		phases[s.id] = s.phase
	}
	app.syncAgentWindowTabs()
	app.setActivity(activityAgents, true)
	model := &agentStatesVisual{App: app, phases: phases}
	program := tea.NewProgram(model, tea.WithWidthMethod(ansi.GraphemeWidth))
	app.SetProgram(program)
	restore := installDetachedMessageSinkForTest(app, program.Send)
	defer restore()
	_, err := program.Run()
	app.StopAsyncIO()
	if err != nil || model.failure != nil || !model.checked {
		t.Fatalf("agent state capture: checked=%v failure=%v error=%v", model.checked, model.failure, err)
	}
	if path := os.Getenv("CRUDE_CAPTURE_EVIDENCE"); path != "" {
		if err := os.WriteFile(path, []byte("PASS agent state icons\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

type agentStatesVisual struct {
	captureShell
	// phases are the fixture states. The workspace republishes agent status
	// from each agent's run, so the fixture applies them before each paint.
	phases  map[string]statuscenter.AgentPhase
	checked bool
	failure error
}

func (*agentStatesVisual) Init() tea.Cmd { return tickCmd() }

func (m *agentStatesVisual) View() tea.View {
	m.applyPhases()
	return m.App.View()
}

func (m *agentStatesVisual) applyPhases() {
	for id, phase := range m.phases {
		wsOf(m.App).Status.SetAgent(statuscenter.AgentStatusSnapshot{Ref: statuscenter.ResourceRef{ID: id}, Phase: phase})
	}
}

func (m *agentStatesVisual) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyPressMsg); ok {
		switch key.Code {
		case tea.KeyF4:
			m.failure, m.checked = m.observe(), true
			if m.failure != nil {
				return m, tea.Quit
			}
			return m, nil
		case tea.KeyF9:
			return m, tea.Quit
		}
	}
	_, cmd := m.App.Update(msg)
	return m, cmd
}

func (m *agentStatesVisual) observe() error {
	m.applyPhases()
	frame := ansi.Strip(m.App.View().RenderContent())
	// The tab strip above repeats the names; read the Agents view rows only.
	section := strings.Index(frame, "Current agents")
	if section < 0 {
		return fmt.Errorf("the Agents view is not painted:\n%s", frame)
	}
	rows := frame[section:]
	want := []string{"\uf128 Release notes", "\uf04b Refactor", "\U000f018d Build watch", "\uf04c Old review", "Docs pass"}
	last := -1
	for _, row := range want {
		at := strings.Index(rows, row)
		if at < 0 {
			return fmt.Errorf("the Agents view has no %q:\n%s", row, frame)
		}
		if at < last {
			return fmt.Errorf("%q is out of urgency order:\n%s", row, frame)
		}
		last = at
	}
	for _, retired := range []string{"●", "○", "\ueacc", "\ueaba", "\uf10c"} {
		if strings.Contains(frame, retired) {
			return fmt.Errorf("a retired state shape %q is still painted:\n%s", retired, frame)
		}
	}
	return nil
}
