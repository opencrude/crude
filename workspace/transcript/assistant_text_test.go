package transcript

import (
	"testing"

	"crude/types/conversation"
)

func TestAssistantTextReadsOneTurn(t *testing.T) {
	c := &Conversation{}
	c.AppendMessage(conversation.Message{Role: conversation.RoleAssistant, Content: "old", TurnGeneration: 1})
	c.AppendMessage(conversation.Message{Role: conversation.RoleUser, Content: "read the file", TurnGeneration: 2})
	c.AppendMessage(conversation.Message{Role: conversation.RoleAssistant, Content: "I will look.", TurnGeneration: 2})
	c.AppendMessage(conversation.Message{Role: conversation.RoleTool, ToolName: "read_file", TurnGeneration: 2})
	c.AppendMessage(conversation.Message{Role: conversation.RoleAssistant, Content: "It has three parts.", TurnGeneration: 2})
	all, last := c.AssistantText(2)
	if all != "I will look.\n\nIt has three parts." || last != "It has three parts." {
		t.Fatalf("AssistantText(2) = %q, %q", all, last)
	}
	if all, last := c.AssistantText(3); all != "" || last != "" {
		t.Fatalf("AssistantText(3) = %q, %q", all, last)
	}
}

func TestStreamCannotAlterAnotherSpeakersAnswer(t *testing.T) {
	c := New()
	c.BeginTurn(conversation.TurnIdentity{Generation: 7, ModelID: "main"})
	c.BeginResponse("r1")
	c.AppendMessage(conversation.Message{Role: conversation.RoleUser, Content: "What color?"})
	c.AppendMessage(conversation.Message{Role: conversation.RoleAssistant, Content: "Cobalt.", TextComplete: true})
	if c.AcceptsStreamText(conversation.RoleAssistant, "\n") {
		t.Error("a completed answer consumed a stream separator")
	}
	c.EnsureAssistant()
	c.AppendToken("The build passed.")
	c.Finish("The build passed.", "completed", "")
	rows := c.Messages()
	if len(rows) != 3 || rows[1].Content != "Cobalt." || rows[2].Content != "The build passed." || rows[2].TurnGeneration != 7 {
		t.Fatalf("mixed or duplicate answers: %d rows: %q", len(rows), rows[1].Content)
	}
}
