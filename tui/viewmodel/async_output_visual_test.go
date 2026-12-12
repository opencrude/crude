package viewmodel

import (
	"context"
	"fmt"
	"net"
	"os"
	"sync"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// scripts/tuishot.sh supplies pointer/key input to the real App. Only F2/F3
// control the fixture process's output; opening, scrolling and closing use
// ordinary product controls.
func TestAsyncOutputWindowVisualAcceptance(t *testing.T) {
	if os.Getenv("CRUDE_VISUAL_ASYNC_OUTPUT") != "1" {
		t.Skip("requires a dedicated capture terminal")
	}
	var logs []string
	if os.Getenv("CRUDE_VISUAL_ASYNC_LOG") == "1" {
		logs = []string{"build.log"}
	}
	shell, process, agentID := commandOutputJourney(t, logs...)
	app := shell.app
	if len(logs) > 0 {
		// Use the real mounted controls for setup before the terminal driver
		// sends live output and closes the reader with ordinary keys.
		clickCommandDeck(t, shell, "Show build in the conversation")
		clickCommandDeck(t, shell, "Show output of build")
	}
	app.onboarding.trust.askedOwner = app.ws
	app.onboarding.trust.askedGen = app.workspaces.switchGen.Load()
	app.ApplyThemePreset("dark")
	model := &asyncOutputWindowVisualModel{captureShell: captureShell{App: app}, process: process, agentID: agentID}
	program := tea.NewProgram(model, tea.WithWidthMethod(ansi.GraphemeWidth))
	app.SetProgram(program)
	ctx, cancel := context.WithCancel(t.Context())
	var worker sync.WaitGroup
	worker.Go(func() {
		for {
			select {
			case msg := <-shell.fifo:
				program.Send(msg)
			case <-ctx.Done():
				return
			}
		}
	})
	defer func() { cancel(); worker.Wait() }()
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
	if !model.sawOutput || !model.sawReveal || len(app.commandOutputs) != 0 {
		t.Fatal("native command journey did not open, reveal and close the output")
	}
}

type asyncOutputWindowVisualModel struct {
	captureShell
	process              net.Conn
	agentID              string
	sawOutput, sawReveal bool
}

func (*asyncOutputWindowVisualModel) Init() tea.Cmd { return tickCmd() }
func (m *asyncOutputWindowVisualModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyPressMsg); ok {
		switch key.Code {
		case tea.KeyF2, tea.KeyF3:
			instruction := "history"
			if key.Code == tea.KeyF3 {
				instruction = "live"
			}
			return m, func() tea.Msg { _, _ = fmt.Fprintln(m.process, instruction); return nil }
		case tea.KeyF9:
			return m, tea.Quit
		}
	}
	_, cmd := m.App.Update(msg)
	m.sawOutput = m.sawOutput || len(m.App.commandOutputs) != 0
	projection := m.App.subPaneProjections.Existing(m.agentID)
	for _, msg := range m.App.ws.AgentMgr().Node(m.agentID).State.Messages.Messages() {
		if msg.ToolName == "async_execute_command" && projection != nil && projection.renderer.DisclosureExpanded(msg.InternalID) {
			m.sawReveal = true
		}
	}
	return m, cmd
}
