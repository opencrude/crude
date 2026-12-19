package harness

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"crude/agent/provider"
	"crude/agent/turnloop"
	"crude/types/conversation"
)

// formTurn runs one turn and answers each question block with answers.
func (r *fakeRun) formTurn(ctx context.Context, input string, answers func(questions []map[string]any) []string) (runResult, []map[string]any) {
	r.t.Helper()
	messages := []provider.ChatMessage{{Role: "user", Content: provider.TextContent(input), InternalID: "user-" + input, Origin: "human"}}
	blocks := make(chan conversation.BlockResponse, 8)
	var mu sync.Mutex
	var events []turnloop.AgentEvent
	var asked []map[string]any
	emit := func(event turnloop.AgentEvent) {
		mu.Lock()
		events = append(events, event)
		mu.Unlock()
		data, ok := event.Data.(map[string]any)
		if event.Type != "blocking" || !ok {
			return
		}
		var questions []map[string]any
		_ = json.Unmarshal([]byte(data["questions_json"].(string)), &questions)
		mu.Lock()
		asked = append(asked, questions...)
		mu.Unlock()
		var human [4]string
		copy(human[:], answers(questions))
		blocks <- conversation.BlockResponse{RequestID: data["block_id"].(string), Outcome: conversation.BlockAnswered, HumanAnswers: human}
	}
	out := r.agent.Run(ctx, messages, "You are Crude.", emit, blocks, "session-1", nil)
	mu.Lock()
	defer mu.Unlock()
	return runResult{messages: out, events: append([]turnloop.AgentEvent(nil), events...)}, append([]map[string]any(nil), asked...)
}

func TestAgentFormIsAskedAsCrudeQuestions(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	run := newFakeRun(t, "")

	result, asked := run.formTurn(ctx, "please fill the form", func([]map[string]any) []string {
		return []string{"blue", "Fern", "true", "Send answers"}
	})
	if got := result.text(); !strings.Contains(got, "Got name=Fern public=true color=blue.") {
		t.Fatalf("the agent did not get the answers: %q, events %+v", got, result.events)
	}
	if len(asked) != 4 {
		t.Fatalf("questions %+v", asked)
	}
	name := run.agent.Provider.Name
	if first, _ := asked[0]["question"].(string); !strings.Contains(first, name) || !strings.Contains(first, "Tell me about the project.") {
		t.Fatalf("the question does not name the agent and its message: %q", first)
	}
	if options, _ := asked[0]["options"].([]any); len(options) != 2 {
		t.Fatalf("the choice field lost its choices: %+v", asked[0])
	}

	declined, _ := run.formTurn(ctx, "please fill the form", func(questions []map[string]any) []string {
		answers := make([]string, len(questions))
		answers[len(answers)-1] = "Decline"
		return answers
	})
	if got := declined.text(); !strings.Contains(got, "The form was declined.") {
		t.Fatalf("decline: %q", got)
	}

	// A required field without an answer sends nothing.
	missing, _ := run.formTurn(ctx, "please fill the form", func([]map[string]any) []string {
		return []string{"red", "", "false", "Send answers"}
	})
	if got := missing.text(); !strings.Contains(got, "The form was cancelled.") {
		t.Fatalf("missing required answer: %q", got)
	}
}
