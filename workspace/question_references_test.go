package workspace

import (
	"testing"

	"crude/types/attachment"
	"crude/types/conversation"
	"crude/workspace/agentstate"
)

// A live question result names the attachments of its answers. The tool row
// keeps them as spans of its own text, so the transcript opens them as it
// opens prompt attachments, before the session is ever reopened.
func TestLiveQuestionResultKeepsAnswerAttachments(t *testing.T) {
	state := agentstate.New("root", nil, nil)
	state.ApplyEvent(agentstate.Event{Type: "turn_started", Data: conversation.TurnIdentity{Generation: 1, ModelID: "test-model"}})
	state.ApplyEvent(agentstate.Event{Type: "tool_call", Data: map[string]any{"internal_id": "call-1", "tool_id": "tool-1", "name": "question"}})
	result := "Q1: Which window?\nA1: this one [Pasted IMG1]"
	state.ApplyEvent(agentstate.Event{Type: "tool_result", Data: map[string]any{
		"internal_id": "call-1", "tool_id": "tool-1", "name": "question", "result": result,
		"references": []attachment.Target{{ReferenceID: "ref-1", Label: "[Pasted IMG1]"}},
	}})
	var row *conversation.Message
	for _, message := range state.Messages.Messages() {
		if message.ToolName == "question" {
			row = &message
		}
	}
	if row == nil || row.TurnGeneration != 1 {
		t.Fatal("the question has no tool row for this turn")
	}
	if len(row.Attachments) != 1 || row.Attachments[0].ReferenceID != "ref-1" || !row.Attachments[0].Valid(row.Content) {
		t.Fatalf("live row attachments = %+v in %q", row.Attachments, row.Content)
	}
}
