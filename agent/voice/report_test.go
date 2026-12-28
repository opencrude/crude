package voice

import (
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"crude/types/voicelink"
)

// spokenTo lists the texts that the service was asked to say, in order.
func spokenTo(s *talkTrace) (texts []string) {
	for _, m := range s.sent() {
		if m["channel"] != channelSpeak {
			continue
		}
		for _, part := range m["content"].([]any) {
			texts = append(texts, part.(map[string]any)["text"].(string))
		}
	}
	return texts
}

// What the agent says while it works answers an earlier question. A new
// request of the person must not drop it, and the result comes after it.
func TestMessagesOfRunningWorkAreSpokenOnceInOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := startTrace(t, TranscriptionOptions{})
		defer s.stop()
		s.request("a", "Why does it fail?")
		advance(time.Second)
		first := s.accepted()
		s.command(voicelink.Up{Interim: "I found the cause."})
		s.command(voicelink.Up{Interim: "It is the cache."})
		advance(time.Second)
		s.event(Event{Kind: EventReplyDone})
		s.request("b", "Fix it.")
		s.command(voicelink.Up{Interim: "I changed the cache."})
		advance(time.Second)
		second := s.accepted()
		if first == "" || second == "" || first == second {
			t.Fatalf("hand-offs %q, %q", first, second)
		}
		s.command(voicelink.Up{CallID: second, Output: "All tests pass."})
		advance(8 * time.Second)
		s.event(Event{Kind: EventReplyDone})
		advance(8 * time.Second)
		all := strings.Join(spokenTo(s), "\n")
		at := -1
		for _, words := range []string{"I found the cause.", "It is the cache.", "I changed the cache.", "All tests pass."} {
			next := strings.Index(all, words)
			if strings.Count(all, words) != 1 || next < at {
				t.Errorf("%q is not in its place once: %q", words, all)
			}
			at = next
		}
	})
}

// An empty result means that everything was said: no sound and no problem.
func TestEmptyResultClosesTheRequestSilently(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := startTrace(t, TranscriptionOptions{})
		defer s.stop()
		s.request("a", "Check it.")
		advance(time.Second)
		s.command(voicelink.Up{CallID: s.accepted()})
		advance(30 * time.Second)
		if slices.ContainsFunc(s.notices, func(n string) bool { return n != "" }) {
			t.Errorf("false problem: %q", s.notices)
		}
	})
}
