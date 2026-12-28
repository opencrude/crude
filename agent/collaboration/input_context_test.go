package collaboration

import (
	"encoding/json"
	"strings"
	"testing"

	"crude/types/attachment"
)

func TestSteeringContextIsPrivateAndFollowsDelivery(t *testing.T) {
	store, _ := openTestStore(t)
	other, recipient := registerTestAgents(t, store)
	const text = "[review · Skill]"
	const private = "private capability preparation"
	ctx := t.Context()
	run, err := store.StartRun(ctx, StartRunRequest{AgentID: recipient.ID, RuntimeEpoch: recipient.RuntimeEpoch, Origin: OriginHuman})
	if err != nil {
		t.Fatal(err)
	}
	request := PublishRequest{
		Origin: OriginHuman, Kind: EventHumanSteering, SenderID: "human", SenderName: "Tester",
		IdempotencyKey: "private-context", RecipientIDs: []string{recipient.ID}, RunID: run.ID, Body: text,
		References:      []Reference{{Kind: "prompt_reference", ID: "ref_1"}},
		AttachmentSpans: []attachment.Target{{Start: 0, End: len([]rune(text)), Label: text, ReferenceID: "ref_1"}},
		InputContext:    []string{private},
	}
	result, err := store.Publish(ctx, request)
	if err != nil || len(result.Deliveries) != 1 {
		t.Fatalf("human message was not published: %+v %v", result, err)
	}
	if raw, err := json.Marshal(result.Event); err != nil || strings.Contains(string(raw), private) {
		t.Fatalf("the public event exposed private context: %s (%v)", raw, err)
	}
	delivery := result.Deliveries[0]
	parts, err := store.ReadInputContext(ctx, delivery.ID, result.Event.ID, recipient.ID)
	if err != nil || len(parts) != 1 || parts[0] != private {
		t.Fatalf("exact delivery lost its context: %v (%v)", parts, err)
	}
	parts, err = store.ReadInputContext(ctx, delivery.ID, result.Event.ID, other.ID)
	if err != nil || len(parts) != 0 {
		t.Fatalf("another recipient could read the context: %v (%v)", parts, err)
	}
	duplicate, err := store.Publish(ctx, request)
	if err != nil || !duplicate.Duplicate || duplicate.Deliveries[0].ID != delivery.ID {
		t.Fatal("retry created another delivery instead of retaining the accepted one")
	}
	request.IdempotencyKey = "voice-context"
	request.References, request.AttachmentSpans = nil, nil
	voice, err := store.Publish(ctx, request)
	if err != nil || len(voice.Deliveries) != 1 {
		t.Fatalf("voice steering: %v", err)
	}
	parts, err = store.ReadInputContext(ctx, voice.Deliveries[0].ID, voice.Event.ID, recipient.ID)
	if err != nil || len(parts) != 1 || parts[0] != private {
		t.Fatalf("voice context without a recording: %v %v", parts, err)
	}
	request.Origin, request.Kind, request.SenderID = OriginPeer, EventPeerNote, other.ID
	if _, err := store.Publish(ctx, request); err == nil {
		t.Fatal("peer input attached private human context")
	}
}
