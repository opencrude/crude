package viewmodel

import (
	"context"

	tea "charm.land/bubbletea/v2"

	"crude/tui/input"
	"crude/types/conversation"
)

// agentCommandList is the shell's request for the slash commands of the agent
// program that the composer writes to.
type agentCommandList struct {
	sequence uint64
	agentID  string
}

type agentCommandsMsg struct {
	generation, sequence uint64
	agentID, name        string
	commands             []conversation.AgentCommand
}

// loadAgentCommands asks for the commands of the agent program when the
// command list opens. The list shows Crude's own commands at once.
func (m *App) loadAgentCommands() tea.Cmd {
	agentID := m.activeAgentTabID()
	name := m.sessionAgentProgram()
	if m.composer.agentCommands.agentID != agentID || name == "" {
		m.composer.agentCommands.agentID = agentID
		m.composer.input.SetAgentCommands("", nil)
	}
	m.composer.agentCommands.sequence++
	if agentID == "" || name == "" {
		return nil
	}
	owner := m.ws
	result := agentCommandsMsg{
		generation: m.workspaces.switchGen.Load(), sequence: m.composer.agentCommands.sequence, agentID: agentID, name: name,
	}
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		commands, err := owner.AgentCommands(ctx, agentID)
		if err != nil {
			return nil
		}
		result.commands = commands
		return result
	})
}

func (m *App) applyAgentCommands(msg agentCommandsMsg) {
	if msg.generation != m.workspaces.switchGen.Load() || msg.sequence != m.composer.agentCommands.sequence || msg.agentID != m.activeAgentTabID() {
		return
	}
	commands := make([]input.CmdInfo, len(msg.commands))
	for i, command := range msg.commands {
		commands[i] = input.CmdInfo{Name: command.Name, Label: command.Name, Desc: command.Description, Hint: command.Hint}
	}
	m.composer.input.SetAgentCommands(msg.name, commands)
	if m.composer.input.SlashActive() && m.rootHost != nil {
		m.rootHost.MarkLayout()
	}
}
