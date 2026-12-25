package conversation

// AgentCommand is a slash command that an agent program offers itself, such
// as /review. Crude shows it beside its own commands and sends it to the agent.
type AgentCommand struct {
	Name        string
	Description string
	// Hint says what to write after the name, for a command that takes text.
	Hint string
}
