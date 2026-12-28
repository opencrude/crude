package voice

import (
	"context"
	"errors"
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
					if len(saved) != 2 || saved[0].Text != "Mm." || saved[1].Text != "I will check." || !saved[0].Assistant || !saved[1].Assistant {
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
				s.expect("Whoa, whoa, stop . Hands off for a moment")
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
