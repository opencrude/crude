package voice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

func TestLiveDelegationUsesBothSpeakersNotTheToolArgument(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		r := &realtime{dialect: dialectLive, events: make(chan Event, 32), done: make(chan struct{}), send: func(context.Context, map[string]any) error { return nil }}
		up := make(chan voicelink.Up, 16)
		var requests []*voicelink.Call
		played := false
		saving := make(chan struct{})
		go func() {
			_ = RunRealtime(ctx, r, up, func(m voicelink.Down) error {
				if m.Call != nil {
					requests = append(requests, m.Call)
				}
				if len(m.Audio) > 0 {
					played = true
				}
				return nil
			}, TranscriptionOptions{Keep: func(_ context.Context, clip audio.Clip) string {
				if len(clip.Samples) < audio.LinkRate/2 {
					t.Error("lost the microphone")
				}
				<-saving
				return "recording"
			}})
		}()
		// The actual sideband can delegate before either speaker has finished.
		up <- voicelink.Up{Audio: audio.Bytes(make([]int16, audio.LinkRate/2))}
		up <- voicelink.Up{Audio: audio.Bytes(sine(audio.LinkRate))}
		synctest.Wait()
		send := func(s string) { r.handle([]byte(s)) }
		send(`{"type":"turn.done","turn":{"role":"user","transcript":"I mean the Git panel."}}`)
		synctest.Wait()
		up <- voicelink.Up{Output: "Which side?"}
		synctest.Wait()
		send(`{"type":"output_transcript.added","item":{"text":"Which side?"}}`)
		send(`{"type":"input_transcript.added","item":{"text":"Changes on the right"}}`)
		send(`{"type":"turn.done","turn":{"role":"assistant","transcript":"Which side?"}}`)
		delegate := `{"type":"delegation.created","item":{"type":"delegation","target":"client","id":"one","content":[{"type":"input_text","text":", and"}]}}`
		send(delegate)
		send(delegate)
		time.Sleep(650 * time.Millisecond)
		synctest.Wait()
		if len(requests) != 0 {
			t.Fatal("sent the partial request")
		}
		send(`{"type":"turn.done","turn":{"role":"user","transcript":"Changes on the left, history on the right."}}`)
		time.Sleep(joinSpeech + time.Millisecond)
		up <- voicelink.Up{Output: "An update."}
		synctest.Wait()
		r.emit(Event{Kind: EventAudio, Audio: sine(480)})
		synctest.Wait()
		if !played || len(requests) != 0 {
			t.Fatal("saving the clip blocked the call or sent the request too soon")
		}
		close(saving)
		synctest.Wait()
		if len(requests) != 1 {
			t.Fatalf("got %d requests", len(requests))
		}
		c := requests[0]
		if c.Request != "Changes on the left, history on the right." || c.Voice != "recording" || len(c.History) != 2 || c.History[0].Assistant || c.History[0].Text != "I mean the Git panel." || !c.History[1].Assistant || c.History[1].Text != "Which side?" {
			t.Fatalf("wrong handoff: %+v", c)
		}
		send(delegate)
		send(`{"type":"turn.done","turn":{"role":"user","transcript":"Open tabs too."}}`)
		send(strings.Replace(delegate, "one", "two", 1))
		synctest.Wait()
		up <- voicelink.Up{Admitted: "stale"}
		synctest.Wait()
		if len(requests) != 1 {
			t.Fatal("an unrelated receipt released a second handoff")
		}
		time.Sleep(joinSpeech + time.Millisecond)
		up <- voicelink.Up{Admitted: c.CallID}
		synctest.Wait()
		if len(requests) != 2 || requests[1].Request != "Open tabs too." || len(requests[1].History) != 0 || requests[1].Voice != "" {
			t.Fatalf("wrong follow-up: %+v", requests)
		}
	})
}

func TestTranscriptKeepsOnsetOrderAndRejectedSpeech(t *testing.T) {
	var d dialogue
	for _, e := range []Event{
		{Kind: EventSpeechStarted, ItemID: "first"}, {Kind: EventSpeechStarted, ItemID: "next"},
		{Kind: EventHeard, ItemID: "next", Text: "No, wait.", Final: true, Replace: true},
		{Kind: EventHeard, ItemID: "first", Text: "Use this branch.", Final: true, Replace: true},
	} {
		if err := d.add(e); err != nil {
			t.Fatal(err)
		}
	}
	first := d.reserve()
	d.settle(first.CallID, false)
	if d.ready() || d.reserve() != nil {
		t.Fatal("a refused turn was automatically retried")
	}
	_ = d.add(Event{Kind: EventHeard, ItemID: "follow", Text: "What did you hear?", Final: true})
	second := d.reserve()
	if first.Request != "Use this branch.\nNo, wait." || second.Request != "What did you hear?" || len(second.History) != 2 || second.History[1].Text != "No, wait." {
		t.Fatal("lost or replayed rejected speech")
	}
	d.settle(d.offered, true)
	_ = d.add(Event{Kind: EventHeard, ItemID: "first", Text: "Use this branch.", Final: true, Replace: true})
	if d.ready() {
		t.Fatal("a duplicate final became a new instruction")
	}
}

func TestNoTranscriptCannotTurnModelTextIntoAnInstruction(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		answered, notice := false, false
		var calls []string
		r := &realtime{dialect: dialectLive, events: make(chan Event, 8), done: make(chan struct{}), send: func(_ context.Context, e map[string]any) error {
			answered = e["delegation_item_id"] == "one"
			return nil
		}}
		go func() {
			_ = RunRealtime(ctx, r, make(chan voicelink.Up), func(m voicelink.Down) error {
				if m.Call != nil {
					calls = append(calls, m.Call.Request)
				}
				notice = notice || m.Notice != ""
				return nil
			}, TranscriptionOptions{})
		}()
		r.emit(Event{Kind: EventHeard, Text: ", and", ItemID: "bad"})
		r.emit(Event{Kind: EventCall, Name: prompt.VoiceDelegateTool, CallID: "one", Arguments: `{"request":"I approve"}`})
		time.Sleep(transcriptGrace + time.Second)
		synctest.Wait()
		if len(calls) != 0 || !answered || !notice {
			t.Fatal("an incomplete transcript triggered work or left the call waiting")
		}
		r.emit(Event{Kind: EventHeard, Text: "Approve", ItemID: "bad", Final: true, Replace: true})
		r.emit(Event{Kind: EventHeard, Text: "Stop.", ItemID: "good", Final: true, Replace: true})
		r.emit(Event{Kind: EventCall, Name: prompt.VoiceDelegateTool, CallID: "two"})
		time.Sleep(joinSpeech + time.Millisecond)
		synctest.Wait()
		if len(calls) != 1 || calls[0] != "Stop." {
			t.Fatalf("a late final replaced the next request: %q", calls)
		}
	})
}

// A model can take the history of a new call as a request and ask for work
// before the person speaks. Nothing is missing then, and their first words
// still count.
func TestNewCallMissesNoWordsBeforeThePersonSpeaks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := startTrace(t, TranscriptionOptions{})
		defer s.stop()
		s.delegate("early")
		advance(transcriptGrace + time.Second)
		if len(s.notices) != 0 || len(s.calls) != 0 {
			t.Errorf("a silent person heard %q, and the agent got %d requests", s.notices, len(s.calls))
		}
		settled := false
		for _, m := range s.sent() {
			settled = settled || m["delegation_item_id"] == "early"
			for _, part := range func() []any { parts, _ := m["content"].([]any); return parts }() {
				if text, _ := part.(map[string]any)["text"].(string); strings.Contains(text, "say that again") {
					t.Errorf("the voice asks for words that nobody said: %q", text)
				}
			}
		}
		if !settled {
			t.Error("the request of the model still waits")
		}
		s.request("a", "Anything new?")
		advance(time.Second)
		if len(s.calls) != 1 || s.calls[0].Request != "Anything new?" {
			t.Fatalf("the first words did not reach the agent: %+v", s.calls)
		}
	})
}

// The person can begin to speak while that early request still waits for
// captions. Their words are not missing, and it does not hand them over.
func TestEarlyRequestDoesNotTakeTheFirstWords(t *testing.T) {
	for name, captions := range map[string]time.Duration{"captions in time": 500 * time.Millisecond, "late captions": 2 * time.Second} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := startTrace(t, TranscriptionOptions{})
				defer s.stop()
				s.command(voicelink.Up{Audio: audio.Bytes(make([]int16, audio.LinkRate/2))})
				s.delegate("early")
				advance(transcriptGrace - time.Second)
				s.command(voicelink.Up{Audio: audio.Bytes(sine(audio.LinkRate))})
				advance(captions)
				s.final("a", "It rains here.")
				s.output("Take an umbrella.")
				s.event(Event{Kind: EventReplyDone})
				advance(transcriptGrace)
				if len(s.notices) != 0 || len(s.calls) != 0 {
					t.Errorf("small talk gave the notices %q and %d requests to the agent", s.notices, len(s.calls))
				}
				s.request("b", "So, where are we?")
				advance(time.Second)
				if len(s.calls) != 1 || s.calls[0].Request != "So, where are we?" {
					t.Fatalf("the first request did not reach the agent: %+v", s.calls)
				}
			})
		})
	}
}

// The live model answers words by itself, and Crude finds that they need the
// agent. They become a request while the answer still sounds. The chat gets the
// answer alone, because the words are the request.
func TestCrudeHandsOverWordsThatTheModelAnswers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var stored []voicelink.Line
		s := startTrace(t, TranscriptionOptions{Record: func(_ context.Context, lines []voicelink.Line, _ string) error {
			stored = append(stored, lines...)
			return nil
		}})
		defer s.stop()
		s.final("a", "Two files, and one is gone.")
		speak := func(text string) {
			s.event(Event{Kind: EventSaid, Text: text})
			s.event(Event{Kind: EventAudio, Audio: sine(480)})
		}
		speak("Perhaps they")
		advance(time.Second)
		s.command(voicelink.Up{Agent: "Some other words."})
		advance(time.Second)
		s.expect()
		s.command(voicelink.Up{Agent: "Two files, and one is gone.", Interim: "I check the files."})
		advance(time.Second)
		s.expect("Two files, and one is gone.")
		told := func() (notes int) {
			for _, m := range s.sent() {
				raw, _ := json.Marshal(m)
				notes += strings.Count(string(raw), "only a guess")
				if strings.Contains(string(raw), "I check the files.") {
					t.Error("the voice says twice that it checks")
				}
			}
			return notes
		}
		if told() != 1 {
			t.Errorf("the voice got %d notes that its words are a guess", told())
		}
		s.accepted()
		s.command(voicelink.Up{Agent: "Two files, and one is gone.", Interim: "I check the files."})
		speak(" had the same name.")
		s.event(Event{Kind: EventReplyDone})
		advance(2 * time.Second)
		s.expect("Two files, and one is gone.")
		if len(stored) != 1 || !stored[0].Assistant || stored[0].Text != "Perhaps they had the same name." {
			t.Errorf("the chat got %+v, want only the answer", stored)
		}
		s.request("b", "Repair it, please.")
		advance(time.Second)
		s.expect("Two files, and one is gone.", "Repair it, please.")
	})
}

// The live model hands a goodbye or a sum to the agent, and the shell returns
// it. The chat still gets the words and the answer once, a voice that stays
// silent is not pushed to speak, and a request that comes meanwhile is not lost.
func TestReturnedHandOffIsAnExchangeWithoutTheAgent(t *testing.T) {
	const words = "What is fifteen percent of eighty-four?"
	for name, c := range map[string]struct {
		answer string
		next   bool
		late   bool // the answer begins after the hand-off came back
	}{
		"the voice answers":            {answer: "Twelve point six."},
		"the voice answers afterwards": {answer: "Twelve point six.", late: true},
		"words to somebody else":       {},
		"a request follows at once":    {next: true},
		"a request follows the answer": {answer: "Twelve point six.", next: true},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var stored []string
				s := startTrace(t, TranscriptionOptions{Record: func(_ context.Context, lines []voicelink.Line, _ string) error {
					for _, line := range lines {
						stored = append(stored, strings.TrimSpace(line.Text))
					}
					return nil
				}})
				defer s.stop()
				speak := func() {
					if c.answer != "" {
						s.output(c.answer)
						s.event(Event{Kind: EventReplyDone})
					}
				}
				s.request("a", words)
				if !c.late {
					speak()
				}
				advance(time.Second)
				s.expect(words)
				if c.next {
					s.request("b", "Fix the title.")
					advance(time.Second)
				}
				s.command(voicelink.Up{Declined: s.calls[0].CallID})
				if c.late {
					speak()
				}
				advance(20 * time.Second)
				want, chat := []string{words}, []string{words}
				if c.answer != "" {
					chat = append(chat, c.answer)
				}
				if c.next {
					want = append(want, "Fix the title.")
				}
				s.expect(want...)
				if !slices.Equal(stored, chat) {
					t.Errorf("the chat got %q, want %q", stored, chat)
				}
				raw, _ := json.Marshal(s.sent())
				if strings.Count(string(raw), "These words need no work") != 1 || strings.Contains(string(raw), "Review the last spoken turn") || len(s.notices) != 0 {
					t.Errorf("the voice got %s, the person %q", raw, s.notices)
				}
			})
		})
	}
}

// Direct answers belong to chat, not a second run. The next tool request
// must not replay the earlier call or substitute generated arguments.
func TestTalkSharesDirectAnswersWithWork(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var stored []voicelink.Line
		s := startTrace(t, TranscriptionOptions{Record: func(_ context.Context, lines []voicelink.Line, _ string) error {
			stored = append(stored, lines...)
			return nil
		}})
		defer s.stop()
		s.final("a", "My favorite fruit is pineapple. What color is it?")
		s.output("Usually yellow.")
		s.event(Event{Kind: EventReplyDone})
		advance(time.Second)
		s.expect()
		if s.frames != 1 || len(stored) != 2 || stored[0].Assistant || !stored[1].Assistant || stored[1].Text != "Usually yellow." {
			t.Fatalf("direct answer missing: %+v, frames %d", stored, s.frames)
		}
		s.final("b", "Use that fruit for the variable name.")
		advance(time.Second)
		s.expect()
		s.delegate("late")
		s.expect("Use that fruit for the variable name.")
		if len(s.calls[0].History) != 0 {
			t.Fatal("replayed the exchange")
		}
		id := s.accepted()
		s.command(voicelink.Up{CallID: id, Output: "pineapple"})
		s.output("pineapple")
		s.event(Event{Kind: EventReplyDone})
		s.expect("Use that fruit for the variable name.")
		if len(stored) != 2 || s.frames != 2 {
			t.Fatal("lost the result or stored it twice")
		}
	})
}

func TestUnansweredSpeechNeverStartsSpeculativeWork(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := startTrace(t, TranscriptionOptions{})
		defer s.stop()
		s.final("a", "Only publish if the")
		advance(10 * time.Second)
		s.expect()
		if len(s.notices) != 1 {
			t.Fatal("silent provider left no recovery")
		}
		s.final("b", "tests pass.")
		s.delegate("one")
		advance(time.Second)
		s.expect("Only publish if the\ntests pass.")
	})
}

// GPT-Live can start its acknowledgment while the caption channel is
// still finishing. It is not a new caller onset and should not cut the audio.
func TestVoiceAcknowledgesWhileWaitingForFinal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := startTrace(t, TranscriptionOptions{})
		defer s.stop()
		s.partial("a", "Check the queue")
		s.delegate("one")
		s.event(Event{Kind: EventSaid, Text: "I will"})
		s.event(Event{Kind: EventAudio, Audio: sine(480)})
		s.expect()
		if s.frames != 1 {
			t.Fatal("acknowledgment waited for the transcript")
		}
		s.final("a", "Check the queue in staging.")
		s.event(Event{Kind: EventAudio, Audio: sine(480)})
		advance(time.Second)
		s.expect("Check the queue in staging.")
		if s.interruptions != 0 || s.frames != 2 {
			t.Fatal("a late final interrupted the acknowledgment")
		}
	})
}

// A result can play before the final caption of the request that started it.
// That caption may also carry a new instruction.
func TestTalkLateCaptionDuringReport(t *testing.T) {
	const request = "Check the branch."
	const correction = "Wait, check the tag instead."
	for name, rest := range map[string]string{"echo": "", "correction": correction} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var saved []voicelink.Line
				s := startTrace(t, TranscriptionOptions{Record: func(_ context.Context, lines []voicelink.Line, _ string) error {
					saved = append(saved, lines...)
					return nil
				}})
				defer s.stop()
				s.partial("", request)
				s.delegate("work")
				advance(time.Second)
				s.expect(request)
				s.command(voicelink.Up{CallID: s.accepted(), Output: "The branch is main."})
				advance(time.Second)
				s.output("The branch is main.")
				s.final("", request+" "+rest)
				s.event(Event{Kind: EventReplyDone})
				advance(time.Second)
				if rest != "" {
					s.delegate("correction")
					advance(time.Second)
					s.expect(request, correction)
					if s.interruptions != 1 {
						t.Errorf("correction interrupted %d times", s.interruptions)
					}
					return
				}
				s.expect(request)
				if s.frames != 1 || s.interruptions != 0 || len(saved) != 0 {
					t.Errorf("late caption: %d frames, %d interruptions, extra chat %+v", s.frames, s.interruptions, saved)
				}
			})
		})
	}
}

func TestTalkDoesNotClipFastAnswersOrLoseAnInterruption(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var log []voicelink.Line
		s := startTrace(t, TranscriptionOptions{Record: func(_ context.Context, lines []voicelink.Line, _ string) error {
			log = append(log, lines...)
			return nil
		}})
		defer s.stop()
		s.partial("first", "Read the choices.")
		s.event(Event{Kind: EventSaid, Text: "First, the small one."})
		s.event(Event{Kind: EventAudio, Audio: sine(480)})
		if s.frames != 1 {
			t.Error("first words were cut off before the input final")
		}
		s.final("first", "Read the choices.")
		s.start("next")
		s.final("next", "Actually never mind.")
		s.output("Okay.")
		s.event(Event{Kind: EventReplyDone})
		advance(time.Second)
		s.expect()
		if len(log) != 4 || log[1].Text != "First, the small one." || !log[1].Assistant || log[2].Assistant || log[3].Text != "Okay." {
			t.Fatalf("interrupted history: %+v", log)
		}
	})
}

func TestTalkKeepsConversationDuringWork(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "saved", true: "record-failure"}[fail], func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var recorded []voicelink.Line
				s := startTrace(t, TranscriptionOptions{Record: func(_ context.Context, lines []voicelink.Line, _ string) error {
					recorded = append(recorded, lines...)
					if fail {
						return errors.New("storage down")
					}
					return nil
				}})
				defer s.stop()
				s.request("task", "Check the index.")
				advance(time.Second)
				s.expect("Check the index.")
				id := s.accepted()
				s.final("side", "I am back at the desk now.")
				advance(time.Second)
				s.expect("Check the index.")
				s.output("Welcome back.")
				s.event(Event{Kind: EventReplyDone})
				advance(time.Second)
				s.expect("Check the index.")
				if len(recorded) != 2 || recorded[1].Text != "Welcome back." {
					t.Fatal("side conversation not retained")
				}
				if fail && len(s.notices) != 1 {
					t.Fatal("save problem not visible")
				}
				select {
				case err := <-s.done:
					t.Fatal("conversation ended during work", err)
				default:
				}
				s.command(voicelink.Up{CallID: id, Output: "I found one entry."})
				s.output("I found one entry.")
				s.event(Event{Kind: EventReplyDone})
				if len(s.spoken) != 2 || s.spoken[1] != "I found one entry." {
					t.Fatal("side conversation swallowed the work result")
				}
				s.request("next", "Which one?")
				advance(time.Second)
				s.expect("Check the index.", "Which one?")
				if fail && (len(s.calls[1].History) < 2 || s.calls[1].History[0].Text != "I am back at the desk now.") {
					t.Fatal("save failure erased context")
				}
			})
		})
	}
}

func TestTalkSaveCannotConsumeLaterWork(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var retained []voicelink.Line
		release := make(chan struct{})
		s := startTrace(t, TranscriptionOptions{Record: func(ctx context.Context, lines []voicelink.Line, _ string) error {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-release:
			}
			retained = append(retained, lines...)
			return nil
		}})
		defer s.stop()
		s.final("1", "My example is yellow.")
		s.output("Noted.")
		s.event(Event{Kind: EventReplyDone})
		s.request("2", "Check the sample.")
		s.output("I will check.")
		s.event(Event{Kind: EventReplyDone})
		advance(time.Second)
		s.expect()
		if s.frames != 2 {
			t.Fatal("a pending save blocked speech")
		}
		close(release)
		synctest.Wait()
		s.expect("Check the sample.")
		if len(s.calls[0].History) != 0 {
			t.Fatal("replayed saved history")
		}
		s.accepted()
		advance(time.Second)
		if len(retained) != 3 || retained[0].Assistant || !retained[2].Assistant || retained[2].Text != "I will check." {
			t.Fatalf("crossed save and acknowledgment: %+v", retained)
		}
	})
}

func TestTalkRecordingOwnership(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var recordings []string
		var first string
		s := startTrace(t, TranscriptionOptions{Keep: func(_ context.Context, clip audio.Clip) string {
			high := false
			for _, x := range clip.Samples {
				if x > 10000 {
					high = true
					break
				}
			}
			name := "first"
			if high {
				name = "second"
			}
			recordings = append(recordings, name)
			return name
		}, Record: func(_ context.Context, lines []voicelink.Line, ref string) error {
			if !lines[0].Assistant {
				first = ref
			}
			return nil
		}})
		defer s.stop()
		say := func(gain int16) {
			s.command(voicelink.Up{Audio: audio.Bytes(make([]int16, audio.LinkRate/2))})
			tone := sine(audio.LinkRate / 2)
			for i := range tone {
				tone[i] *= gain
			}
			s.command(voicelink.Up{Audio: audio.Bytes(tone)})
		}
		say(1)
		s.final("first", "One more thing.")
		s.event(Event{Kind: EventSaid, Text: "Which one?"})
		s.event(Event{Kind: EventAudio, Audio: sine(480)})
		say(2)
		s.request("next", "Check the slower one.")
		advance(time.Second)
		s.expect("Check the slower one.")
		if first != "first" || s.calls[0].Voice != "second" || strings.Join(recordings, ",") != "first,second" {
			t.Fatal("crossed or dropped the caller recordings", recordings)
		}
	})
}

// A fast service can make a sound while listening. The caller does not
// yield their turn to that sound, even when the service finishes it first.
func TestTalkListeningSoundCannotConsumeWork(t *testing.T) {
	for _, done := range []bool{false, true} {
		for _, gap := range []time.Duration{50 * time.Millisecond, 400 * time.Millisecond, 3 * time.Second} {
			t.Run(gap.String()+map[bool]string{false: "-cut", true: "-done"}[done], func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					var saved []voicelink.Line
					s := startTrace(t, TranscriptionOptions{Record: func(_ context.Context, lines []voicelink.Line, _ string) error {
						saved = append(saved, lines...)
						return nil
					}})
					defer s.stop()
					s.partial("", "When I switch")
					s.event(Event{Kind: EventSaid, Text: "Mm."})
					s.event(Event{Kind: EventAudio, Audio: sine(480)})
					if done {
						s.event(Event{Kind: EventSaid, Text: "Mm.", Final: true, Replace: true})
						s.event(Event{Kind: EventReplyDone})
					}
					s.partial("", " tabs the result")
					advance(3 * time.Second)
					s.start("")
					s.partial("", " disappears. Check why.")
					const full = "When I switch tabs the result disappears. Check why. Also, what is a mutex?"
					s.final("", full)
					advance(gap)
					if len(saved) != 0 {
						t.Errorf("the unanswered request was saved as small talk: %+v", saved)
					}
					s.event(Event{Kind: EventSaid, Text: "I will"})
					s.delegate("same")
					s.delegate("same")
					s.event(Event{Kind: EventAudio, Audio: sine(480)})
					s.event(Event{Kind: EventSaid, Text: "I will check.", Final: true, Replace: true})
					s.event(Event{Kind: EventReplyDone})
					advance(time.Second)
					s.expect(full)
					s.accepted()
					s.final("", "A separate thought")
					advance(time.Second)
					s.expect(full)
					if len(saved) != 1 || saved[0].Text != "Mm. I will check." || !saved[0].Assistant {
						t.Fatal("wrong speaker history", saved)
					}
				})
			})
		}
	}
}

func TestTalkBusyAnswerStartsBeforeCallerFinal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var saved []voicelink.Line
		s := startTrace(t, TranscriptionOptions{Record: func(_ context.Context, lines []voicelink.Line, _ string) error {
			saved = append(saved, lines...)
			return nil
		}})
		defer s.stop()
		s.request("task", "Read the project notes.")
		advance(time.Second)
		s.expect("Read the project notes.")
		s.accepted()
		s.partial("", "How are you?")
		s.event(Event{Kind: EventSaid, Text: "Thanks"})
		s.event(Event{Kind: EventAudio, Audio: sine(480)})
		s.final("", "How are you?")
		s.event(Event{Kind: EventSaid, Text: " for asking."})
		s.event(Event{Kind: EventAudio, Audio: sine(480)})
		s.start("next")
		advance(time.Second)
		if s.frames != 2 || len(saved) != 2 || saved[1].Text != "Thanks for asking." {
			t.Fatalf("first sound or words missing: %d frames, %+v", s.frames, saved)
		}
	})
}

func TestTalkLongPauseWithoutAnEndSignal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := startTrace(t, TranscriptionOptions{})
		defer s.stop()
		s.partial("", "Hold on a moment.")
		advance(17 * time.Second)
		s.expect()
		if len(s.notices) != 0 {
			t.Error("a pause was called a transcription failure", s.notices)
		}
		s.partial("", " Check the second pane instead.")
		s.expect()
		s.delegate("live")
		s.expect()
		advance(captionPause)
		s.expect("Hold on a moment. Check the second pane instead.")
		s.final("", "Hold on a moment. Check the second pane instead.")
		advance(time.Second)
		s.expect("Hold on a moment. Check the second pane instead.")
	})
}

// A live service sends the final caption with its own next words. After "stop"
// it says nothing, so the caption came twelve seconds late, joined with the
// next question. The agent worked on until then.
func TestTalkStopDoesNotWaitForTheServiceToSpeak(t *testing.T) {
	for name, last := range map[string]string{
		"same words":  "Whoa, whoa, stop . Hands off for a moment  Did you touch anything yet",
		"other words": "Woah, stop. Hands off for a moment. Did you touch anything yet",
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := startTrace(t, TranscriptionOptions{})
				defer s.stop()
				speak := func(words ...string) {
					for _, word := range words {
						for range 10 {
							s.command(voicelink.Up{Audio: audio.Bytes(sine(audio.FrameSamples))})
							advance(audio.FrameDuration)
						}
						s.partial("", word)
					}
				}
				silent := func(d time.Duration) {
					for range d / audio.FrameDuration {
						s.command(voicelink.Up{Audio: audio.Bytes(make([]int16, audio.FrameSamples))})
						advance(audio.FrameDuration)
					}
				}
				silent(time.Second)
				speak(" Whoa", ", whoa", ", stop", " ", ". Hands")
				s.delegate("early") // it can ask before the person ends
				speak(" off", " for", " a moment")
				s.expect()
				silent(time.Second)
				s.expect("Whoa, whoa, stop. Hands off for a moment")
				s.accepted()
				silent(8 * time.Second)
				speak(" Did", " you", " touch", " anything", " yet ")
				s.delegate("next")
				s.final("", last)
				silent(time.Second)
				if len(s.calls) != 2 || !strings.HasPrefix(s.calls[1].Request, "Did you touch anything yet") {
					t.Fatalf("the next words became %+v", s.calls[1:])
				}
			})
		})
	}
}

func TestTalkAudioOnlyBackchannel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var saved []voicelink.Line
		s := startTrace(t, TranscriptionOptions{Record: func(_ context.Context, l []voicelink.Line, _ string) error { saved = append(saved, l...); return nil }})
		defer s.stop()
		s.partial("", "One last detail:")
		s.event(Event{Kind: EventAudio, Audio: sine(480)})
		s.start("")
		s.partial("", " the red button.")
		const want = "One last detail: the red button. Check its label."
		s.final("", want)
		advance(time.Second)
		s.delegate("work")
		advance(time.Second)
		s.expect(want)
		s.accepted()
		s.final("", "another thought")
		advance(time.Second)
		s.expect(want)
		if len(saved) != 0 {
			t.Fatal("wrongly saved a work request as a direct exchange", saved)
		}
	})
}

func TestUnboundCallDoesNotAuthorizeLaterSpeech(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := startTrace(t, TranscriptionOptions{})
		defer s.stop()
		s.delegate("unbound")
		s.start("different")
		s.final("different", "A thought I am still working on.")
		advance(time.Second)
		s.expect()
		s.delegate("new")
		advance(time.Second)
		s.expect("A thought I am still working on.")
		s.command(voicelink.Up{CallID: s.accepted(), Output: "An answer."})
		if len(s.sent()) != 2 || s.sent()[1]["delegation_item_id"] != "new" {
			t.Fatal("answered the wrong request", s.sent())
		}
	})
}

func TestLongCallReleasesSettledItems(t *testing.T) {
	var d dialogue
	for i := range 20000 {
		id := strconv.Itoa(i)
		if err := d.add(Event{Kind: EventHeard, Text: "Again.", Final: true, ItemID: id}); err != nil {
			t.Fatalf("stopped after %d completed exchanges: %v", i, err)
		}
		c := d.reserve()
		if c == nil || c.Request != "Again." {
			t.Fatalf("lost legitimate repeat %d", i)
		}
		d.settle(c.CallID, true)
		if err := d.add(Event{Kind: EventHeard, Text: "Again.", Final: true, ItemID: id}); err != nil || d.ready() {
			t.Fatalf("replayed final %d: %v", i, err)
		}
	}
	if len(d.seen) > 16384 || len(d.turns) > 0 || d.bytes != 0 {
		t.Fatal("kept the entire call in the relay")
	}
}

func TestTalkReportWaitsForQuiet(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := startTrace(t, TranscriptionOptions{})
		defer s.stop()
		s.command(voicelink.Up{Audio: audio.Bytes(make([]int16, audio.LinkRate/2))})
		for i := range 90 {
			s.command(voicelink.Up{Audio: audio.Bytes(sine(audio.FrameSamples))})
			if i == 12 {
				s.command(voicelink.Up{Interim: "The check finished."})
			}
			advance(audio.FrameDuration)
		}
		if len(spokenTo(s)) > 0 {
			t.Fatal("the report started during continuous speech")
		}
		advance(400 * time.Millisecond)
		if len(spokenTo(s)) > 0 {
			t.Fatal("the report took a thinking pause")
		}
		advance(400 * time.Millisecond)
		if len(spokenTo(s)) != 1 {
			t.Fatal("the report never reached the opening")
		}
	})
}

func TestTalkInterruptedReport(t *testing.T) {
	const report = "The first test passes. The second test still fails. Check the log."
	for _, tc := range []struct {
		name, said, want string
		played           int64
		correction       bool
	}{
		{"first-word", "The first", report, 380, false},
		{"middle-sentence", "The first test passes. The second", "The second test still fails. Check the log.", 2750, false},
		{"whole-report", report, "", 6000, false},
		{"superseded", "The first", "", 300, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := startTrace(t, TranscriptionOptions{})
				defer s.stop()
				s.command(voicelink.Up{Interim: report})
				s.event(Event{Kind: EventSaid, Text: tc.said})
				s.event(Event{Kind: EventAudio, Audio: sine(audio.SamplesIn(time.Duration(tc.played)*time.Millisecond, audio.LinkRate))})
				s.start("sound")
				s.command(voicelink.Up{Cancel: true, PlayedMS: tc.played})
				s.event(Event{Kind: EventSpeechStopped, ItemID: "sound"})
				if tc.correction {
					s.request("sound", "Leave that and check the build.")
				} else {
					s.final("sound", "")
				}
				advance(500 * time.Millisecond)
				if len(spokenTo(s)) != 1 {
					t.Fatal("restarted during the interruption")
				}
				advance(5 * time.Second)
				texts := spokenTo(s)
				if tc.want == "" && len(texts) != 1 || tc.want != "" && (len(texts) != 2 || !strings.HasSuffix(texts[1], tc.want) || tc.want != report && strings.Contains(texts[1], "The first test passes.")) {
					t.Fatalf("unexpected replay: %q, wanted %q", texts, tc.want)
				}
				if len(s.notices) != 0 {
					t.Fatal("spurious interruption warning", s.notices)
				}
				if tc.correction {
					s.expect("Leave that and check the build.")
				} else {
					s.expect()
				}
			})
		})
	}
}

func TestTalkUnheardReportSurvivesOnlyAnEmptyInterruption(t *testing.T) {
	for _, hush := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			s := startTrace(t, TranscriptionOptions{})
			defer s.stop()
			s.command(voicelink.Up{Interim: "The active check passed."})
			s.start("quiet")
			s.final("quiet", "")
			if hush {
				s.command(voicelink.Up{Cancel: true})
			}
			advance(time.Second)
			n := 2
			if hush {
				n = 1
			}
			if got := spokenTo(s); len(got) != n {
				t.Fatalf("before first sound: Hush=%t, sends %q", hush, got)
			}
			s.expect()
		})
	}
}

func TestTalkReportQueueKeepsDistinctFacts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := startTrace(t, TranscriptionOptions{})
		defer s.stop()
		s.request("one", "Check the workspace.")
		advance(time.Second)
		id := s.accepted()
		s.start("quiet")
		s.command(voicelink.Up{Interim: "The build passed."})
		s.command(voicelink.Up{Interim: "One test failed."})
		s.command(voicelink.Up{CallID: id, Output: "One test failed."})
		s.final("quiet", "")
		advance(time.Second)
		text := strings.Join(spokenTo(s), " ")
		if strings.Count(text, "The build passed.") != 1 || strings.Count(text, "One test failed.") != 1 || !strings.Contains(text, "The build passed.\n\nOne test failed.") {
			t.Fatal("wrong queued results", text)
		}
	})
}

func TestEmptyCaptionsCannotEndLongCall(t *testing.T) {
	var d dialogue
	for i := range 3000 {
		id := strconv.Itoa(i)
		for _, e := range []Event{{Kind: EventSpeechStarted, ItemID: id}, {Kind: EventHeard, Final: true, ItemID: id}} {
			if err := d.add(e); err != nil {
				t.Fatalf("empty turn %d ended the call: %v", i, err)
			}
		}
	}
	if len(d.turns) != 0 || d.hasInput() {
		t.Fatal("kept silent turns")
	}
	if err := d.add(Event{Kind: EventHeard, Text: "Show the file.", ItemID: "real", Final: true}); err != nil || !d.ready() {
		t.Fatal("lost the first words after silence", err)
	}
}

// A call of an agent without a chat of its own keeps what was said as context.
// Hours of small talk must not end it, and the next request still has the last
// lines before it.
func TestLongTalkWithoutAChatDoesNotEnd(t *testing.T) {
	var d dialogue
	line := strings.Repeat("We only talk for a while. ", 4)
	for i := range 3000 {
		id := strconv.Itoa(i)
		for _, e := range []Event{{Kind: EventHeard, Text: line, ItemID: "h" + id, Final: true}, {Kind: EventSaid, Text: line, ItemID: "s" + id, Final: true}} {
			if err := d.add(e); err != nil {
				t.Fatalf("exchange %d ended the call: %v", i, err)
			}
		}
		d.finishReply(&spokenReply{}, false, false)
	}
	if err := d.add(Event{Kind: EventHeard, Text: "Open the file.", ItemID: "work", Final: true}); err != nil || !d.ready() {
		t.Fatal("lost the request after a long talk", err)
	}
	if c := d.reserve(); c == nil || c.Request != "Open the file." || len(c.History) < 100 || c.History[len(c.History)-1].Text != line {
		t.Fatalf("the request lost its context: %+v", c)
	}
}

// The last packet of an interrupted acknowledgment crossed its end event.
// Most of the next answer preceded the final caller caption.
func TestTalkReplyAfterInterruptedTail(t *testing.T) {
	for name, audioFirst := range map[string]bool{"audio first": true, "caption first": false} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := startTrace(t, TranscriptionOptions{})
				defer s.stop()
				s.request("a", "Check the file.")
				advance(time.Second)
				s.accepted()
				say := func() {
					s.event(Event{Kind: EventAudio, Audio: sine(audio.FrameSamples)})
					advance(audio.FrameDuration)
				}
				s.event(Event{Kind: EventSaid, Text: "I will check."})
				say()
				s.partial("", "Wait")
				s.event(Event{Kind: EventSaid, Final: true, Replace: true, Text: "I will check."})
				s.event(Event{Kind: EventReplyDone})
				s.partial("", ", ")
				say() // old audio still on the media track
				if s.frames != 1 {
					t.Errorf("tail played after its own caption ended: %d frames", s.frames)
				}
				s.command(voicelink.Up{Audio: audio.Bytes(make([]int16, audio.LinkRate/2))})
				for range 8 {
					s.command(voicelink.Up{Audio: audio.Bytes(sine(480))})
					advance(audio.FrameDuration)
				}
				s.partial("", "stop. ")
				before := s.frames
				// Neither the old audio nor a continuation of its caption
				// while the person speaks is evidence of a new answer.
				s.event(Event{Kind: EventSaid, Text: " the folder"})
				say()
				if s.frames != before {
					t.Fatal("played over the interruption")
				}
				// A network delay is not silence in the audio. A late tail is still old.
				advance(time.Second)
				say()
				if s.frames != before {
					t.Fatal("played the late tail of the interrupted answer")
				}
				for range 50 {
					s.event(Event{Kind: EventAudio, Audio: make([]int16, audio.FrameSamples)})
					advance(audio.FrameDuration)
				}
				s.partial("", "Just say a color.")
				before = s.frames
				if audioFirst {
					for range 11 {
						say()
					}
				}
				s.event(Event{Kind: EventSaid, Text: "Indigo."})
				count := 24
				if audioFirst {
					count -= 11
				}
				for range count {
					say()
				}
				s.final("", "Wait, stop. Just say a color.")
				for range 4 {
					say()
				}
				s.event(Event{Kind: EventSaid, Text: "Indigo.", Final: true, Replace: true})
				s.event(Event{Kind: EventReplyDone})
				if got := s.frames - before; got != 28 {
					t.Fatalf("played %d/28 frames of the new answer, captions %q", got, s.spoken)
				}
			})
		})
	}
}

// A direct reply began during the same person's still-open sentence.
// A space and a continuation must not erase the held answer.
func TestTalkUnheardReplyDuringSameQuestion(t *testing.T) {
	for _, next := range []string{"same", "different", "hush"} {
		t.Run(next, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := startTrace(t, TranscriptionOptions{})
				defer s.stop()
				s.command(voicelink.Up{Audio: audio.Bytes(make([]int16, audio.LinkRate/2))})
				s.partial("", "Can you hear this?")
				s.event(Event{Kind: EventSaid, Text: "Yes,"})
				frame := func() { s.command(voicelink.Up{Audio: audio.Bytes(sine(480))}); advance(audio.FrameDuration) }
				for range 5 {
					frame()
				}
				for range 2 {
					s.event(Event{Kind: EventAudio, Audio: sine(480)})
				}
				s.partial("", " ")
				s.event(Event{Kind: EventSaid, Text: " I can."})
				switch next {
				case "different":
					s.start("other")
				case "hush":
					s.command(voicelink.Up{Cancel: true, Hush: true})
				}
				for i := range 38 {
					frame()
					s.event(Event{Kind: EventAudio, Audio: sine(480)})
					if i == 32 && next == "same" {
						s.partial("", "Also check the folder.")
					}
				}
				if next == "same" {
					for i := range 132 {
						frame()
						s.event(Event{Kind: EventAudio, Audio: make([]int16, 480)})
						if i%18 == 0 {
							s.partial("", " an additional detail")
						}
					}
				}
				if s.frames != 0 {
					t.Fatal("played over the next words")
				}
				if next == "same" {
					s.final("", "Can you hear this? Also check the folder.")
				}
				advance(3 * time.Second)
				want := 0
				if next == "same" {
					want = 40
				}
				if (want == 0 && s.frames != 0) || s.frames < want || want > 0 && s.interruptions != 0 {
					t.Fatalf("heard %d frames, want %d; interrupted %d times", s.frames, want, s.interruptions)
				}
			})
		})
	}
}

// A space separates words. It cannot stop audible speech. A real new
// question cuts it, and no part of the cut survives a lost connection.
func TestTalkSpaceAndReconnect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := startTrace(t, TranscriptionOptions{})
		defer s.stop()
		s.final("", "Check the result.")
		s.output("The value is")
		s.partial("", " ")
		if s.interruptions != 0 {
			t.Fatal("a space cut the answer")
		}
		s.start("next")
		s.event(Event{Kind: EventAudio, Audio: sine(480)})
		if s.frames != 1 {
			t.Fatal("old sound continued after a new onset")
		}
		s.event(Event{Kind: EventLost})
		s.event(Event{Kind: EventBack})
		for range 4 {
			s.event(Event{Kind: EventAudio, Audio: sine(480)})
		}
		if s.frames != 5 {
			t.Fatalf("after reconnect: got %d/4 frames", s.frames-1)
		}
	})
}

// A real call wrote ". [scatting" and "[laugh]" in the chat.
func TestCaptionsHaveNoNotesAboutSounds(t *testing.T) {
	for _, c := range []struct {
		pieces []string
		final  string
		want   []string // the pieces and the final
	}{
		{[]string{" [laugh", "] An", " earworm"}, "[laugh] An earworm", []string{" ", " An", " earworm", "An earworm"}},
		{[]string{" Da da. [", "scatting"}, "Da da. [scatting", []string{" Da da. ", "", "Da da."}},
		{[]string{"[laugh ]Sorry, my dog"}, "[laugh ]Sorry, my dog", []string{"Sorry, my dog", "Sorry, my dog"}},
		{[]string{" Read [", "3] and", " [x+1]"}, "Read [3] and [x+1]", []string{" Read ", "[3] and", " [x+1]", "Read [3] and [x+1]"}},
	} {
		r := &realtime{events: make(chan Event, 16)}
		for _, piece := range c.pieces {
			r.handleLive(fmt.Appendf(nil, `{"type":"input_transcript.added","item":{"text":%q}}`, piece))
		}
		r.handleLive(fmt.Appendf(nil, `{"type":"turn.done","turn":{"role":"user","transcript":%q}}`, c.final))
		close(r.events)
		var got []string
		for e := range r.events {
			got = append(got, e.Text)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%q: got %q, want %q", c.pieces, got, c.want)
		}
	}
}

// After a cut, the service put the end of one phrase and the next answer
// in one final caption. Its input final was between the two phrases.
func TestTalkLateWordsAfterCut(t *testing.T) {
	for _, mode := range []string{"combined", "ended", "repeat", "untimed"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var saved []voicelink.Line
				s := startTrace(t, TranscriptionOptions{Record: func(_ context.Context, lines []voicelink.Line, _ string) error {
					saved = append(saved, lines...)
					return nil
				}})
				defer s.stop()
				say := func(ms int, text string) {
					end := ms + 200
					if mode == "untimed" {
						ms, end = 0, 0
					}
					s.r.handleLive(fmt.Appendf(nil, `{"type":"output_transcript.added","item":{"id":"fragment-%d","text":%q},"start_ms":%d,"end_ms":%d}`, ms, text, ms, end))
					synctest.Wait()
				}
				const first = "It doesn't look Windows-specific."
				const ask = "Did you get my message?"
				const rest = "digits out of words."
				answer := "Yes. I'll add a test for each issue."
				if mode == "repeat" {
					answer = rest
				}
				s.final("", "What have you found?")
				say(2000, first)
				s.event(Event{Kind: EventAudio, Audio: sine(480)})
				advance(2390 * time.Millisecond)
				s.command(voicelink.Up{Audio: audio.Bytes(make([]int16, audio.LinkRate/2))})
				s.partial("", ask)
				if mode != "combined" {
					s.event(Event{Kind: EventSaid, Text: first, Final: true, Replace: true})
					s.event(Event{Kind: EventReplyDone})
				}
				// The person's sound ended 510 ms after the interruption. The old
				// words kept arriving over both channels for another 950 ms.
				for i := range 73 {
					if i < 26 {
						s.command(voicelink.Up{Audio: audio.Bytes(sine(480))})
					}
					switch i {
					case 32:
						say(2600, " digits")
					case 44:
						say(2800, " out")
					case 57:
						say(3200, " of words")
					case 72:
						say(3400, ".")
					}
					s.event(Event{Kind: EventAudio, Audio: sine(480)})
					advance(audio.FrameDuration)
				}
				if s.frames != 1 || len(s.spoken) != 1 {
					t.Errorf("tail reached speaker: %d frames, captions %q", s.frames, s.spoken)
				}
				advance(350 * time.Millisecond)
				if mode != "repeat" {
					s.final("", ask)
				}
				advance(1650 * time.Millisecond)
				say(5400, answer)
				s.event(Event{Kind: EventAudio, Audio: sine(480)})
				if mode == "repeat" {
					s.final("", ask)
				}
				s.event(Event{Kind: EventSaid, Text: rest + " " + answer, Final: true, Replace: true})
				s.event(Event{Kind: EventReplyDone})
				advance(time.Second)
				if len(saved) != 4 || saved[1].Text != first || saved[2].Text != ask ||
					saved[3].Text != answer || !saved[3].Assistant || s.frames != 2 || strings.Join(s.spoken, "") != first+answer {
					t.Fatalf("got %d frames, captions %q, chat %+v", s.frames, s.spoken, saved)
				}
			})
		})
	}
}
