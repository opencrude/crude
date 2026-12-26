package session

import (
	"slices"
	"strings"

	"crude/agent/provider"
	"crude/agent/tools"
	"crude/agent/turnloop"
)

// Recall also follows what the agent does, not only what the user asked. A
// request such as "fix the SSH copy" names no tool, but the agent then edits
// twenty files, drives a capture script or reads a failure, and the user saved
// how they want exactly that done. After every few rounds of tool calls of a
// task the choice runs again with a summary of what those rounds did.

// recentActionBytes bounds the summary of the actions that one choice reads.
const recentActionBytes = 4000

// workRecall counts the tool rounds of the current task that a choice saw.
type workRecall struct{ rounds int }

// taskRounds returns the positions of the assistant messages with tool calls
// of the current task, oldest first.
func taskRounds(active []provider.ChatMessage) []int {
	start := 0
	for i, message := range slices.Backward(active) {
		if message.IsGenuineUserInput() || message.Origin == provider.OriginAssignment {
			start = i + 1
			break
		}
	}
	var rounds []int
	for i := start; i < len(active); i++ {
		if active[i].Role == "assistant" && len(active[i].ToolCalls) > 0 {
			rounds = append(rounds, i)
		}
	}
	return rounds
}

// mark records that a choice saw the work up to now.
func (w *workRecall) mark(active []provider.ChatMessage) { w.rounds = len(taskRounds(active)) }

// due returns a summary of the rounds since the last choice when there are at
// least every of them, and marks them as seen.
func (w *workRecall) due(active []provider.ChatMessage, every int) string {
	rounds := taskRounds(active)
	if w.rounds > len(rounds) {
		w.rounds = len(rounds) // older rounds left the context
	}
	if len(rounds)-w.rounds < every || every <= 0 {
		return ""
	}
	summary := describeActions(active[rounds[w.rounds]:])
	w.rounds = len(rounds)
	return summary
}

// describeActions lists the tool calls of messages, newest last, by the
// operands that their rows show, and why a call failed.
func describeActions(messages []provider.ChatMessage) string {
	results := map[string]provider.ChatMessage{}
	for _, m := range messages {
		if m.Role == "tool" && m.ToolCallID != "" {
			results[m.ToolCallID] = m
		}
	}
	var lines []string
	for _, m := range messages {
		for _, call := range m.ToolCalls {
			result, found := results[call.ID]
			for _, leaf := range turnloop.ToolCallLeaves(call, result, found) {
				line := leaf.Name
				if operand := tools.SummarizeArgs(leaf.Name, leaf.Arguments); operand != "" {
					line += ": " + recallExcerpt(operand, 300)
				}
				if state, ok := leaf.Outcome(); leaf.Found && !ok {
					// Why it failed tells which lesson applies.
					line += " (" + state + ": " + recallExcerpt(leaf.Result.ContentString(), 300) + ")"
				}
				lines = append(lines, line)
			}
		}
	}
	return recallExcerpt(strings.Join(lines, "\n"), recentActionBytes)
}
