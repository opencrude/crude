package transcript

import (
	"reflect"
	"testing"

	"crude/agent/provider"
	"crude/types/command"
	"crude/types/conversation"
	"crude/types/recovery"
)

func ownedMessageFixture() conversation.Message {
	return conversation.Message{
		InternalID: "message", Role: conversation.RoleUser, Content: "accepted text",
		ReferenceLabels: []string{"attachment"},
		Collaboration: &provider.CollaborationAttribution{
			EventID: "event", SenderID: "sender", RecipientIDs: []string{"recipient"},
			RecipientNames: []string{"Recipient"},
			Command:        &command.Outcome{Handle: "build", Command: "go build ./..."},
		},
		Recovery: &recovery.Status{ID: "incident", Detail: "original diagnostic"},
	}
}

func mutateMessageReferences(message conversation.Message) {
	message.ReferenceLabels[0] = "changed attachment"
	message.Collaboration.EventID = "changed event"
	message.Collaboration.RecipientIDs[0] = "changed recipient"
	message.Collaboration.RecipientNames[0] = "changed name"
	message.Collaboration.Command.Handle = "changed command"
	message.Recovery.Detail = "changed diagnostic"
}

func TestConversationOwnsAppendedNestedData(t *testing.T) {
	chat := New()
	source := ownedMessageFixture()
	chat.AppendMessage(source)
	version := chat.Version()
	mutateMessageReferences(source)
	if got := chat.Messages()[0]; !reflect.DeepEqual(got, ownedMessageFixture()) {
		t.Fatalf("producer changed accepted conversation through nested references: %+v", got)
	}
	if chat.Version() != version {
		t.Fatal("detaching input changed the conversation revision")
	}
}

func TestConversationObserversCannotMutateEachOther(t *testing.T) {
	chat := New()
	chat.AppendMessage(ownedMessageFixture())
	first, second := chat.Messages(), chat.Messages()
	version := chat.Version()
	mutateMessageReferences(first[0])
	if !reflect.DeepEqual(second[0], ownedMessageFixture()) {
		t.Fatal("one observer changed another observer's retained snapshot")
	}
	if got := chat.Messages()[0]; !reflect.DeepEqual(got, ownedMessageFixture()) {
		t.Fatal("observer changed the canonical conversation")
	}
	if chat.Version() != version {
		t.Fatal("reading snapshots mutated the source revision")
	}
}

func TestConversationSettlementReturnsDetachedEvidence(t *testing.T) {
	chat := New()
	chat.AppendPendingSteering(ownedMessageFixture())
	settled := chat.SettlePendingSteeringMessages([]string{"message"})
	if len(settled) != 1 || settled[0].PendingSteering {
		t.Fatal("steering was not settled")
	}
	mutateMessageReferences(settled[0])
	if got := chat.Messages()[0]; !reflect.DeepEqual(got, ownedMessageFixture()) {
		t.Fatal("settlement result changed retained canonical evidence")
	}
}

func TestConversationActiveThinkingReturnsDetachedEvidence(t *testing.T) {
	chat := New()
	message := ownedMessageFixture()
	message.Role, message.ThinkingActive = conversation.RoleThinking, true
	chat.AppendMessage(message)
	thought, ok := chat.ActiveThinking()
	if !ok {
		t.Fatal("active thought missing")
	}
	mutateMessageReferences(thought)
	want := ownedMessageFixture()
	want.Role, want.ThinkingActive = conversation.RoleThinking, true
	if got, ok := chat.ActiveThinking(); !ok || !reflect.DeepEqual(got, want) {
		t.Fatal("thinking projection changed canonical evidence")
	}
}
