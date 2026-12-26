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
