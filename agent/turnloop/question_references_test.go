package turnloop

import (
	"testing"

	"crude/agent/provider"
	"crude/agent/tools"
	"crude/types/attachment"
	"crude/types/conversation"
)

// An answered question names the attachments of its answers both on the live
// result event and on the result message that the session persists, as spans
// of the displayed answer text.
func TestQuestionResultNamesAnswerAttachments(t *testing.T) {
	a := &Agent{AnswerReferences: func(ids []string) []attachment.Target {
		if len(ids) != 1 || ids[0] != "ref-1" {
			t.Fatalf("references asked for %v", ids)
		}
		return []attachment.Target{{ReferenceID: "ref-1", Label: "[Pasted IMG1]"}}
	}}
	text := "Q1: Which window?\nA1: this one [Pasted IMG1]"
	response := conversation.BlockResponse{Outcome: conversation.BlockAnswered, Value: text}
	response.HumanReferences[0] = []string{"ref-1"}
	result := a.withAnswerAttachments(t.Context(), tools.ToolResult{Content: text}, response)

	var live []attachment.Target
	published := a.publishToolResult(provider.ToolCall{ID: "call", InternalID: "operation", Function: provider.FunctionCall{Name: "question"}},
		execResult{result: result}, func(event AgentEvent) {
			if event.Type == "tool_result" {
				live, _ = event.Data.(map[string]any)["references"].([]attachment.Target)
			}
		})
	if len(live) != 1 || live[0].ReferenceID != "ref-1" {
		t.Fatalf("live result references = %+v", live)
	}
	message := toolResultMessage(published, 1)
	if len(message.Attachments) != 1 || !message.Attachments[0].Valid(message.DisplayContent) || message.Attachments[0].ReferenceID != "ref-1" {
		t.Fatalf("persisted result attachments = %+v", message.Attachments)
	}
}
