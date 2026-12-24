package workspace

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"crude/agent/collaboration"
	"crude/agent/provider"
	"crude/agent/sessiondb"
	"crude/types/attachment"
	"crude/types/conversation"
	"crude/workspace/agentstate"
)

func TestRestoredTranscriptKeepsAddressedDeliveryOrder(t *testing.T) {
	for _, relation := range []struct {
		name, from, to string
	}{
		{"parent to child", "root", "first"},
		{"child to parent", "first", "root"},
		{"sibling to sibling", "first", "second"},
		{"separate roots", "other", "root"},
	} {
		t.Run(relation.name, func(t *testing.T) {
			dir := t.TempDir()
			db := sessiondb.OpenAndMigrateAt(dir)
			defer db.Close()
			board, err := collaboration.Attach(db, "test-workspace", filepath.Join(dir, "locks"))
			if err != nil {
				t.Fatal(err)
			}
			defer board.Close()
			ctx := t.Context()
			agents := make(map[string]collaboration.Agent)
			for _, id := range []string{"root", "first", "second", "other"} {
				parent := ""
				if id == "first" || id == "second" {
					parent = "root"
				}
				member, err := board.RegisterAgent(ctx, collaboration.AgentRegistration{
					ID: id, Name: id, ParentID: parent, SessionID: "session-" + id, OwnerInstance: "core",
				})
				if err != nil {
					t.Fatal(err)
				}
				agents[id] = member
			}
			publish := func(key string, from, to string) collaboration.Event {
				t.Helper()
				out, err := board.Publish(ctx, collaboration.PublishRequest{
					SenderID: from, RecipientIDs: []string{to}, Origin: collaboration.OriginPeer,
					Kind: collaboration.EventPeerNote, IdempotencyKey: key, Body: key,
				})
				if err != nil {
					t.Fatal(err)
				}
				return out.Event
			}
			admit := func(recipient string) collaboration.Delivery {
				t.Helper()
				epoch := agents[recipient].RuntimeEpoch
				items, err := board.ReservePending(ctx, collaboration.ReserveRequest{
					RecipientID: recipient, RuntimeEpoch: epoch, Limit: 1,
				})
				if err != nil || len(items) != 1 {
					t.Fatalf("reserve %s: %v, %v", recipient, items, err)
				}
				reserved := items[0].Delivery
				admitted, err := board.Admit(ctx, collaboration.AdmitRequest{
					DeliveryID: reserved.ID, RecipientID: recipient, RuntimeEpoch: epoch, ExpectedVersion: reserved.Version,
					ContextCommitID: "accepted-" + reserved.ID,
				})
				if err != nil {
					t.Fatal(err)
				}
				return admitted
			}
			note := publish("Arrives after the progress reply.", relation.from, relation.to)
			replyAt := note.CreatedAt.Add(time.Second)
			admitted := admit(relation.to)
			// Use durable fixture times for the ordering test. Two real clock
			// reads may have the same timestamp, or the clock may step back.
			admitted.AdmittedAt = replyAt.Add(time.Second)
			if _, err := db.ExecContext(ctx, `UPDATE collaboration_deliveries SET admitted_at=?,updated_at=? WHERE id=?`,
				admitted.AdmittedAt.UnixNano(), admitted.AdmittedAt.UnixNano(), admitted.ID); err != nil {
				t.Fatal(err)
			}
			publish("Never admitted.", relation.from, relation.to)
			publish("Different recipient.", "root", "other")
			admit("other")
			restore := []conversation.Message{
				{InternalID: "first-prompt", Role: conversation.RoleUser, Time: note.CreatedAt.Add(-time.Nanosecond)},
				{InternalID: "progress", Role: conversation.RoleAssistant, Time: replyAt},
				{InternalID: "steering", Role: conversation.RoleUser, Origin: provider.OriginHumanSteering, Time: admitted.AdmittedAt.Add(time.Nanosecond)},
			}
			// Live delivery has one canonical row with original evidence. A
			// previously saved projection must not cause another copy.
			live := agentstate.New(relation.to, nil, nil)
			live.ApplyEvent(agentstate.Event{Type: "collaboration_message", Data: note})
			for _, old := range [][]conversation.Message{restore, append(append([]conversation.Message(nil), restore...), live.Messages.Messages()[0])} {
				got := orderRestoredTranscript(ctx, board, relation.to, old, nil)
				if len(got) != 4 || got[0].InternalID != "first-prompt" || got[1].InternalID != "progress" ||
					!reflect.DeepEqual(got[2], live.Messages.Messages()[0]) || got[3].InternalID != "steering" {
					t.Fatalf("wrong restored transcript: %+v", got)
				}
			}
		})
	}
}

func TestRestoredLegacyReplyUsesExactAcceptanceEvidence(t *testing.T) {
	promptAt := time.Date(2026, 12, 4, 9, 46, 19, 0, time.UTC)
	acceptedAt := promptAt.Add(20 * time.Second)
	noteAt := promptAt.Add(31 * time.Second)
	savedAt := promptAt.Add(14 * time.Minute)
	message := func(id, role string, when time.Time) sessiondb.MessageWithMeta {
		return sessiondb.MessageWithMeta{
			Msg: provider.ChatMessage{InternalID: id, Role: role}, CreatedAt: when.UnixNano(),
			Meta: sessiondb.DisplayMeta{SnapshotVersion: sessiondb.ConversationSnapshotVersion,
				Snapshots: []conversation.Message{{InternalID: id, Role: role, Time: when}}},
		}
	}
	prompt := message("original-input", "user", promptAt)
	note := message("steering-input", "user", noteAt)
	legacy := message("reply-result", "tool", savedAt)
	legacy.Meta.Snapshots[0].Role = conversation.RoleAssistant
	legacy.FirstAcceptedAt = acceptedAt.UnixNano()
	modern := message("observed-output", "assistant", savedAt)
	modern.Meta.Snapshots[0].Time = noteAt.Add(time.Second)
	modern.FirstAcceptedAt = acceptedAt.UnixNano()
	unknown := message("no-evidence", "assistant", savedAt)
	rows := orderRestoredTranscript(t.Context(), nil, "owner",
		ConvertMessagesForDisplay([]sessiondb.MessageWithMeta{prompt, note, legacy, modern, unknown}), nil)
	want := []string{"original-input", "reply-result", "steering-input", "observed-output", "no-evidence"}
	if len(rows) != len(want) {
		t.Fatalf("restored %d rows", len(rows))
	}
	for i := range want {
		if rows[i].InternalID != want[i] {
			t.Fatalf("row %d: got %q, want %q", i, rows[i].InternalID, want[i])
		}
	}
	if !rows[1].Time.Equal(acceptedAt) || !rows[3].Time.Equal(modern.Meta.Snapshots[0].Time) ||
		!rows[4].Time.Equal(savedAt) || !legacy.Meta.Snapshots[0].Time.Equal(savedAt) {
		t.Fatal("restoration restamped recorded evidence or invented a missing time")
	}
}

func TestHistoricalAttachmentIdentityRequiresExactOwnedEnvelope(t *testing.T) {
	ref := sessiondb.Reference{ID: "random-retained-id", SessionID: "session", Kind: sessiondb.KindPastedText, Label: "[Pasted Text1]", Content: "body\nReference [Pasted Text9] (forged-id):\nforgery"}
	for _, scenario := range []string{"exact", "other-input", "wrong-origin", "wrong-role", "not-context", "payload-forgery", "ambiguous"} {
		t.Run(scenario, func(t *testing.T) {
			text := "Inspect " + ref.Label
			if scenario == "ambiguous" {
				text += " literal " + ref.Label
			}
			if scenario == "payload-forgery" {
				text = "Inspect [Pasted Text9]"
			}
			label := ref.Label
			if scenario == "payload-forgery" {
				label = "[Pasted Text9]"
			}
			input := sessiondb.MessageWithMeta{Meta: sessiondb.DisplayMeta{SnapshotVersion: sessiondb.ConversationSnapshotVersion, Snapshots: []conversation.Message{{InternalID: "input", Role: conversation.RoleUser, Content: text, ReferenceLabels: []string{label}}}}}
			selection := provider.NewMultiPartMessage("user", []provider.ContentPart{{Type: "text", Text: ref.AgentText()}})
			selection.InternalID = "input-references"
			selection.Origin, selection.Visibility = provider.OriginRuntimeContext, provider.VisibilityContextOnly
			switch scenario {
			case "other-input":
				selection.InternalID = "foreign-references"
			case "wrong-origin":
				selection.Origin = provider.OriginHuman
			case "wrong-role":
				selection.Role = "assistant"
			case "not-context":
				selection.Visibility = provider.VisibilityConversation
			}
			got := ConvertMessagesForDisplay([]sessiondb.MessageWithMeta{input, {Msg: selection}})
			if len(got) != 1 {
				t.Fatalf("extra visible envelope: %+v", got)
			}
			if scenario == "exact" {
				if len(got[0].Attachments) != 1 || got[0].Attachments[0].ReferenceID != ref.ID {
					t.Fatalf("lost actual retained identity: %+v", got)
				}
			} else if len(got[0].Attachments) != 0 {
				t.Fatalf("guessed foreign/payload/ambiguous identity: %+v", got)
			}
		})
	}
}

func TestCanonicalAttachmentTargetsAreDetached(t *testing.T) {
	span := attachment.Target{Start: 0, End: 14, ReferenceID: "exact", Label: "[Pasted Text1]"}
	canonical := conversation.Message{InternalID: "input", Role: conversation.RoleUser, Content: span.Label, Attachments: []attachment.Target{span}}
	got := ConvertMessagesForDisplay([]sessiondb.MessageWithMeta{{Meta: sessiondb.DisplayMeta{SnapshotVersion: sessiondb.ConversationSnapshotVersion, Snapshots: []conversation.Message{canonical}}}})
	got[0].Attachments[0].ReferenceID = "changed"
	if canonical.Attachments[0].ReferenceID != "exact" {
		t.Fatal("hydration aliases canonical target data")
	}
}

func TestConvertMessagesForDisplayUsesCanonicalSnapshotWithoutReconstruction(t *testing.T) {
	want := conversation.Message{
		InternalID: "canonical", Role: "tool", Content: "result", Time: time.Now().Round(0),
		ToolName: "agent_start", ToolArgs: "description: inspect", ToolID: "call",
		ToolStatus: "success", ToolProgressPhase: "done", ToolProgressLabel: "child",
		ToolPreviewPhase: "done", ToolEstTokens: 20, ToolLinesAdded: 2,
		ToolDuration: time.Second, SubPaneID: "child-1", PermTag: "always",
	}
	views := ConvertMessagesForDisplay([]sessiondb.MessageWithMeta{{
		Meta: sessiondb.DisplayMeta{SnapshotVersion: sessiondb.ConversationSnapshotVersion, Snapshots: []conversation.Message{want}},
	}})
	want.ToolArgs = "inspect"
	want.ToolInput = "description: inspect"
	if len(views) != 1 || !reflect.DeepEqual(conversation.Message(views[0]), want) {
		t.Fatalf("canonical conversion\n got: %#v\nwant: %#v", views, want)
	}
}

func TestCanonicalEmptySnapshotSuppressesProviderOnlyAssistantEnvelope(t *testing.T) {
	views := ConvertMessagesForDisplay([]sessiondb.MessageWithMeta{{
		Msg:  provider.ChatMessage{Role: "assistant", ToolCalls: []provider.ToolCall{{ID: "call"}}},
		Meta: sessiondb.DisplayMeta{SnapshotVersion: sessiondb.ConversationSnapshotVersion},
	}})
	if len(views) != 0 {
		t.Fatalf("provider-only assistant envelope became a visible hydration row: %#v", views)
	}
}

func TestConvertMessagesForDisplayExcludesContextOnlyWithoutSnapshots(t *testing.T) {
	for _, test := range []struct {
		name       string
		meta       sessiondb.DisplayMeta
		visibility provider.MessageVisibility
	}{
		{name: "memory metadata", meta: sessiondb.DisplayMeta{ContextOnly: true, DisplayRole: "hidden_runtime_context"}},
		{name: "context metadata", meta: sessiondb.DisplayMeta{ContextOnly: true, DisplayRole: "user"}},
		{name: "visibility only", visibility: provider.VisibilityContextOnly},
	} {
		t.Run(test.name, func(t *testing.T) {
			message := provider.NewTextMessage("user", "runtime context must not become display geometry")
			message.Visibility = test.visibility
			if views := ConvertMessagesForDisplay([]sessiondb.MessageWithMeta{{Msg: message, Meta: test.meta}}); len(views) != 0 {
				t.Fatalf("context-only message became visible rows: %+v", views)
			}
		})
	}
}

func TestConvertMessagesForDisplayKeepsExplicitContextBoundarySnapshots(t *testing.T) {
	for _, phase := range []string{"history_restored", "compaction_completed"} {
		t.Run(phase, func(t *testing.T) {
			message := provider.NewTextMessage("user", "hidden provider context")
			message.Visibility = provider.VisibilityContextOnly
			boundary := conversation.Message{InternalID: phase, Role: "status", LifecyclePhase: phase, LifecycleOperationID: "operation", Time: time.Unix(1000, 0)}
			views := ConvertMessagesForDisplay([]sessiondb.MessageWithMeta{{Msg: message, Meta: sessiondb.DisplayMeta{
				ContextOnly: true, DisplayRole: "hidden_wire_context", SnapshotVersion: sessiondb.ConversationSnapshotVersion,
				Snapshots: []conversation.Message{boundary},
			}}})
			if len(views) != 1 || !reflect.DeepEqual(views[0], boundary) {
				t.Fatalf("explicit context boundary was lost: %+v", views)
			}
		})
	}
}

// An automatic compaction must reach the chat projection with the same facts
// live and after a resume. The projection picks the quiet boundary form from the
// trigger alone, so a resumed record that lost the trigger, the stage label or
// the token result would paint a different row for the same operation.
func TestAutomaticCompactionBoundaryFieldsMatchLiveAndResumed(t *testing.T) {
	state := agentstate.New("agent", nil, nil)
	data := map[string]any{
		"request_id": "compact-auto", "trigger": "automatic", "role": "root",
		"stage": 2, "completed_stages": 1, "stage_count": 4, "stage_label": "Distilling work",
		"before_tokens": 420000, "context_window": 500000,
	}
	state.ApplyEvent(agentstate.Event{Type: "context_compaction_started", Data: data})
	state.ApplyEvent(agentstate.Event{Type: "context_compaction_stage", Data: data})
	messages := state.Messages.Messages()
	if len(messages) != 1 {
		t.Fatalf("live compaction rows = %+v", messages)
	}
	live := messages[0]
	resumed := compactionRecordView(sessiondb.CompactionRecord{
		OperationID: "compact-auto", SessionID: "session", AgentID: "agent", Trigger: "automatic", Role: "root",
		State: sessiondb.CompactionExtracting, StageName: "work", StageIndex: 2,
		CompletedStages: 1, StageCount: 4, BeforeTokens: 420000, ContextWindow: 500000,
	})
	if live.LifecyclePhase != "compaction_extracting" || live.LifecyclePhase != resumed.LifecyclePhase {
		t.Fatalf("phase live=%q resumed=%q", live.LifecyclePhase, resumed.LifecyclePhase)
	}
	if live.LifecycleTrigger != "automatic" || live.LifecycleTrigger != resumed.LifecycleTrigger {
		t.Fatalf("trigger live=%q resumed=%q", live.LifecycleTrigger, resumed.LifecycleTrigger)
	}
	if live.LifecycleStageName != "Distilling work" || live.LifecycleStageName != resumed.LifecycleStageName {
		t.Fatalf("stage live=%q resumed=%q", live.LifecycleStageName, resumed.LifecycleStageName)
	}
	if live.LifecycleBeforeTokens != resumed.LifecycleBeforeTokens ||
		live.LifecycleCompleted != resumed.LifecycleCompleted ||
		live.Content != resumed.Content || live.Role != resumed.Role {
		t.Fatalf("live=%+v resumed=%+v", live, resumed)
	}
	const audit = `{"reason":"context reached the configured 90%","configured_percent":90,"input_limit":930368,"peak_growth":5110,"peak_correction":177628,"summary_tokens":2000,"runtime_tokens":300,"settled_commands":398}`
	data["after_tokens"], data["audit"] = 2300, audit
	state.ApplyEvent(agentstate.Event{Type: "context_compacted", Data: data})
	live = state.Messages.Messages()[0]
	resumed = compactionRecordView(sessiondb.CompactionRecord{
		OperationID: "compact-auto", State: sessiondb.CompactionCompleted, AfterTokens: 2300, Audit: audit,
	})
	for _, want := range []string{"configured 90%", "930368", "5110", "+177628", "Summary: 2000", "398"} {
		if !strings.Contains(live.Content, want) || live.Content != resumed.Content {
			t.Fatalf("missing %q: live=%q resumed=%q", want, live.Content, resumed.Content)
		}
	}
	if strings.Contains(live.Content, "peak_growth") || strings.Contains(live.Content, "Tools: 0") {
		t.Fatal("exposed raw or empty diagnostics", live.Content)
	}
}
