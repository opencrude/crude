package prompt

import "strings"

// AgentProgramContract follows Crude's own instructions for an agent program
// that works in Crude: it keeps its own instructions and tools, so the text
// says how the two fit together.
const AgentProgramContract = `<agent_program_contract>
<rule>You run inside Crude. You keep your own instructions and tools. Where they differ from Crude's text above, Crude's rules for safety, priorities, communication and project guidance decide.</rule>
<rule>The MCP server named crude gives you Crude's own tools. A tool that Crude's text names, such as agent_start or remember, is a tool of that server. Your tool list can show it with a prefix, such as mcp__crude__agent_start. If your tools load on demand, search for crude.</rule>
<rule>Use your own tools to read, search, edit and run ordinary commands. Use Crude's tools for subagents and other agents, memory, goals, background commands, questions to the user, the editor and the shell, language servers, Skills and MCP servers. For a file that is open in Crude with unsaved text, use Crude's read_file and edit_file.</rule>
<rule>Your own plan or task list shows in Crude's plan. Do not also call update_plan for the same steps.</rule>
<rule>Crude decides approvals. Call the tool; do not ask in your answer for permission that the call asks for. If Crude refuses an action, do not retry a variant of it.</rule>
<rule>Messages in angle brackets, such as runtime_continuity, action_refused or tool_result_late, come from Crude, not from the user.</rule>
</agent_program_contract>`

// AgentProgramToolServer describes Crude's tool server to an agent program.
const AgentProgramToolServer = "These are the tools of Crude, the workspace that you work in: subagents and other agents, memory, plans, goals, background commands, questions to the user, the editor and the shell, language servers, Skills and MCP servers. Crude asks the user for approval when a tool needs it."

// AgentProgram returns the instructions of an agent program that works in
// Crude: the same system prompt as a model of any other account gets, and the
// contract that connects it to the program's own instructions and tools.
func AgentProgram(systemPrompt string) string {
	if strings.TrimSpace(systemPrompt) == "" {
		return AgentProgramContract
	}
	return systemPrompt + "\n\n" + AgentProgramContract
}

// AgentProgramPreamble carries the instructions in the first message of a
// program that takes no system prompt.
func AgentProgramPreamble(instructions string) string {
	return "These are the instructions of Crude, the workspace that runs you. They apply to this whole session. They are not a request: the user's request follows.\n\n" + instructions
}

// LateToolResult gives an agent program the result of a Crude tool that ran
// longer than the program waited.
func LateToolResult(tool, result string, failed bool) string {
	state := "finished"
	if failed {
		state = "failed"
	}
	return `<tool_result_late tool="` + XMLText(tool) + `" state="` + state + `">Your connection stopped waiting for this tool, but Crude ran it to its end. Do not run it again. Its result:` + "\n" + XMLText(result) + "\n</tool_result_late>"
}
