package transcript

import (
	"testing"

	"crude/types/conversation"
)

func TestReplyGrowsInPlaceAndStaysApartFromLaterText(t *testing.T) {
	source, replica := New(), New()
	source.BeginTurn(conversation.TurnIdentity{Generation: 1, ModelID: "claude-opus-5-6"})
	for _, text := range []string{"Yes, ", "Yes, the keys", "Yes, the keys are swapped."} {
		source.ShowReply("call", text)
		if err := replica.InstallDelta(source.ChangesSince(replica.Version())); err != nil {
			t.Fatal(err)
		}
	}
	source.UpdateToolStreaming("tool", "tool-id", "read_file", map[string]any{"target": "one.go"})
	source.ShowReply("call", "Yes, the keys are swapped.")
	source.ShowReply("second", "I found it.")
	// The next response starts its own message, also when nothing is between.
	source.EnsureAssistant()
	source.AppendToken("The work is complete.")
	if err := replica.InstallDelta(source.ChangesSince(replica.Version())); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]*Conversation{"owner": source, "remote window": replica} {
		var got []string
		for _, message := range c.Messages() {
			got = append(got, message.Role+":"+message.Content)
			if message.Role == conversation.RoleAssistant && message.ModelID != "claude-opus-5-6" {
				t.Errorf("%s: %q has no model", name, message.Content)
			}
		}
		want := []string{"assistant:Yes, the keys are swapped.", "tool:", "assistant:I found it.", "assistant:The work is complete."}
		if len(got) != len(want) {
			t.Fatalf("%s: rows = %q", name, got)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("%s: rows = %q, want %q", name, got, want)
			}
		}
	}
	source.ShowReply("empty", " \n")
	if source.ShowsReply("empty") {
		t.Fatal("a call without text made an empty message")
	}
}
