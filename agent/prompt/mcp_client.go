package prompt

import (
	"fmt"
	"strings"
)

// MCPClient is what an app that drives a Crude agent over MCP gets as the
// server's instructions: how to work with the agent's tools, the computer it
// works on and the project's rules. The app keeps its own instructions, so the
// text says only what the app cannot know. environment is a block of
// Environment, or empty when no turn of the agent told it yet, and guidance
// names the rule files in the project folder.
func MCPClient(folder, environment string, guidance []string) string {
	var out strings.Builder
	out.WriteString("You drive Crude, a development workspace on the user's computer. Its tools are your hands there: they work in the project folder ")
	out.WriteString(folder)
	out.WriteString(".\n\n")
	out.WriteString("Do the work with the tools; do not only describe it. Read and search before you change something, change files with the file tools, run commands to check the result, and continue until the task is done. Relative paths start in the project folder.\n")
	if len(guidance) > 0 {
		out.WriteString("Before you change the project, read its rules with read_file: ")
		out.WriteString(strings.Join(guidance, ", "))
		out.WriteString(". Follow them.\n")
	}
	out.WriteString(`Crude asks the user for approval when an action needs it. Call the tool; do not ask in the chat for permission that the call asks for. If Crude refuses an action, do not try a variant of it.
A tool that needs long can answer that it still runs. Send the same call again to wait for its result; Crude does not run it twice. For work that takes minutes, use async_execute_command and read_async_output.
A tool result can end with a message of the user from Crude, or with a notice of Crude in angle brackets. Follow the user's message as you follow the chat.`)
	if environment != "" {
		out.WriteString("\n\n")
		out.WriteString(environment)
	}
	return out.String()
}

// Environment returns the environment block of a system prompt.
func Environment(systemPrompt string) string {
	start := strings.Index(systemPrompt, "<environment>")
	if start < 0 {
		return ""
	}
	end := strings.Index(systemPrompt[start:], "</environment>")
	if end < 0 {
		return ""
	}
	return systemPrompt[start : start+end+len("</environment>")]
}

// UserMessageFromCrude introduces a message that the user wrote to the agent in
// Crude, for the app that drives it.
const UserMessageFromCrude = "The person in Crude wrote: "

// ToolStillRuns answers a call that runs longer than the app waits for one
// answer. decision is what the user must decide before the tool goes on, or
// empty.
func ToolStillRuns(tool, decision string) string {
	if decision != "" {
		return fmt.Sprintf("%s waits for the user's decision in Crude: %s\nTell the user to answer it in Crude. Then send the same call again to get the result. Crude does not run it twice.", tool, decision)
	}
	return fmt.Sprintf("%s still runs in Crude. Send the same call again to wait for its result; Crude does not run it twice. You can also continue with other tools: the result then comes with a later answer.", tool)
}

// AgentStillStarts answers a call that came before the agent was ready.
const AgentStillStarts = "Crude still starts this agent. Nothing ran yet. Send the same call again."
