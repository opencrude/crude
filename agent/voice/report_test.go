package voice

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"crude/agent/prompt"
	"crude/internal/audio"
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
		speaks := func() {
			advance(time.Second)
			s.event(Event{Kind: EventAudio, Audio: sine(480)})
			s.event(Event{Kind: EventReplyDone})
		}
		s.request("a", "Why does it fail?")
		advance(time.Second)
		first := s.accepted()
		s.command(voicelink.Up{Interim: "I found the cause."})
		s.command(voicelink.Up{Interim: "It is the cache."})
		speaks()
		speaks()
		s.request("b", "Fix it.")
		s.command(voicelink.Up{Interim: "I changed the cache."})
		advance(time.Second)
		second := s.accepted()
		speaks()
		if first == "" || second == "" || first == second {
			t.Fatalf("hand-offs %q, %q", first, second)
		}
		s.command(voicelink.Up{CallID: second, Output: "All tests pass."})
		speaks()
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

// "I do the first one last" is wrong after "no, first", and nobody wants to hear
// it then. In a real call it came after a stop. What the agent did stays true.
func TestRemarkIsNotSaidAfterNewerWords(t *testing.T) {
	for name, speaksOn := range map[string]bool{"they wait": false, "they speak on": true} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := startTrace(t, TranscriptionOptions{})
				defer s.stop()
				s.request("a", "Do the drag last.")
				advance(time.Second)
				_ = s.accepted()
				if speaksOn {
					s.event(Event{Kind: EventHeard, Text: "Hm"})
				}
				s.command(voicelink.Up{Interim: "I found the cause."})
				s.command(voicelink.Up{Interim: "I do the drag last.", Passing: true})
				if speaksOn {
					s.event(Event{Kind: EventHeard, Text: ", no. First."})
					s.request("b", "Hm, no. First.")
				}
				advance(20 * time.Second)
				all := strings.Join(spokenTo(s), "\n")
				if !strings.Contains(all, "I found the cause.") || strings.Contains(all, "I do the drag last.") == speaksOn {
					t.Errorf("the voice says %q", all)
				}
			})
		})
	}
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

// A live model acts on speakable text. When Crude closed a hand-off with it,
// the model made the same hand-off again, every two seconds. A close is only a
// note, so one question stays one hand-off.
func TestClosedCallDoesNotStartTheNext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := startTrace(t, TranscriptionOptions{})
		defer s.stop()
		repeats := 0
		send := s.r.send
		s.r.send = func(ctx context.Context, m map[string]any) error {
			if m["channel"] == channelSpeak && m["delegation_item_id"] != nil && repeats < 20 {
				repeats++
				id := "again-" + strconv.Itoa(repeats)
				go s.r.emit(Event{Kind: EventCall, Name: prompt.VoiceDelegateTool, CallID: id})
			}
			return send(ctx, m)
		}
		s.request("a", "Why does it fail?")
		advance(time.Second)
		s.accepted()
		s.request("b", "Is it the cache?")
		advance(time.Second)
		s.accepted()
		s.delegate("twice")
		advance(10 * time.Second)
		s.expect("Why does it fail?", "Is it the cache?")
		if repeats != 0 {
			t.Fatalf("a closed hand-off came back %d times", repeats)
		}
		closed := map[any]bool{}
		for _, m := range s.sent() {
			closed[m["delegation_item_id"]] = true
		}
		if !closed["work-a"] || !closed["twice"] || closed["work-b"] {
			t.Fatalf("closed hand-offs: %v", closed)
		}
	})
}

// Other realtime services speak only after response.create. A close must not
// ask for a reply.
func TestClosedCallAsksForNoReply(t *testing.T) {
	var sent []string
	r := &realtime{send: func(_ context.Context, m map[string]any) error { sent = append(sent, m["type"].(string)); return nil }}
	if err := r.Settle("one", prompt.VoiceSuperseded); err != nil || !slices.Equal(sent, []string{"conversation.item.create"}) {
		t.Fatalf("sent %q, %v", sent, err)
	}
}

// The person speaks while the last step of the work ends. Its result uses the
// return address of the new request. The reply to that request must still be
// heard, and a reply to an older one must not.
func TestReplyAfterTheResultOfEarlierWorkIsSpoken(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := startTrace(t, TranscriptionOptions{})
		defer s.stop()
		say := func(id, words string) {
			s.command(voicelink.Up{CallID: id, Output: words})
			advance(time.Second)
			s.event(Event{Kind: EventSaid, Text: words, Final: true})
			s.event(Event{Kind: EventAudio, Audio: sine(480)})
			s.event(Event{Kind: EventReplyDone})
			advance(time.Second)
		}
		s.request("a", "Fix the cache.")
		advance(time.Second)
		first := s.accepted()
		s.request("b", "And the title?")
		advance(time.Second)
		second := s.accepted()
		say(second, "The cache is fixed.")
		say(second, "The title is fine.")
		say(first, "An old reply.")
		all := strings.Join(spokenTo(s), "\n")
		if !strings.Contains(all, "The cache is fixed.") || !strings.Contains(all, "The title is fine.") || strings.Contains(all, "An old reply.") {
			t.Fatalf("spoken: %q", all)
		}
	})
}

// The result waits for a free moment, and just then the person asks for more.
// They still hear the result, and before the answer to the new request.
func TestNewRequestDoesNotLoseTheResultThatWaits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := startTrace(t, TranscriptionOptions{})
		defer s.stop()
		s.request("a", "Fix the cache.")
		advance(time.Second)
		first := s.accepted()
		s.event(Event{Kind: EventHeard, ItemID: "b", Text: "And the"})
		s.command(voicelink.Up{CallID: first, Output: "The cache is fixed."})
		s.request("b", "And the title?")
		advance(time.Second)
		second := s.accepted()
		if second == "" || second == first {
			t.Fatalf("hand-offs %q, %q", first, second)
		}
		advance(3 * time.Second)
		s.event(Event{Kind: EventAudio, Audio: sine(480)})
		s.event(Event{Kind: EventReplyDone})
		s.command(voicelink.Up{CallID: second, Output: "The title is fine."})
		advance(3 * time.Second)
		all := strings.Join(spokenTo(s), "\n")
		if strings.Count(all, "The cache is fixed.") != 1 || strings.Count(all, "The title is fine.") != 1 || strings.Index(all, "The cache") > strings.Index(all, "The title") {
			t.Errorf("spoken: %q", all)
		}
	})
}

// The voice begins, the person goes on, and the voice says something else. The
// service then sends one caption with both parts. The chat keeps each once.
func TestInterruptedWordsAreNotSavedAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var saved []string
		s := startTrace(t, TranscriptionOptions{Record: func(_ context.Context, lines []voicelink.Line, _ string) error {
			for _, line := range lines {
				saved = append(saved, strings.TrimSpace(line.Text))
			}
			return nil
		}})
		defer s.stop()
		s.partial("", "Give me the short version")
		s.event(Event{Kind: EventSaid, Text: "I\u2019m"})
		s.event(Event{Kind: EventAudio, Audio: sine(480)})
		s.partial("", ". What works again?")
		s.delegate("work")
		s.event(Event{Kind: EventSaid, Text: "Let me"})
		s.final("", "Give me the short version. What works again?")
		s.event(Event{Kind: EventAudio, Audio: sine(480)})
		s.event(Event{Kind: EventSaid, Text: " check."})
		s.event(Event{Kind: EventSaid, Text: "I\u2019mLet me check.", Final: true, Replace: true})
		s.event(Event{Kind: EventReplyDone})
		advance(time.Second)
		s.accepted()
		advance(time.Second)
		all := strings.Join(saved, "|")
		if strings.Count(all, "I\u2019m") != 1 || strings.Count(all, "Let me check.") != 1 {
			t.Fatalf("saved %q", saved)
		}
	})
}

// The person silences the voice while a result waits for a quiet moment. An
// interruption by the person's own words is no such order.
func TestHushDropsWhatStillWaits(t *testing.T) {
	const one, two = "The build passed.", "The next check failed."
	for name, c := range map[string]struct {
		last []voicelink.Up
		said string
	}{
		"hush":                {[]voicelink.Up{{Cancel: true, Hush: true}}, ""},
		"hush, then new work": {[]voicelink.Up{{Cancel: true, Hush: true}, {Interim: two}}, two},
		"barge-in":            {[]voicelink.Up{{Cancel: true}}, one},
		"a second message":    {[]voicelink.Up{{Interim: two}}, one + "\n\n" + two},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := startTrace(t, TranscriptionOptions{})
				defer s.stop()
				s.request("task", "Run the build.")
				advance(time.Second)
				id := s.accepted()
				s.command(voicelink.Up{Audio: audio.Bytes(make([]int16, audio.LinkRate/2))})
				for range 10 {
					s.command(voicelink.Up{Audio: audio.Bytes(sine(480))})
					advance(audio.FrameDuration)
				}
				s.command(voicelink.Up{Interim: one})
				s.command(voicelink.Up{CallID: id})
				for _, m := range c.last {
					s.command(m)
				}
				advance(2 * time.Second)
				told := strings.Join(spokenTo(s), " ")
				if c.said == "" && told != "" || !strings.Contains(told, c.said) || strings.Count(told, one) > 1 {
					t.Fatalf("the voice was told %q, want %q", told, c.said)
				}
			})
		})
	}
}

// A live service can send a caption without words, or keep the last words of
// the person open until it speaks itself. Neither may hold back the result.
func TestOpenCaptionDoesNotHoldBackTheResult(t *testing.T) {
	for name, caption := range map[string]string{"no words": " ", "words without an end": " Okay, thanks."} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := startTrace(t, TranscriptionOptions{})
				defer s.stop()
				s.request("", "Read the color file.")
				advance(time.Second)
				id := s.accepted()
				s.event(Event{Kind: EventSaid, Text: "Let me look."})
				s.event(Event{Kind: EventAudio, Audio: sine(480)})
				s.event(Event{Kind: EventReplyDone})
				s.partial("", caption)
				advance(5 * time.Second)
				s.command(voicelink.Up{CallID: id, Output: "Marigold."})
				advance(3 * time.Second)
				if told := strings.Join(spokenTo(s), " "); strings.Count(told, "Marigold.") != 1 {
					t.Fatalf("the voice was told %q", told)
				}
				// The service ends the words of the person when it speaks.
				if name != "no words" {
					s.final("", strings.TrimSpace(caption))
				}
				s.event(Event{Kind: EventSaid, Text: "Marigold."})
				s.event(Event{Kind: EventAudio, Audio: sine(480)})
				s.event(Event{Kind: EventReplyDone})
				advance(10 * time.Second)
				if told := strings.Join(spokenTo(s), " "); strings.Count(told, "Marigold.") != 1 || s.spoken[len(s.spoken)-1] != "Marigold." {
					t.Fatalf("told %q, played %q", told, s.spoken)
				}
				s.expect("Read the color file.")
			})
		})
	}
}

// The live model can start to speak by itself. Nobody hears that, and its end
// is not the end of the report that comes meanwhile.
func TestReportOutlivesAReplyNobodyAskedFor(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := startTrace(t, TranscriptionOptions{})
		defer s.stop()
		s.request("", "Fix it.")
		advance(time.Second)
		s.accepted()
		s.event(Event{Kind: EventSaid, Text: "On it."})
		s.event(Event{Kind: EventReplyDone})
		advance(10 * time.Second)
		s.delegate("alone")
		s.event(Event{Kind: EventSaid, Text: "I am"})
		s.event(Event{Kind: EventAudio, Audio: sine(480)})
		advance(time.Second)
		s.command(voicelink.Up{Interim: "The button works."})
		advance(500 * time.Millisecond)
		s.event(Event{Kind: EventSaid, Text: " wrapping it up."})
		s.event(Event{Kind: EventSaid, Text: "I am wrapping it up.", Final: true, Replace: true})
		if told := spokenTo(s); len(told) != 0 {
			t.Fatalf("the report did not wait for the end: %q", told)
		}
		s.event(Event{Kind: EventReplyDone})
		if told := strings.Join(spokenTo(s), " "); strings.Count(told, "The button works.") != 1 {
			t.Fatalf("the voice was told %q", told)
		}
		advance(time.Second)
		s.event(Event{Kind: EventSaid, Text: "The button works."})
		s.event(Event{Kind: EventAudio, Audio: sine(480)})
		s.event(Event{Kind: EventReplyDone})
		advance(10 * time.Second)
		if !slices.Equal(s.spoken, []string{"On it.", "The button works."}) {
			t.Errorf("the person heard %q", s.spoken)
		}
		s.expect("Fix it.")
	})
}

// The service can ignore a report. Crude asks once more, and then says where
// the words are.
func TestReportIsAskedForOnceMore(t *testing.T) {
	for name, plays := range map[string]bool{"then it speaks": true, "silent again": false} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := startTrace(t, TranscriptionOptions{})
				defer s.stop()
				s.request("", "Read the color file.")
				advance(time.Second)
				s.command(voicelink.Up{CallID: s.accepted(), Output: "Marigold."})
				advance(liveStart + time.Second)
				if plays {
					s.event(Event{Kind: EventSaid, Text: "Marigold."})
					s.event(Event{Kind: EventAudio, Audio: sine(480)})
					s.event(Event{Kind: EventReplyDone})
				}
				advance(4 * liveStart)
				if told := strings.Join(spokenTo(s), " "); strings.Count(told, "Marigold.") != 2 {
					t.Errorf("the voice was told %q", told)
				}
				if plays == slices.ContainsFunc(s.notices, func(n string) bool { return strings.Contains(n, "Read it in chat") }) {
					t.Errorf("notices %q", s.notices)
				}
			})
		})
	}
}

// A live service ended its turn between two words of a report and said the
// rest in a new one. The person hears all of it, and the chat has the report
// already.
func TestReportThatTheServiceSplitsIsHeardWhole(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var saved []string
		s := startTrace(t, TranscriptionOptions{Record: func(_ context.Context, lines []voicelink.Line, _ string) error {
			for _, line := range lines {
				saved = append(saved, strings.TrimSpace(line.Text))
			}
			return nil
		}})
		defer s.stop()
		s.request("", "Why?")
		advance(time.Second)
		s.accepted()
		s.command(voicelink.Up{Interim: "It takes more than one byte."})
		advance(time.Second)
		s.event(Event{Kind: EventSaid, Text: "It takes more than"})
		s.event(Event{Kind: EventAudio, Audio: sine(480)})
		s.event(Event{Kind: EventSaid, Text: "It takes more than", Final: true, Replace: true})
		s.event(Event{Kind: EventReplyDone})
		s.command(voicelink.Up{Interim: "I fix it now."})
		advance(200 * time.Millisecond)
		s.event(Event{Kind: EventAudio, Audio: sine(480)}) // before its caption
		s.event(Event{Kind: EventSaid, Text: " one"})
		s.final("", "")
		s.event(Event{Kind: EventSaid, Text: " byte."})
		s.event(Event{Kind: EventAudio, Audio: sine(480)})
		if told := strings.Join(spokenTo(s), " "); strings.Contains(told, "I fix it now.") {
			t.Fatal("the next report cut the sentence")
		}
		s.event(Event{Kind: EventSaid, Text: "one byte.", Final: true, Replace: true})
		s.event(Event{Kind: EventReplyDone})
		advance(time.Second)
		if s.frames != 3 || !strings.Contains(strings.Join(s.spoken, "|"), " one| byte.") {
			t.Errorf("the person heard %d of 3 sounds and %q", s.frames, s.spoken)
		}
		if told := strings.Join(spokenTo(s), " "); strings.Count(told, "I fix it now.") != 1 {
			t.Errorf("the voice was told %q", told)
		}
		if strings.Contains(strings.Join(saved, "|"), "byte") {
			t.Errorf("the chat got a piece of the report: %q", saved)
		}
	})
}

// The person asks about the open approval, and a small model answers. No other
// row of the chat has that answer.
func TestRemarkIsInTheChat(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var stored []string
		s := startTrace(t, TranscriptionOptions{Record: func(_ context.Context, lines []voicelink.Line, _ string) error {
			for _, line := range lines {
				stored = append(stored, line.Text)
			}
			return nil
		}})
		defer s.stop()
		s.command(voicelink.Up{Text: "Hello."}) // holds the floor
		s.command(voicelink.Up{Interim: "All tests passed."})
		s.command(voicelink.Up{Interim: "It says: fix the title.", Passing: true})
		for _, words := range []string{"Hello.", "It says: fix the title.", "All tests passed."} {
			advance(3 * time.Second)
			s.output(words)
			s.event(Event{Kind: EventReplyDone})
		}
		advance(3 * time.Second)
		if want := []string{"Hello.", "It says: fix the title."}; !slices.Equal(stored, want) {
			t.Errorf("the chat got %q, want %q", stored, want)
		}
		if told := spokenTo(s); len(told) != 3 || !strings.Contains(told[1], "fix the title") {
			t.Errorf("the voice got %q", told)
		}
	})
}
