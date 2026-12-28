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

// A reader must know when a message is whole, also in another window and while
// the agent works on.
func TestTextCompleteWhenNothingCanGrowIt(t *testing.T) {
	source, replica := New(), New()
	source.BeginTurn(conversation.TurnIdentity{Generation: 1})
	check := func(step, id string, want bool) {
		t.Helper()
		if err := replica.InstallDelta(source.ChangesSince(replica.Version())); err != nil {
			t.Fatal(err)
		}
		for name, c := range map[string]*Conversation{"owner": source, "remote window": replica} {
			if got := c.TextComplete(id); got != want {
				t.Errorf("%s, %s: complete = %v, want %v", step, name, got, want)
			}
		}
	}
	source.ShowReply("call", "Yes, ")
	check("reply arrives", replyPrefix+"call", false)
	source.ShowReply("call", "Yes, the keys are swapped.")
	source.UpdateTurnStatus(TurnStatus{Phase: "working"})
	check("whole text, call not sent", replyPrefix+"call", false)
	source.CompleteReply("call")
	check("reply sent", replyPrefix+"call", true)
	source.EnsureAssistant()
	source.AppendToken("I will")
	last := source.lastNonPending().InternalID
	check("answer arrives", last, false)
	source.UpdateToolStreaming("tool", "tool-id", "read_file", map[string]any{"target": "one.go"})
	check("a tool follows the answer", last, true)
	check("unknown message", "missing", false)

	// The network drops: half a reply is marked, a whole one is not.
	source.ShowReply("half", "I am ch")
	source.InterruptReply("half")
	source.InterruptReply("call")
	source.CompleteReply("whole")
	source.ShowReply("whole", "It works.")
	source.CompleteReply("whole")
	source.MarkError("The provider is not available.")
	for id, want := range map[string]bool{"half": true, "call": false, "whole": false} {
		if message, _ := source.Message(replyPrefix + id); message.Incomplete != want {
			t.Errorf("%s: incomplete = %v, want %v", id, message.Incomplete, want)
		}
	}
}

// The service closes a text long before the next content shows that it ended,
// also in another window. More text can still join the same message.
func TestTextEndsBeforeTheNextContent(t *testing.T) {
	source, replica := New(), New()
	source.BeginTurn(conversation.TurnIdentity{Generation: 1, ModelID: "claude-opus-5-6"})
	check := func(step string, whole bool, text, more string) {
		t.Helper()
		if err := replica.InstallDelta(source.ChangesSince(replica.Version())); err != nil {
			t.Fatal(err)
		}
		for name, c := range map[string]*Conversation{"owner": source, "remote window": replica} {
			replies := c.RepliesAfter(1, "")
			if len(replies) != 1 || replies[0].Text != text || replies[0].Whole != whole {
				t.Fatalf("%s, %s: %+v", step, name, replies)
			}
			if got, ended := c.MoreOfReply(replies[0].ID, len("I found it.")); got != more || more != "" && ended != whole {
				t.Fatalf("%s, %s: more %q, ended %v", step, name, got, ended)
			}
			if c.TextComplete(replies[0].ID) {
				t.Fatalf("%s, %s: a message that can grow is complete", step, name)
			}
		}
	}
	source.EnsureAssistant()
	source.AppendToken("I found it.")
	check("text arrives", false, "I found it.", "")
	source.EndText()
	check("the text ended", true, "I found it.", "")
	source.EnsureAssistant()
	source.AppendToken(" I fix it now")
	check("the model goes on", false, "I found it. I fix it now", " I fix it now")
	source.AppendToken(".")
	source.EndText()
	check("it ended again", true, "I found it. I fix it now.", " I fix it now.")
}
