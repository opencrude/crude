package transcript

import (
	"reflect"
	"testing"
	"time"

	"crude/agent/provider"
	"crude/types/conversation"
)

func TestConversationKeepsImmutableIdentityPerTurnDerivedMessage(t *testing.T) {
	transcript := New()
	first := conversation.TurnIdentity{Generation: 1, ProviderID: "provider-a", AccountID: "personal", ModelID: "model-a"}
	if !transcript.BeginTurn(first) {
		t.Fatal("first turn identity was rejected")
	}
	transcript.AppendThinking("reasoning")
	transcript.UpdateToolCall("tool-a", "internal-a", "read_file", "a.go")
	transcript.EnsureAssistant()
	transcript.AppendToken("first answer")

	second := conversation.TurnIdentity{Generation: 2, ProviderID: "provider-a", AccountID: "work", ModelID: "model-b"}
	if !transcript.BeginTurn(second) {
		t.Fatal("second turn identity was rejected")
	}
	transcript.AppendMessage(conversation.Message{Role: conversation.RoleUser, Content: "continue"})
	transcript.EnsureAssistant()
	transcript.AppendToken("second answer")

	if transcript.BeginTurn(first) {
		t.Fatal("stale turn identity moved attribution backward")
	}
	messages := transcript.Messages()
	for _, message := range messages[:3] {
		if message.Role == conversation.RoleThinking || message.Role == conversation.RoleTool || message.Role == conversation.RoleAssistant {
			if message.ModelID != "model-a" || message.ProviderID != "provider-a" || message.AccountID != "personal" || message.TurnGeneration != 1 {
				t.Fatalf("first turn message was relabeled: %#v", message)
			}
		}
	}
	last := messages[len(messages)-1]
	if last.Role != conversation.RoleAssistant || last.ModelID != "model-b" || last.ProviderID != "provider-a" || last.AccountID != "work" || last.TurnGeneration != 2 {
		t.Fatalf("second turn assistant attribution = %#v", last)
	}
}

func TestMessageContainsNoPresentationCacheFields(t *testing.T) {
	typeOfMessage := reflect.TypeFor[conversation.Message]()
	for _, name := range []string{"CachedLines", "CursorLine", "StreamCompletedLines", "StreamCompletedLen", "SessionPickerSessions"} {
		if _, ok := typeOfMessage.FieldByName(name); ok {
			t.Fatalf("workspace Message contains TUI presentation field %s", name)
		}
	}
}

func TestConversationToolLifecycle(t *testing.T) {
	transcript := New()
	transcript.UpdateToolStreaming("tool-1", "internal-1", "read_file", map[string]any{
		"target":            "main.go",
		"content_lines_int": 12,
	})
	transcript.UpdateToolCall("tool-1", "internal-1", "read_file", "main.go")
	transcript.SetToolPermTag("tool-1", "internal-1", "allowed")
	transcript.UpdateToolResult("tool-1", "internal-1", "contents", ToolResult{Tokens: 20})

	messages := transcript.Messages()
	if len(messages) != 1 {
		t.Fatalf("message count = %d, want 1", len(messages))
	}
	message := messages[0]
	if message.ToolPreviewPhase != "preparing" || message.ToolStatus == "success" {
		t.Fatalf("atomic tool skipped preparing: %#v", message)
	}
	firstTick := time.Now().Add(time.Second)
	if !transcript.AdvanceToolLifecycles(firstTick) {
		t.Fatal("tool did not advance to doing")
	}
	message = transcript.Messages()[0]
	if message.ToolPreviewPhase != "streaming" || message.ToolStatus == "success" {
		t.Fatalf("atomic tool skipped doing: %#v", message)
	}
	if !transcript.AdvanceToolLifecycles(firstTick.Add(time.Second)) {
		t.Fatal("tool did not advance to done")
	}
	message = transcript.Messages()[0]
	if message.ToolStatus != "success" || message.ToolPreviewPhase != "done" || message.Content != "contents" || message.PermTag != "allowed" {
		t.Fatalf("unexpected tool message: %#v", message)
	}
}

func TestConversationSnapshotDoesNotExposeMutableState(t *testing.T) {
	transcript := New()
	transcript.AppendMessage(conversation.Message{Role: conversation.RoleUser, Content: "original"})

	snapshot := transcript.Messages()
	snapshot[0].Content = "mutated"

	if got := transcript.Messages()[0].Content; got != "original" {
		t.Fatalf("snapshot mutation changed conversation: %q", got)
	}
}

func TestConversationFinishCancelledPreservesContentAndAppendsStop(t *testing.T) {
	transcript := New()
	transcript.AppendMessage(conversation.Message{Role: conversation.RoleAssistant, Content: "partial"})
	transcript.Finish("", "cancelled", "stop")

	message := transcript.Messages()[0]
	if message.Incomplete || message.Content != "partial" || len(transcript.Messages()) != 2 || transcript.Messages()[1].LifecyclePhase != "stopped" {
		t.Fatalf("unexpected cancelled message: %#v", message)
	}
}

func TestConversationThinkingRetainsIdentityAndPosition(t *testing.T) {
	transcript := New()
	transcript.BeginTurn(conversation.TurnIdentity{Generation: 2, ModelID: "model", ProviderID: "provider"})
	transcript.AppendThinking("private reasoning")
	original := transcript.Messages()[0]
	transcript.AppendThinking(" continued")
	transcript.MarkAllThinkingDone()
	transcript.AppendMessage(conversation.Message{Role: conversation.RoleTool, ToolName: "read_file"})
	got := transcript.Messages()
	if len(got) != 2 || got[0].InternalID != original.InternalID || got[0].Content != "private reasoning continued" || got[0].ThinkingActive || got[0].SubPaneID != "" || got[0].ModelID != "model" {
		t.Fatalf("canonical reasoning lost identity or content: %+v", got)
	}
}

func TestConversationNewThinkingDoesNotExtendSettledBlock(t *testing.T) {
	transcript := New()
	transcript.AppendThinking("first block")
	transcript.MarkAllThinkingDone()
	first := transcript.Messages()[0]
	transcript.AppendThinking("second block")
	messages := transcript.Messages()
	if len(messages) != 2 || !reflect.DeepEqual(messages[0], first) || !messages[1].ThinkingActive || messages[1].InternalID == first.InternalID {
		t.Fatalf("new reasoning overwrote settled evidence: %+v", messages)
	}
}

func TestTurnStatusStaysLastAcrossSteeringAndTransformsInPlace(t *testing.T) {
	transcript := New()
	transcript.AppendMessage(conversation.Message{Role: conversation.RoleUser, Content: "start"})
	transcript.UpdateTurnStatus(TurnStatus{Phase: "preparing", Progress: 25})
	statusID := transcript.Messages()[1].InternalID
	transcript.AppendMessage(conversation.Message{Role: conversation.RoleUser, Content: "human steering: include tests"})

	messages := transcript.Messages()
	if len(messages) != 3 || messages[1].Content != "human steering: include tests" || messages[2].Role != conversation.RoleStatus {
		t.Fatalf("human steering did not stay before live status: %#v", messages)
	}
	transcript.UpdateToolStreaming("tool-1", "internal-1", "read_file", map[string]any{"target": "main.go"})
	messages = transcript.Messages()
	if len(messages) != 3 || messages[2].Role != conversation.RoleTool || messages[2].InternalID != statusID || messages[2].ToolID != "tool-1" {
		t.Fatalf("status did not transform in place after human steering: %#v", messages)
	}
}

func TestPendingSteeringSettlementRetainsEveryLocallyAcceptedMessage(t *testing.T) {
	transcript := New()
	consumed := transcript.AppendPendingSteering(conversation.Message{Role: conversation.RoleUser, Content: "keep me"})
	cancelled := transcript.AppendPendingSteering(conversation.Message{Role: conversation.RoleUser, Content: "keep stopped note"})
	if !transcript.ConsumePendingSteering(consumed) {
		t.Fatal("consumed human steering was not resolved")
	}
	if settled := transcript.SettlePendingSteeringIDs([]string{cancelled}); settled != 1 {
		t.Fatalf("settled=%d, want 1", settled)
	}
	messages := transcript.Messages()
	if len(messages) != 2 || messages[0].Content != "keep me" || messages[1].Content != "keep stopped note" || messages[0].PendingSteering || messages[1].PendingSteering {
		t.Fatalf("canonical messages=%#v", messages)
	}
}

func TestPendingSteeringStaysAfterProviderOutputUntilAcknowledged(t *testing.T) {
	transcript := New()
	transcript.UpdateTurnStatus(TurnStatus{Phase: "waiting_provider"})
	pendingID := transcript.AppendPendingSteering(conversation.Message{Role: conversation.RoleUser, Content: "include tests"})
	transcript.UpdateToolStreaming("tool-1", "internal-1", "write_file", map[string]any{
		"target": "main.go", "content_lines_int": 3,
	})

	messages := transcript.Messages()
	if len(messages) != 2 || messages[0].Role != conversation.RoleTool || !messages[1].PendingSteering || messages[1].InternalID != pendingID {
		t.Fatalf("pending human steering was not pinned after live output: %#v", messages)
	}
	if !transcript.ConsumePendingSteering(pendingID) {
		t.Fatal("pending human steering acknowledgement was rejected")
	}
	transcript.AppendMessage(conversation.Message{Role: conversation.RoleAssistant, Content: "now I saw it"})
	messages = transcript.Messages()
	if len(messages) != 3 || messages[1].InternalID != pendingID || messages[1].PendingSteering || messages[2].Role != conversation.RoleAssistant {
		t.Fatalf("acknowledged human steering did not rejoin chronology: %#v", messages)
	}
}

func TestStreamCompletionWithQueuedTailDoesNotDuplicateAnswer(t *testing.T) {
	c := New()
	c.AppendPendingSteering(conversation.Message{InternalID: "next", Role: conversation.RoleUser, Content: "next prompt"})
	c.EnsureAssistant()
	c.AppendToken("one accepted answer")
	c.Finish("one accepted answer", "completed", "")
	messages := c.Messages()
	if len(messages) != 2 || messages[0].Role != conversation.RoleAssistant || messages[0].Content != "one accepted answer" || messages[1].InternalID != "next" || !messages[1].PendingSteering {
		t.Fatalf("completion duplicated output or consumed pending input: %+v", messages)
	}
}

func TestSteeringAdmissionMovesAboveTurnIndicatorAndRejectedNotesReturn(t *testing.T) {
	transcript := New()
	transcript.UpdateTurnStatus(TurnStatus{Phase: "preparing"})
	first := transcript.AppendPendingSteering(conversation.Message{Role: conversation.RoleUser, Content: "first"})
	second := transcript.AppendPendingSteering(conversation.Message{Role: conversation.RoleUser, Content: "second"})
	if !transcript.ConsumePendingSteering(first) {
		t.Fatal("first upload was not acknowledged")
	}
	messages := transcript.Messages()
	if len(messages) != 3 || messages[0].InternalID != first || messages[0].PendingSteering || messages[1].Role != conversation.RoleStatus || messages[2].InternalID != second || !messages[2].PendingSteering {
		t.Fatalf("upload handoff did not move note above indicator: %+v", messages)
	}
	settled := transcript.SettlePendingSteeringMessages([]string{first, second})
	if len(settled) != 2 || settled[0].Content != "first" || settled[1].Content != "second" || len(transcript.Messages()) != 3 {
		t.Fatalf("stopped upload did not retain both notes in order: %+v, remaining %+v", settled, transcript.Messages())
	}
}

func TestAttachSubPanePromotesExistingSubAgentToolWithoutDuplicate(t *testing.T) {
	transcript := New()
	transcript.UpdateToolCall("tool-1", "internal-1", "agent_start", "category: researcher description: survey")
	if !transcript.AttachSubPaneToTool("tool-1", "child-1", "Lily — survey") {
		t.Fatal("active sub-agent tool row was not promoted")
	}
	transcript.UpdateToolResult("tool-1", "internal-1", "completed", ToolResult{})
	now := time.Now().Add(time.Second)
	transcript.AdvanceToolLifecycles(now)
	transcript.AdvanceToolLifecycles(now.Add(time.Second))
	messages := transcript.Messages()
	if len(messages) != 1 || messages[0].SubPaneID != "child-1" || messages[0].ToolProgressLabel != "Lily — survey" || messages[0].ToolStatus == "calling" {
		t.Fatalf("promoted sub-agent lifecycle = %+v", messages)
	}
}

func TestAttachSubPaneCorrelatesParallelCallsAndRejectsUnmatched(t *testing.T) {
	transcript := New()
	transcript.UpdateToolCall("first", "first-id", "agent_start", "survey")
	transcript.UpdateToolCall("second", "second-id", "agent_start", "implement")
	if transcript.AttachSubPaneToTool("missing", "ghost", "ghost") ||
		!transcript.AttachSubPaneToTool("first", "child-a", "Lily — survey") ||
		!transcript.AttachSubPaneToTool("second", "child-b", "Jane — implement") ||
		transcript.AttachSubPaneToTool("first", "child-c", "duplicate") {
		t.Fatal("failed to correlate children by exact tool call IDs")
	}
	msgs := transcript.Messages()
	if len(msgs) != 2 || msgs[0].SubPaneID != "child-a" || msgs[1].SubPaneID != "child-b" {
		t.Fatalf("parallel child links crossed: %+v", msgs)
	}
}

func TestMarkAllThinkingDoneRecordsDuration(t *testing.T) {
	transcript := New()
	transcript.AppendMessage(conversation.Message{
		Role:           conversation.RoleThinking,
		Content:        "reasoning",
		Time:           time.Now().Add(-3 * time.Second),
		ThinkingActive: true,
	})
	transcript.MarkAllThinkingDone()
	messages := transcript.Messages()
	if len(messages) != 1 {
		t.Fatalf("message count = %d, want 1", len(messages))
	}
	msg := messages[0]
	if msg.ThinkingActive || msg.ThinkingInterrupted {
		t.Fatalf("thinking block still active: %#v", msg)
	}
	if msg.ThinkingDuration < 3*time.Second {
		t.Fatalf("ThinkingDuration = %v, want >= 3s", msg.ThinkingDuration)
	}
	// Repeated MarkAllThinkingDone calls must not recompute the duration.
	first := msg.ThinkingDuration
	transcript.MarkAllThinkingDone()
	if got := transcript.Messages()[0].ThinkingDuration; got != first {
		t.Fatalf("duration recomputed on second call: %v -> %v", first, got)
	}
}

func TestMarkAllThinkingInterruptedRecordsDuration(t *testing.T) {
	transcript := New()
	transcript.AppendMessage(conversation.Message{
		Role:           conversation.RoleThinking,
		Content:        "reasoning",
		Time:           time.Now().Add(-2 * time.Second),
		ThinkingActive: true,
	})
	transcript.MarkAllThinkingInterrupted()
	msg := transcript.Messages()[0]
	if !msg.ThinkingInterrupted {
		t.Fatalf("thinking block not interrupted: %#v", msg)
	}
	if msg.ThinkingDuration < 2*time.Second {
		t.Fatalf("ThinkingDuration = %v, want >= 2s", msg.ThinkingDuration)
	}
}

func TestQueuedCompactionFollowsLiveOutputAndBecomesOneBoundary(t *testing.T) {
	c := New()
	c.EnsureAssistant()
	c.AppendToken("not ")
	wait := TurnStatus{Phase: "compaction_queued", OperationID: "compact-a"}
	c.UpdateTurnStatus(wait)
	queued := c.Messages()[1]
	c.UpdateTurnStatus(wait)
	c.EnsureAssistant()
	c.AppendToken("finished")
	c.Finish("not finished", "completed", "")
	if rows := c.Messages(); len(rows) != 2 || rows[0].Content != "not finished" || rows[1].InternalID != queued.InternalID {
		t.Fatalf("waiting command fragmented or duplicated the reply: %+v", rows)
	}
	if c.PendingSteeringCount() != 0 || c.ConsumePendingSteering(queued.InternalID) {
		t.Fatal("compaction was treated as model input")
	}
	c.AppendPendingSteering(conversation.Message{Role: conversation.RoleUser, Content: "next"})
	c.UpdateTurnStatus(TurnStatus{Phase: "compaction_cancelled", OperationID: wait.OperationID})
	c.UpdateTurnStatus(wait) // a repeated receipt must not reopen the row
	rows := c.Messages()
	if len(rows) != 3 || rows[1].InternalID != queued.InternalID || rows[1].LifecyclePhase != "compaction_cancelled" || !rows[2].PendingSteering {
		t.Fatalf("wrong cancellation or replay: %+v", rows)
	}
}

func TestCompactionOperationRowsSurviveTurnCleanupAndRemainIDScoped(t *testing.T) {
	transcript := New()
	transcript.UpdateTurnStatus(TurnStatus{
		Phase: "compaction_extracting", OperationID: "compact-a", StageName: "Capturing state",
		StageIndex: 3, Completed: 2, StageCount: 4,
	})
	transcript.UpdateTurnStatus(TurnStatus{Phase: "preparing"})
	transcript.ClearTurnStatus()
	messages := transcript.Messages()
	if len(messages) != 1 || messages[0].LifecycleOperationID != "compact-a" || messages[0].LifecycleStageName != "Capturing state" {
		t.Fatalf("durable operation row was consumed with turn status: %+v", messages)
	}
	transcript.UpdateTurnStatus(TurnStatus{
		Phase: "compaction_completed", OperationID: "compact-a", Completed: 4, StageCount: 4,
		BeforeTokens: 155955, AfterTokens: 10476,
	})
	transcript.UpdateTurnStatus(TurnStatus{
		Phase: "compaction_preparing", OperationID: "compact-b", StageCount: 4,
	})
	messages = transcript.Messages()
	if len(messages) != 2 || messages[0].LifecyclePhase != "compaction_completed" || messages[1].LifecycleOperationID != "compact-b" {
		t.Fatalf("operation IDs did not retain independent rows: %+v", messages)
	}
}

func TestCompletedCompactionStaysInNaturalFlowAndThinkingChunksCoalesceAfterIt(t *testing.T) {
	transcript := New()
	transcript.AppendMessage(conversation.Message{Role: conversation.RoleUser, Content: "compact this"})
	transcript.UpdateTurnStatus(TurnStatus{
		Phase: "compaction_completed", OperationID: "compact-1", Completed: 4, StageCount: 4,
	})
	transcript.AppendMessage(conversation.Message{Role: conversation.RoleUser, Content: "continue after compact"})
	transcript.AppendThinking("first ")
	transcript.AppendThinking("second")
	messages := transcript.Messages()
	if len(messages) != 4 {
		t.Fatalf("messages=%+v", messages)
	}
	if messages[1].LifecycleOperationID != "compact-1" || messages[2].Content != "continue after compact" {
		t.Fatalf("compaction boundary escaped chronological position: %+v", messages)
	}
	if messages[3].Role != conversation.RoleThinking || messages[3].Content != "first second" {
		t.Fatalf("post-compaction thinking fragmented: %+v", messages)
	}
}

func TestCancellationDoesNotMarkPreviousTurnIncomplete(t *testing.T) {
	c := New()
	c.AppendMessage(conversation.Message{InternalID: "old", Role: conversation.RoleAssistant, Content: "Prior turn completed"})
	c.AppendMessage(conversation.Message{InternalID: "new", Role: conversation.RoleUser, Content: "New request"})
	c.Finish("", "cancelled", "stop")
	msgs := c.Messages()
	if msgs[0].Incomplete {
		t.Fatal("cancelling a new turn invalidated previous completed work")
	}
	last := msgs[len(msgs)-1]
	if last.Role != conversation.RoleStatus || last.LifecyclePhase != "stopped" {
		t.Fatalf("missing clear stopped outcome: %+v", last)
	}
}

func TestLastPromptIDSkipsSteeringAndCancelledInput(t *testing.T) {
	c := New()
	c.AppendMessage(conversation.Message{Role: conversation.RoleUser, InternalID: "earlier"})
	c.AppendMessage(conversation.Message{Role: conversation.RoleUser, Origin: provider.OriginHuman, InternalID: "current"})
	c.AppendMessage(conversation.Message{Role: conversation.RoleUser, Origin: provider.OriginHumanSteering, InternalID: "steering"})
	c.AppendMessage(conversation.Message{Role: conversation.RoleAssistant, InternalID: "answer"})
	c.AppendMessage(conversation.Message{Role: conversation.RoleUser, LifecyclePhase: conversation.InputCancelled, InternalID: "cancelled"})
	if got := c.LastPromptID(); got != "current" {
		t.Fatal(got)
	}
	c.AppendMessage(conversation.Message{Role: conversation.RoleUser, Origin: provider.OriginPeer, Collaboration: &provider.CollaborationAttribution{HistoryMessageID: "linked"}})
	if got := c.LastPromptID(); got != "linked" {
		t.Fatal(got)
	}
}
