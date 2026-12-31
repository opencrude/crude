package turnloop

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"crude/agent/provider"
	"crude/types/conversation"
)

// Some agents name the tool server when they open a call, and ask for
// permission with a title for people. The person gets no second question, and
// each question that the person does get has an id of its own: a client that
// answered one question does not take the next one for it.
func TestPermissionOfACallKeepsWhoRunsIt(t *testing.T) {
	const input = `{"path":"notes.txt"}`
	var before, own, other bool
	var answers []string
	installDriver(t, &scriptedDriver{script: func(ctx context.Context, turn *ExternalTurn) {
		turn.Tool("call-1", ExternalToolCall{Kind: "edit", Title: "crude-read_file", Input: json.RawMessage(input)})
		before = turn.IsCrudeTool("call-1")
		turn.Tool("call-1", ExternalToolCall{Kind: "other", Title: "Read file", Input: json.RawMessage(input)})
		own = turn.IsCrudeTool("call-1")
		turn.Tool("call-2", ExternalToolCall{Kind: "other", Title: "Read file", Input: json.RawMessage(input)})
		other = turn.IsCrudeTool("call-2")
		for range 2 {
			answers = append(answers, turn.AskPermission(ctx, ExternalPermission{ToolID: "call-2", Once: true}))
		}
	}})
	a := drivenTestAgent(t)
	responses := make(chan conversation.BlockResponse, 4)
	seen := map[string]bool{}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	a.Run(ctx, []provider.ChatMessage{provider.NewTextMessage("user", "Read the notes.")}, "system", func(event AgentEvent) {
		if event.Type != "blocking" {
			return
		}
		id := event.Data.(map[string]string)["block_id"]
		if id == "" || seen[id] {
			t.Errorf("two questions have the id %q", id)
		}
		seen[id] = true
		responses <- conversation.BlockResponse{RequestID: id, Outcome: conversation.BlockAnswered, Value: PermissionAllow}
	}, responses, "session-1", nil)
	if !before || !own || other {
		t.Errorf("a call of Crude's tool: %v when it opens, %v when it asks; a call of the agent's tool: %v", before, own, other)
	}
	if len(answers) != 2 || answers[0] != PermissionAllow || answers[1] != PermissionAllow || len(seen) != 2 {
		t.Errorf("answers %q to %d questions", answers, len(seen))
	}
}
