package input

import (
	"slices"
	"strings"

	"crude/tui/ui"
)

// agentCommands are the slash commands of the agent program that the composer
// writes to, such as /review. The agent runs them: Crude sends the command as
// a message. A command of Crude with the same name wins.
type agentCommands struct {
	// agent is the name of the agent program for the person.
	agent string
	list  []CmdInfo
}

// SetAgentCommands gives the list of commands the ones of an agent program.
// No commands removes them.
func (m *Model) SetAgentCommands(agent string, commands []CmdInfo) {
	commands = slices.DeleteFunc(slices.Clone(commands), func(command CmdInfo) bool {
		_, own := slashCommand(command.Name)
		return own || command.Name == ""
	})
	if m.agent.agent == agent && slices.Equal(m.agent.list, commands) {
		return
	}
	m.agent = agentCommands{agent: agent, list: commands}
	if m.slashActive {
		m.syncSlashState()
	}
}

func (m *Model) agentCommand(name string) (CmdInfo, bool) {
	name = strings.TrimPrefix(name, "/")
	for _, command := range m.agent.list {
		if strings.EqualFold(command.Name, name) {
			return command, true
		}
	}
	return CmdInfo{}, false
}

// agentItem is the row of an agent's command. Outside its group, the row says
// which agent runs it.
func (m *Model) agentItem(command CmdInfo, grouped bool) ui.ListItem {
	detail := command.Desc
	if hint := strings.Trim(command.Hint, "[]<> "); hint != "" {
		detail = strings.TrimSpace(detail + " (" + hint + ")")
	}
	if !grouped {
		detail = strings.TrimSpace(m.agent.agent + ": " + detail)
	}
	return ui.ListItem{ID: command.Name, Label: command.Name, Detail: detail}
}

// completeAgentCommand puts a chosen command of the agent into the draft. An
// agent reads a command only at the start of a message, so the draft is the
// message. Enter sends a command that takes no text at once.
func (m *Model) completeAgentCommand(command CmdInfo, send bool) Event {
	text := []rune(m.input.Value())
	start, end := m.slash.start, m.slash.end
	m.slashActive = false
	if start < 0 || end > len(text) || start > end {
		return nil
	}
	send = send && m.slash.whole && command.Hint == ""
	name := "/" + command.Name
	if !send && (end == len(text) || text[end] != ' ') {
		name += " "
	}
	m.input.DeleteRange(start, end)
	m.input.SetCursorFlat(start)
	m.input.InsertString(name)
	if !send {
		return nil
	}
	return m.submitDraft()
}

// submitDraft is what Enter does with a draft that is a message.
func (m *Model) submitDraft() Event {
	text, refIDs := m.input.Value(), m.ReferencedIDs()
	// A pending question may leave the composer available for drafting,
	// but its answer must settle before a prompt can be sent or steered.
	if m.blocking {
		return SubmitHeldEvent{}
	}
	if m.thinking {
		return SteeringSubmitEvent{Text: text, ReferenceIDs: refIDs, DraftRevision: m.draftRevision}
	}
	return SubmitEvent{Text: text, ReferenceIDs: refIDs, DraftRevision: m.draftRevision}
}

// atRevision binds a sent draft to the revision that the composer holds after
// the event.
func (m *Model) atRevision(event Event) Event {
	switch value := event.(type) {
	case SubmitEvent:
		value.DraftRevision = m.draftRevision
		return value
	case SteeringSubmitEvent:
		value.DraftRevision = m.draftRevision
		return value
	}
	return event
}
