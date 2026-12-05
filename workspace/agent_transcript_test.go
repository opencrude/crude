package workspace

import (
	"testing"

	"crude/workspace/transcript"

	"crude/types/conversation"
	"crude/types/reasoning"
)

func TestConversationStreamingLifecycle(t *testing.T) {
	transcript := transcript.New()
	agent := NewAgentState("agent", transcript, &testLogger{})
	identity := conversation.TurnIdentity{Generation: 3, ProviderID: "ollama-cloud", ModelID: "kimi-k3"}

	agent.ApplyEvent(AgentEvent{Type: "turn_started", AgentID: "agent", Data: identity})
	agent.ApplyEvent(AgentEvent{Type: "thinking", AgentID: "agent", Data: reasoning.Delta{Text: "considering"}})
	agent.ApplyEvent(AgentEvent{Type: "stream_token", AgentID: "agent", Data: "hello"})
	agent.Tick(1)

	messages := transcript.Messages()
	if len(messages) != 2 {
		t.Fatalf("message count = %d, want 2", len(messages))
	}
	if messages[0].Role != conversation.RoleThinking || messages[0].ThinkingActive {
		t.Fatalf("thinking message not completed: %#v", messages[0])
	}
	if messages[1].Role != conversation.RoleAssistant || messages[1].Content != "hello" {
		t.Fatalf("assistant message = %#v", messages[1])
	}
	for _, message := range messages {
		if message.TurnGeneration != identity.Generation || message.ProviderID != identity.ProviderID || message.ModelID != identity.ModelID {
			t.Fatalf("live event attribution = %#v", message)
		}
	}
}

func TestCancellingTurnStatusRejectsLateProviderPhase(t *testing.T) {
	state := NewAgentState("agent", nil, nil)
	state.SubmitInput("work")
	state.Cancelling = true
	state.Messages.UpdateTurnStatus(transcript.TurnStatus{Phase: "cancelling"})
	state.ApplyEvent(
		AgentEvent{Type: "phase", Data: map[string]any{"name": "waiting_provider"}})
	messages := state.Messages.Messages()
	if len(messages) != 1 || messages[0].LifecyclePhase != "cancelling" {
		t.Fatalf("late provider phase replaced cancellation: %#v", messages)
	}
}

func TestAgentStateCompactionRetryAndCancellationRemainOneQuietBoundary(t *testing.T) {
	state := NewAgentState("agent", nil, nil)
	handle := func(event AgentEvent) {
		state.ApplyEvent(event)
	}
	base := map[string]any{
		"request_id": "compact-1", "trigger": "manual", "role": "root",
		"stage": 2, "completed_stages": 1, "stage_count": 4,
		"stage_label": "Distilling work", "before_tokens": 155955,
	}
	handle(AgentEvent{Type: "context_compaction_started", Data: base})
	retry := make(map[string]any, len(base)+2)
	for key, value := range base {
		retry[key] = value
	}
	retry["retry"] = 2
	retry["retry_limit"] = 3
	retry["error"] = "download stalled"
	handle(AgentEvent{Type: "context_compaction_retrying", Data: retry})
	if messages := state.Messages.Messages(); len(messages) != 1 || messages[0].LifecycleRetryAttempt != 2 || messages[0].LifecycleOperationID != "compact-1" {
		t.Fatalf("retry lifecycle=%+v", messages)
	}
	state.BeginCancellation()
	if got := state.Messages.Messages()[0].LifecyclePhase; got != "compaction_cancelling" {
		t.Fatalf("cancelling phase=%q", got)
	}
	handle(AgentEvent{Type: "context_compaction_cancelled", Data: retry})
	messages := state.Messages.Messages()
	if len(messages) != 1 || messages[0].LifecyclePhase != "compaction_cancelled" || state.Running || state.Cancelling {
		t.Fatalf("cancelled lifecycle=%+v running=%v cancelling=%v", messages, state.Running, state.Cancelling)
	}
}

func TestAutomaticCompactionFailureDoesNotAppendDuplicateErrorRow(t *testing.T) {
	state := NewAgentState("agent", nil, nil)
	data := map[string]any{
		"request_id": "compact-failed", "trigger": "automatic", "role": "root",
		"stage": 3, "completed_stages": 2, "stage_count": 4,
		"stage_label": "Capturing state", "error": "download recovery exhausted",
	}
	state.ApplyEvent(AgentEvent{Type: "context_compaction_failed", Data: data})
	state.ApplyEvent(AgentEvent{Type: "error", Data: "context compaction failed"})
	messages := state.Messages.Messages()
	if len(messages) != 1 || messages[0].LifecyclePhase != "compaction_failed" || messages[0].Role != conversation.RoleStatus {
		t.Fatalf("automatic failure produced duplicate transcript noise: %+v", messages)
	}
}
