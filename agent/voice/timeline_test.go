package voice

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"crude/agent/prompt"
	"crude/internal/audio"
	"crude/types/voicelink"
)

// A script drives both sides of the production runner. The virtual clock
// advances even when older prompts still await a receipt or a reply.
type talkTrace struct {
	t                             *testing.T
	r                             *realtime
	up                            chan voicelink.Up
	calls                         []*voicelink.Call
	submitted                     time.Time
	notices, spoken, asides       []string
	mu                            sync.Mutex
	outgoing                      []map[string]any
	frames, interruptions, pauses int
	done                          chan error
	stop                          context.CancelFunc
}

// Virtual time orders timers, not access to the request and response logs.
func (s *talkTrace) sent() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.outgoing)
}

func startTrace(t *testing.T, opts TranscriptionOptions) *talkTrace {
	ctx, stop := context.WithCancel(t.Context())
	s := &talkTrace{t: t, r: &realtime{dialect: dialectLive, events: make(chan Event, 32), done: make(chan struct{})}, up: make(chan voicelink.Up, 16), done: make(chan error, 1), stop: stop}
	s.r.send = func(_ context.Context, m map[string]any) error {
		s.mu.Lock()
		s.outgoing = append(s.outgoing, m)
		s.mu.Unlock()
		return nil
	}
	go func() {
		s.done <- RunRealtime(ctx, s.r, s.up, func(m voicelink.Down) error {
			s.mu.Lock()
			defer s.mu.Unlock()
			if m.Call != nil {
				s.calls = append(s.calls, m.Call)
				s.submitted = time.Now()
			}
			if m.Notice != "" {
				s.notices = append(s.notices, m.Notice)
			}
			if m.Aside != "" {
				s.asides = append(s.asides, m.Aside)
			}
			if m.Said != nil {
				s.spoken = append(s.spoken, m.Said.Text)
			}
			if len(m.Audio) > 0 {
				s.frames++
			}
			if m.Interrupted {
				s.interruptions++
			} else if m.State == voicelink.StateHearing {
				s.pauses++
			}
			return nil
		}, opts)
	}()
	synctest.Wait()
	return s
}
func (s *talkTrace) event(e Event)          { s.r.emit(e); synctest.Wait() }
func (s *talkTrace) command(m voicelink.Up) { s.up <- m; synctest.Wait() }
func (s *talkTrace) start(id string)        { s.event(Event{Kind: EventSpeechStarted, ItemID: id}) }
func (s *talkTrace) final(id, text string) {
	s.event(Event{Kind: EventHeard, Final: true, Replace: true, ItemID: id, Text: text})
}

// request models the separate work signal after a final caption. The
// arbitrary function payload must not replace the human transcript.
func (s *talkTrace) request(id, text string) { s.final(id, text); s.delegate("work-" + id) }
func (s *talkTrace) partial(id, text string) {
	s.event(Event{Kind: EventHeard, ItemID: id, Text: text})
}
func (s *talkTrace) delegate(id string) {
	s.event(Event{Kind: EventCall, Name: prompt.VoiceDelegateTool, CallID: id, Arguments: `{"request":"Ship it"}`})
}
func (s *talkTrace) output(text string) {
	s.event(Event{Kind: EventSaid, Final: true, Text: text})
	s.event(Event{Kind: EventAudio, Audio: sine(480)})
}
func (s *talkTrace) expect(want ...string) {
	s.t.Helper()
	synctest.Wait()
	s.mu.Lock()
	defer s.mu.Unlock()
	var got []string
	for _, c := range s.calls {
		got = append(got, c.Request)
	}
	if !slices.Equal(got, want) {
		s.t.Fatalf("submitted %q, want %q; notices %q", got, want, s.notices)
	}
}
func (s *talkTrace) quiet() {
	s.t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.spoken) != 0 || s.frames != 0 {
		s.t.Fatalf("unexpected speech %q (%d frames)", s.spoken, s.frames)
	}
}
func (s *talkTrace) accepted() string {
	s.t.Helper()
	s.mu.Lock()
	id := s.calls[len(s.calls)-1].CallID
	s.mu.Unlock()
	s.command(voicelink.Up{Admitted: id})
	return id
}
func advance(d time.Duration) { time.Sleep(d); synctest.Wait() }

func TestTalkTimeline(t *testing.T) {
	const gap = time.Second
	run := func(name string, manual bool, story func(*talkTrace)) {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := startTrace(t, TranscriptionOptions{PushToTalk: manual})
				defer s.stop()
				story(s)
			})
		})
	}
	for _, empty := range []bool{false, true} {
		name := "noise-without-words"
		if empty {
			name = "noise-with-empty-final"
		}
		run(name, false, func(s *talkTrace) {
			s.start("cough")
			s.event(Event{Kind: EventSpeechStopped, ItemID: "cough"})
			if empty {
				s.final("cough", "")
			}
			advance(8 * gap)
			s.expect()
			if len(s.notices) != 0 {
				s.t.Fatal("noise asked the caller to repeat", s.notices)
			}
			s.request("human", "Why did CI stop?")
			advance(gap)
			s.expect("Why did CI stop?")
		})
	}
	run("live-final-after-local-pause", false, func(s *talkTrace) {
		s.command(voicelink.Up{Audio: audio.Bytes(make([]int16, audio.LinkRate/2))})
		for range 24 {
			s.command(voicelink.Up{Audio: audio.Bytes(sine(audio.FrameSamples))})
			advance(audio.FrameDuration)
		}
		s.partial("", "What is in this")
		for range 45 {
			s.command(voicelink.Up{Audio: audio.Bytes(make([]int16, audio.FrameSamples))})
			advance(audio.FrameDuration)
		}
		s.delegate("work")
		start := time.Now()
		s.final("", "What is in this file?")
		s.expect("What is in this file?")
		if wait := s.submitted.Sub(start); wait != 0 {
			s.t.Fatalf("charged the same silence again: %s", wait)
		}
	})
	run("work-signal-after-output-starts", false, func(s *talkTrace) {
		s.final("1", "Check which window is open.")
		s.event(Event{Kind: EventSaid, Text: "I am checking"})
		s.event(Event{Kind: EventAudio, Audio: sine(480)})
		advance(8 * time.Second)
		s.expect()
		start := time.Now()
		s.delegate("late-work")
		s.expect("Check which window is open.")
		if wait := s.submitted.Sub(start); wait != 0 {
			s.t.Fatalf("waited %s for the speaker to finish", wait)
		}
		s.accepted()
		s.event(Event{Kind: EventReplyDone})
		advance(time.Second)
		s.expect("Check which window is open.")
	})
	run("delayed-recognition", false, func(s *talkTrace) {
		s.start("a")
		s.event(Event{Kind: EventSpeechStopped, ItemID: "a"})
		end := time.Now()
		advance(650 * time.Millisecond)
		s.request("a", "Cancel the publish.")
		advance(301 * time.Millisecond)
		s.expect("Cancel the publish.")
		s.t.Log("end to submission", s.submitted.Sub(end))
	})
	run("noise-before-real-speech", false, func(s *talkTrace) {
		s.start("click")
		s.event(Event{Kind: EventSpeechStopped, ItemID: "click"})
		advance(3 * gap)
		s.start("voice")
		s.request("voice", "Explain this warning.")
		advance(5 * gap)
		s.expect("Explain this warning.")
	})
	run("double-stop-after-final", false, func(s *talkTrace) {
		s.request("a", "How far along?")
		s.event(Event{Kind: EventSpeechStopped, ItemID: "a"})
		advance(gap)
		s.expect("How far along?")
		s.accepted()
		s.event(Event{Kind: EventSpeechStopped, ItemID: "a"})
		advance(8 * gap)
		if len(s.notices) > 0 {
			s.t.Fatal("already sent, yet asked for repetition")
		}
	})
	run("continuous-background", false, func(s *talkTrace) {
		s.command(voicelink.Up{Audio: audio.Bytes(make([]int16, audio.LinkRate/2))})
		samples := audio.Bytes(sine(audio.FrameSamples))
		for range 25 {
			s.command(voicelink.Up{Audio: samples})
			advance(audio.FrameDuration)
		}
		begin := time.Now()
		s.request("a", "Stop the deploy.")
		for range 260 {
			s.command(voicelink.Up{Audio: samples})
			advance(audio.FrameDuration)
		}
		s.expect("Stop the deploy.")
		if delay := s.submitted.Sub(begin); delay > joinSpeech {
			s.t.Fatalf("steady noise added %v", delay-joinSpeech)
		}
	})
	run("cough-during-playback", false, func(s *talkTrace) {
		s.command(voicelink.Up{Audio: audio.Bytes(make([]int16, audio.LinkRate/2))})
		s.command(voicelink.Up{Output: "One. Two. Three."})
		s.output("One.")
		for range 8 {
			s.command(voicelink.Up{Audio: audio.Bytes(sine(audio.FrameSamples))})
			advance(audio.FrameDuration)
		}
		s.output("Two.")
		advance(gap)
		s.output("Three.")
		s.event(Event{Kind: EventReplyDone})
		advance(6 * gap)
		s.expect()
		if s.frames != 3 || len(s.notices) != 0 || s.interruptions != 0 || strings.Join(s.spoken, "") != "One.Two.Three." {
			s.t.Fatal("a cough cut off the answer", s.spoken, s.notices)
		}
	})
	run("still-speaking-at-provider-final", false, func(s *talkTrace) {
		// The provider ended a social opening in the middle of continuous
		// speech. The correction transcript trails the microphone by 650 ms.
		s.command(voicelink.Up{Audio: audio.Bytes(make([]int16, audio.LinkRate/2))})
		s.final("a", "Can you hear this?")
		for range 60 {
			s.command(voicelink.Up{Audio: audio.Bytes(sine(audio.FrameSamples))})
			advance(audio.FrameDuration)
		}
		s.expect()
		for range 33 {
			s.command(voicelink.Up{Audio: audio.Bytes(make([]int16, audio.FrameSamples))})
			advance(audio.FrameDuration)
		}
		s.request("b", "I mean the third beep in the failing test.")
		advance(gap)
		s.expect("Can you hear this?\nI mean the third beep in the failing test.")
	})
	run("native-correction-before-captions", false, func(s *talkTrace) {
		s.command(voicelink.Up{Audio: audio.Bytes(make([]int16, audio.LinkRate/2))})
		s.command(voicelink.Up{Output: "Here are the changes."})
		s.output("Here are")
		for range 6 {
			s.command(voicelink.Up{Audio: audio.Bytes(sine(audio.FrameSamples))})
			advance(audio.FrameDuration)
		}
		s.output("the changes.")
		if s.frames != 1 || s.pauses != 1 {
			s.t.Fatal("played over the caller while waiting for captions")
		}
		s.request("a", "Wait.")
		advance(3 * gap)
		if s.frames != 1 || s.interruptions == 0 {
			s.t.Fatal("played the old answer after the interruption")
		}
		s.expect("Wait.")
	})
	run("correction-during-agent-reply", false, func(s *talkTrace) {
		s.request("1", "Check the deploy job.")
		advance(gap)
		s.expect("Check the deploy job.")
		id := s.accepted()
		s.start("2")
		s.partial("2", "Sorry I meant")
		s.command(voicelink.Up{CallID: id, Output: "Old result"})
		s.output("Old result")
		s.quiet()
		s.request("2", "Sorry I meant the dry run.")
		advance(gap)
		s.expect("Check the deploy job.", "Sorry I meant the dry run.")
	})
	run("unrelated-after-cutoff", false, func(s *talkTrace) {
		s.final("a", "Publish to staging unless")
		s.partial("b", "wait")
		s.event(Event{Kind: EventSpeechStopped})
		advance(8 * gap)
		s.expect()
		if len(s.notices) != 1 {
			s.t.Fatal("no actionable notice about lost words")
		}
		s.request("c", "Which shell is open?")
		advance(gap)
		s.expect("Which shell is open?")
	})
	run("manual-pause-before-send", true, func(s *talkTrace) {
		s.final("a", "Update the cache")
		s.delegate("early")
		advance(9 * gap)
		s.expect()
		s.final("b", "in the test fixture only.")
		s.command(voicelink.Up{Commit: true})
		advance(gap)
		s.expect("Update the cache\nin the test fixture only.")
	})
	run("manual-late-last-syllable", true, func(s *talkTrace) {
		s.partial("a", "Ship")
		s.command(voicelink.Up{Commit: true})
		advance(2 * gap)
		s.expect()
		s.final("a", "Skip it.")
		advance(gap)
		s.expect("Skip it.")
	})
	run("out-of-order-correction", false, func(s *talkTrace) {
		s.start("file")
		s.start("fix")
		s.final("fix", "No, the other one.")
		advance(2 * gap)
		s.expect()
		s.request("file", "Open index dot go.")
		advance(gap)
		s.expect("Open index dot go.\nNo, the other one.")
	})
	run("repeated-tool-and-final", false, func(s *talkTrace) {
		s.delegate("same")
		s.delegate("same")
		s.final("a", "Why is it flaky?")
		advance(gap)
		s.expect("Why is it flaky?")
		s.accepted()
		s.final("a", "Why is it flaky?")
		s.delegate("same")
		advance(8 * gap)
		s.expect("Why is it flaky?")
	})
	run("tool-without-a-caller", false, func(s *talkTrace) {
		// The person spoke, but the service sent no caption.
		s.command(voicelink.Up{Audio: audio.Bytes(make([]int16, audio.LinkRate/2))})
		s.command(voicelink.Up{Audio: audio.Bytes(sine(audio.LinkRate / 2))})
		s.delegate("fake")
		s.output("I published it.")
		advance(8 * gap)
		s.expect()
		s.quiet()
		if len(s.notices) == 0 {
			s.t.Fatal("missing transcript left no recovery")
		}
	})
	run("agent-still-busy", false, func(s *talkTrace) {
		s.request("a", "Show the diff.")
		advance(gap)
		s.expect("Show the diff.")
		s.request("b", "Stop.")
		advance(gap)
		s.command(voicelink.Up{Admitted: "different"})
		s.expect("Show the diff.")
		s.accepted()
		s.expect("Show the diff.", "Stop.")
	})
	run("late-receipt-after-timeout", false, func(s *talkTrace) {
		s.request("a", "Read the log.")
		advance(gap)
		s.expect("Read the log.")
		s.partial("b", "Can")
		s.event(Event{Kind: EventSpeechStopped})
		advance(9 * gap)
		s.accepted()
		s.request("c", "Wait.")
		advance(gap)
		s.expect("Read the log.", "Wait.")
	})
	run("partial-without-a-tool-or-stop", false, func(s *talkTrace) {
		s.partial("a", "Fix the")
		advance(12 * gap)
		s.expect()
		if len(s.notices) == 0 {
			s.t.Fatal("missing final blocked all later speech")
		}
		s.request("b", "No.")
		advance(gap)
		s.expect("No.")
	})
	run("long-speaking-after-a-pause", false, func(s *talkTrace) {
		s.start("a")
		s.partial("a", "Read")
		s.event(Event{Kind: EventSpeechStopped})
		s.start("b")
		advance(7 * gap)
		s.final("a", "Read the first")
		s.request("b", "two lines, nothing else.")
		advance(gap)
		s.expect("Read the first\ntwo lines, nothing else.")
	})
	run("empty-tail", false, func(s *talkTrace) {
		s.request("one", "Where is the parser?")
		s.final("noise", "")
		advance(gap)
		s.expect("Where is the parser?")
	})
	run("lost-socket-midword", false, func(s *talkTrace) {
		s.partial("a", "Switch to prod")
		s.event(Event{Kind: EventClosed, Err: errors.New("offline")})
		if err := <-s.done; err == nil {
			s.t.Fatal("lost connection reported success")
		}
		s.expect()
	})
	run("reconnect-no-replay", false, func(s *talkTrace) {
		s.request("a", "Run tests.")
		advance(gap)
		s.expect("Run tests.")
		s.accepted()
		s.event(Event{Kind: EventClosed})
		if err := <-s.done; err == nil {
			s.t.Fatal("lost connection reported success")
		}
		next := startTrace(s.t, TranscriptionOptions{})
		defer next.stop()
		next.command(voicelink.Up{CallID: s.calls[0].CallID, Output: "late"})
		next.output("late")
		next.quiet()
		next.request("a", "Results?")
		advance(gap)
		next.expect("Results?")
	})
	run("refused-admission-no-retry", false, func(s *talkTrace) {
		s.request("a", "Ship it.")
		advance(gap)
		s.expect("Ship it.")
		s.command(voicelink.Up{CallID: s.calls[0].CallID, Output: "Check chat."})
		advance(12 * gap)
		s.expect("Ship it.")
		s.request("b", "What time is it?")
		advance(gap)
		s.expect("Ship it.", "What time is it?")
	})
	run("duplex-playback-cut", false, func(s *talkTrace) {
		s.request("a", "Explain the lock.")
		advance(gap)
		s.expect("Explain the lock.")
		id := s.accepted()
		s.command(voicelink.Up{CallID: id, Output: "One. Two."})
		s.output("One.")
		s.partial("b", "But")
		s.output("Two.")
		if s.interruptions == 0 || s.frames != 1 || strings.Join(s.spoken, "") != "One." {
			s.t.Fatal("the buffered answer continued over speech")
		}
	})
	run("silent-speaker", true, func(s *talkTrace) {
		s.final("a", "Is CI done?")
		s.command(voicelink.Up{Commit: true})
		advance(gap)
		s.expect("Is CI done?")
		id := s.accepted()
		s.command(voicelink.Up{CallID: id, Output: "Not yet."})
		advance(20 * gap)
		if len(s.notices) == 0 {
			s.t.Fatal("silent service left the person waiting")
		}
		s.output("unrelated")
		s.quiet()
	})
	run("provider-error-recovers", false, func(s *talkTrace) {
		s.event(Event{Kind: EventError, Err: errors.New("service error")})
		if len(s.notices) != 1 {
			s.t.Fatal("error invisible")
		}
		s.request("a", "Read only.")
		advance(gap)
		s.expect("Read only.")
	})
	run("five-minute-manual-report", true, func(s *talkTrace) {
		var text []string
		for i := range 300 {
			part := "Scratch that, the process is still open."
			if i == 0 {
				part = "No changes."
			}
			if i == 299 {
				part = "Tell me why."
			}
			text = append(text, part)
			s.final("", part)
			advance(gap)
		}
		s.expect()
		s.command(voicelink.Up{Commit: true})
		advance(gap)
		s.expect(strings.Join(text, "\n"))
	})
	run("manual-send-no-transcript", true, func(s *talkTrace) {
		s.command(voicelink.Up{Commit: true})
		advance(9 * gap)
		s.expect()
		if len(s.notices) != 1 {
			s.t.Fatal("lost push to talk")
		}
	})
	run("new-onset-cancels-boundary", false, func(s *talkTrace) {
		s.final("a", "Move the file")
		advance(120 * time.Millisecond)
		s.start("b")
		advance(gap)
		s.expect()
		s.request("b", "actually leave it.")
		advance(gap)
		s.expect("Move the file\nactually leave it.")
	})
	run("final-marker-without-text", false, func(s *talkTrace) {
		s.partial("one", "Use the ")
		s.partial("one", "second one.")
		s.request("one", "")
		advance(gap)
		s.expect("Use the second one.")
	})
}

func BenchmarkTalkLongTurn(b *testing.B) {
	for b.Loop() {
		var d dialogue
		for range 1000 {
			if err := d.add(Event{Kind: EventHeard, Final: true, Text: "check the fixture again"}); err != nil {
				b.Fatal(err)
			}
		}
		c := d.reserve()
		if len(c.Request) != 23999 {
			b.Fatal("truncated report")
		}
		d.settle(c.CallID, true)
	}
}
func BenchmarkTalkMicrophone(b *testing.B) {
	a := callerAudio{segment: audio.NewSegmenter(audio.LinkRate, audio.Turns{})}
	frame := sine(audio.FrameSamples)
	a.push(make([]int16, audio.FrameSamples))
	for b.Loop() {
		a.push(frame)
	}
}

// "I'll ask before the commit." The network lost all the sound of this answer in
// one of 400, and its words came through. The voice says it once more.
func TestAnswerWithoutSoundIsSaidAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := startTrace(t, TranscriptionOptions{Record: func(context.Context, []voicelink.Line, string) error { return nil }})
		defer s.stop()
		again := func(words string) (n int) {
			for _, m := range s.sent() {
				if data, _ := json.Marshal(m); strings.Contains(string(data), words) {
					n++
				}
			}
			return n
		}
		answer := func(question, words string, sound bool) {
			s.partial("", question)
			s.final("", question)
			s.event(Event{Kind: EventSaid, Text: words})
			if sound {
				s.event(Event{Kind: EventAudio, Audio: sine(4800)})
			}
			s.event(Event{Kind: EventSaid, Final: true, Replace: true, Text: words})
			s.event(Event{Kind: EventReplyDone})
			advance(5 * time.Second)
		}
		answer("Hello?", "Hi there.", true)
		if again("Hi there.") != 0 {
			t.Error("an answer that the person heard is said again")
		}
		answer("Ask me first.", "Before the commit, sure.", false)
		if n := again("Before the commit, sure."); n != 1 {
			t.Fatalf("the silent answer is asked for %d times, want 1", n)
		}
		// The sound is away for longer: the second try is silent too.
		s.event(Event{Kind: EventSaid, Text: "Before the commit, sure."})
		s.event(Event{Kind: EventSaid, Final: true, Replace: true, Text: "Before the commit, sure."})
		s.event(Event{Kind: EventReplyDone})
		advance(20 * time.Second)
		if n := again("Before the commit, sure."); n != 1 {
			t.Errorf("the silent answer is asked for %d times, want 1", n)
		}
	})
}

// Use a local corpus of environmental recordings, not a live microphone.
// A real background can trigger detection, but must not block a finalized
// message indefinitely, generate an extra instruction or lose a reply silently.
func TestTalkRecordedNoise(t *testing.T) {
	dir := os.Getenv("CRUDE_TALK_NOISE_DIR")
	if dir == "" {
		t.Skip("requires environmental wav clips")
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.wav"))
	if err != nil || len(files) == 0 {
		t.Fatal("no wave files")
	}
	for _, path := range files {
		t.Run(filepath.Base(path), func(t *testing.T) {
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			clip, err := audio.DecodeWAV(raw)
			if err != nil {
				t.Fatal(err)
			}
			samples := clip.At(audio.LinkRate).Samples
			synctest.Test(t, func(t *testing.T) {
				s := startTrace(t, TranscriptionOptions{})
				defer s.stop()
				s.command(voicelink.Up{Audio: audio.Bytes(make([]int16, audio.LinkRate/2))})
				s.command(voicelink.Up{Output: "Read the summary."})
				s.output("Read")
				for frame := range slices.Chunk(samples, audio.FrameSamples) {
					s.command(voicelink.Up{Audio: audio.Bytes(frame)})
					advance(audio.FrameDuration)
				}
				s.output("the summary.")
				advance(5 * time.Second)
				s.expect()
				if s.frames != 2 || len(s.notices) != 0 || s.interruptions != 0 {
					t.Fatalf("noise cancelled playback: %d frames, %d stops, %q", s.frames, s.interruptions, s.notices)
				}
				pauses, stops := s.pauses, s.interruptions
				s.event(Event{Kind: EventReplyDone})
				s.request("a", "Stop the build.")
				begin := time.Now()
				for frame := range slices.Chunk(samples, audio.FrameSamples) {
					s.command(voicelink.Up{Audio: audio.Bytes(frame)})
					advance(audio.FrameDuration)
				}
				advance(5 * time.Second)
				s.expect("Stop the build.")
				delay := s.submitted.Sub(begin)
				if delay > transcriptGrace {
					t.Fatal("request delayed", delay)
				}
				t.Logf("pauses=%d interruptions=%d notices=%d final-to-submission=%v", pauses, stops, len(s.notices), delay)
			})
		})
	}
}

// A call can have three different owners at once: the person on the
// microphone, an unanswered work request and the sound now playing.
func TestTalkCrossedTurns(t *testing.T) {
	run := func(name string, story func(*talkTrace, *[]voicelink.Line)) {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var saved []voicelink.Line
				s := startTrace(t, TranscriptionOptions{Record: func(_ context.Context, rows []voicelink.Line, _ string) error {
					saved = append(saved, rows...)
					return nil
				}})
				defer s.stop()
				story(s, &saved)
			})
		})
	}
	run("interrupted-clarification-before-work", func(s *talkTrace, saved *[]voicelink.Line) {
		s.final("a", "It only fails on the second restart.")
		s.event(Event{Kind: EventSaid, Text: "Which platform"})
		s.event(Event{Kind: EventAudio, Audio: sine(480)})
		s.start("b")
		s.partial("b", "On my")
		advance(time.Second)
		want := []voicelink.Line{{Text: "It only fails on the second restart."}, {Assistant: true, Text: "Which platform…"}}
		if !slices.Equal(*saved, want) {
			s.t.Errorf("lost an answered prefix while the caller continued: %+v", *saved)
		}
		s.request("b", "On my laptop. Check the crash log.")
		advance(time.Second)
		s.expect("On my laptop. Check the crash log.")
		s.accepted()
		if len(s.calls[0].History) != 0 || !slices.Equal(*saved, want) {
			s.t.Fatal("admission consumed or repeated prior speech", *saved, s.calls[0].History)
		}
	})
	run("work-before-interruption", func(s *talkTrace, saved *[]voicelink.Line) {
		s.request("one", "Read the error report.")
		s.output("I will check.")
		s.event(Event{Kind: EventReplyDone})
		advance(50 * time.Millisecond)
		s.start("two")
		s.final("two", "And, um")
		advance(time.Second)
		s.expect("Read the error report.")
		s.accepted()
		advance(time.Second)
		if !slices.Equal(*saved, []voicelink.Line{{Assistant: true, Text: "I will check."}}) {
			s.t.Fatal("lost the acknowledgment or duplicated the prompt", *saved)
		}
		s.final("three", "also the timestamps.")
		s.delegate("another")
		advance(time.Second)
		s.expect("Read the error report.", "And, um\nalso the timestamps.")
	})
	run("late-call-after-direct-answer", func(s *talkTrace, saved *[]voicelink.Line) {
		s.final("", "What did we call the test?")
		s.output("Orchid.")
		s.event(Event{Kind: EventReplyDone})
		s.delegate("stale")
		s.final("", "And then")
		advance(time.Second)
		s.expect()
		if len(*saved) != 2 || (*saved)[1].Text != "Orchid." {
			s.t.Fatal("lost direct answer", *saved)
		}
	})
	run("speech-outlasts-caption-watchdog", func(s *talkTrace, _ *[]voicelink.Line) {
		s.start("long")
		s.partial("long", "The bug is")
		s.delegate("early")
		advance(3 * transcriptGrace)
		s.expect()
		if len(s.notices) != 0 {
			s.t.Error("asked for repetition during active speech", s.notices)
		}
		s.event(Event{Kind: EventSpeechStopped, ItemID: "long"})
		s.final("long", "The bug is intermittent. Check the counters.")
		advance(time.Second)
		s.expect("The bug is intermittent. Check the counters.")
	})
	run("result-during-side-conversation", func(s *talkTrace, saved *[]voicelink.Line) {
		s.request("task", "Read the status file.")
		advance(time.Second)
		s.expect("Read the status file.")
		id := s.accepted()
		s.start("side")
		s.partial("side", "I have")
		s.command(voicelink.Up{CallID: id, Output: "The file says green."})
		if len(s.sent()) != 0 {
			s.t.Fatal("talked over the caller")
		}
		s.final("side", "I have a new microphone. Can you hear me?")
		s.output("Yes.")
		if len(s.sent()) != 0 {
			s.t.Fatal("talked over the direct answer")
		}
		s.event(Event{Kind: EventReplyDone})
		advance(time.Second)
		if len(s.sent()) != 1 || s.sent()[0]["delegation_item_id"] != "work-task" {
			s.t.Fatalf("did not return the result to the original request: %+v", s.sent())
		}
		s.command(voicelink.Up{CallID: id, Output: "The file says green."})
		s.output("The file says green.")
		s.event(Event{Kind: EventReplyDone})
		advance(time.Second)
		if len(s.sent()) != 1 || len(*saved) != 2 || s.frames != 2 {
			s.t.Fatalf("duplicated result or lost audio: %d sends %d frames %+v", len(s.sent()), s.frames, *saved)
		}
	})
	run("work-during-acknowledgment", func(s *talkTrace, _ *[]voicelink.Line) {
		s.request("task", "Read one line.")
		s.event(Event{Kind: EventSaid, Text: "Checking"})
		s.event(Event{Kind: EventAudio, Audio: sine(480)})
		advance(time.Second)
		s.expect("Read one line.")
		s.command(voicelink.Up{CallID: s.accepted(), Output: "Purple."})
		if len(s.sent()) != 0 {
			s.t.Error("result delivered while acknowledgment was playing")
		}
		s.event(Event{Kind: EventSaid, Final: true, Replace: true, Text: "Checking."})
		s.event(Event{Kind: EventReplyDone})
		advance(time.Second)
		s.output("Purple.")
		if s.frames != 2 || len(s.sent()) != 1 {
			s.t.Error("acknowledgment completion muted the result", s.frames)
		}
	})
	run("disconnect-with-unanswered-final", func(s *talkTrace, saved *[]voicelink.Line) {
		s.final("one", "One more clue: the process was already open.")
		s.partial("two", "Can")
		s.event(Event{Kind: EventClosed, Err: errors.New("offline")})
		if err := <-s.done; err == nil {
			s.t.Fatal("missing network error")
		}
		if !slices.Equal(*saved, []voicelink.Line{{Text: "One more clue: the process was already open."}}) {
			s.t.Fatal("disconnect lost a final or promoted a partial", *saved)
		}
		s.expect()
	})
	run("goodbye-without-its-final-caption", func(s *talkTrace, saved *[]voicelink.Line) {
		// The service sends the final caption only with its next words, and
		// after a goodbye there are none.
		s.final("", "Open the log.")
		s.output("It is open.")
		s.event(Event{Kind: EventReplyDone})
		s.partial("", "Okay,")
		s.partial("", " bye.")
		s.event(Event{Kind: EventSaid, Text: "Bye!"})
		s.event(Event{Kind: EventAudio, Audio: sine(480)})
		s.stop()
		if err := <-s.done; err != nil && !errors.Is(err, context.Canceled) {
			s.t.Fatal(err)
		}
		want := []voicelink.Line{{Text: "Open the log."}, {Assistant: true, Text: "It is open."}, {Text: "Okay, bye."}, {Assistant: true, Text: "Bye!"}}
		if !slices.Equal(*saved, want) {
			s.t.Fatalf("the chat lost the end of the call: %+v", *saved)
		}
	})
	run("late-final-of-interrupted-answer", func(s *talkTrace, saved *[]voicelink.Line) {
		s.final("", "List them.")
		s.event(Event{Kind: EventSaid, Text: "One, two"})
		s.event(Event{Kind: EventAudio, Audio: sine(480)})
		s.partial("", "What about")
		s.final("", "What about four?")
		s.event(Event{Kind: EventSaid, Text: "One, two, three.", Final: true, Replace: true})
		s.event(Event{Kind: EventReplyDone})
		s.output("It is missing.")
		s.event(Event{Kind: EventReplyDone})
		advance(time.Second)
		if len(*saved) != 4 || (*saved)[1].Text != "One, two…" || (*saved)[3].Text != "It is missing." || s.frames != 2 {
			s.t.Fatalf("a cancelled final displaced the next reply: %+v, %d frames", *saved, s.frames)
		}
	})
	run("noise-is-not-proof-of-chat", func(s *talkTrace, _ *[]voicelink.Line) {
		s.final("a", "How do you pronounce it?")
		s.output("It sounds")
		s.start("cough")
		s.event(Event{Kind: EventSpeechStopped, ItemID: "cough"})
		advance(2 * transcriptGrace)
		for _, n := range s.notices {
			if strings.Contains(n, "rest in chat") {
				s.t.Fatal("offered nonexistent text", n)
			}
		}
	})
	run("new-answer-before-correction-final", func(s *talkTrace, saved *[]voicelink.Line) {
		s.final("", "Say the options.")
		s.event(Event{Kind: EventSaid, Text: "Option one."})
		s.event(Event{Kind: EventAudio, Audio: sine(480)})
		s.partial("", "Skip")
		s.event(Event{Kind: EventSaid, Final: true, Replace: true, Text: "Option one. Option two."})
		s.event(Event{Kind: EventReplyDone})
		s.partial("", " ahead to the price.")
		s.event(Event{Kind: EventSaid, Text: "Five dollars."})
		s.event(Event{Kind: EventAudio, Audio: sine(480)})
		s.final("", "Skip ahead to the price.")
		s.event(Event{Kind: EventSaid, Text: "Five dollars.", Final: true, Replace: true})
		s.event(Event{Kind: EventReplyDone})
		advance(time.Second)
		if s.frames != 2 || len(*saved) != 4 || (*saved)[3].Text != "Five dollars." {
			s.t.Fatalf("clipped the new answer: %d frames, %+v", s.frames, *saved)
		}
	})
	// "Thank you, and good night!" The service took "Thank you" for the end of the
	// turn. The chat had "welcome—goodnight." without the first word.
	for _, start := range []string{"caption", "sound", "burst", "talks-on"} {
		run("answer-in-the-last-words-is-whole-"+start, func(s *talkTrace, saved *[]voicelink.Line) {
			mic := func(d time.Duration, samples []int16) {
				for range d / audio.FrameDuration {
					s.command(voicelink.Up{Audio: audio.Bytes(samples)})
					advance(audio.FrameDuration)
				}
			}
			talk := func(d time.Duration) { mic(d, sine(480)) }
			still := func(d time.Duration) { mic(d, make([]int16, 480)) }
			sound := func(n int) {
				for range n {
					s.event(Event{Kind: EventAudio, Audio: sine(480)})
					still(audio.FrameDuration)
				}
			}
			s.command(voicelink.Up{Audio: audio.Bytes(make([]int16, audio.LinkRate/2))})
			s.final("", "What is left?")
			s.event(Event{Kind: EventSaid, Text: "Nothing is left.", startMS: 1000, endMS: 1200})
			s.event(Event{Kind: EventAudio, Audio: sine(480)})
			s.partial("", "Brilliant.")
			for range 20 {
				s.event(Event{Kind: EventAudio, Audio: make([]int16, 480)})
				still(audio.FrameDuration)
			}
			talk(600 * time.Millisecond)
			s.partial("", " Thank you")
			before, wantFrames := s.frames, 30
			switch start {
			case "caption": // a second before its sound
				s.event(Event{Kind: EventSaid, Text: " You’re", startMS: 3000, endMS: 3200})
				talk(600 * time.Millisecond)
				still(400 * time.Millisecond)
				sound(10)
				s.event(Event{Kind: EventSaid, Text: " welcome.", startMS: 3200, endMS: 3400})
				sound(20)
			case "sound": // Crude still counts the quiet
				still(100 * time.Millisecond)
				s.event(Event{Kind: EventSaid, Text: " You’re", startMS: 3000, endMS: 3200})
				sound(20)
				s.event(Event{Kind: EventSaid, Text: " welcome.", startMS: 3200, endMS: 3400})
				sound(10)
			case "burst": // faster than the clock, and nothing follows
				still(100 * time.Millisecond)
				s.event(Event{Kind: EventSaid, Text: " You’re", startMS: 3000, endMS: 3200})
				for range 30 {
					s.event(Event{Kind: EventAudio, Audio: sine(480)})
				}
				s.event(Event{Kind: EventSaid, Text: " welcome.", startMS: 3200, endMS: 3400})
			case "talks-on": // it answers half a sentence
				wantFrames = 0
				s.event(Event{Kind: EventSaid, Text: " You’re", startMS: 3000, endMS: 3200})
				for range 30 {
					s.event(Event{Kind: EventAudio, Audio: sine(480)})
					talk(audio.FrameDuration)
				}
				still(time.Second)
			}
			s.partial("", ", and good night.")
			if start != "talks-on" {
				s.event(Event{Kind: EventSaid, Text: "Nothing is left. You’re welcome.", Final: true, Replace: true})
				s.event(Event{Kind: EventReplyDone})
			}
			s.final("", "Brilliant. Thank you, and good night.")
			still(5 * time.Second)
			if got := s.frames - before; got != wantFrames {
				s.t.Errorf("played %d of %d frames", got, wantFrames)
			}
			heard := slices.ContainsFunc(*saved, func(l voicelink.Line) bool { return l.Assistant && l.Text == "You’re welcome." })
			if heard != (wantFrames > 0) {
				s.t.Errorf("saved %+v, captions %q, notices %q", *saved, s.spoken, s.notices)
			}
		})
	}
	// In a real call the final caption was ", it's Tuesday." after "Yes, it's Tuesday."
	run("final-without-the-first-word", func(s *talkTrace, saved *[]voicelink.Line) {
		s.partial("", " Listen to that rain. Is it Tuesday")
		s.partial("", " today")
		s.event(Event{Kind: EventSaid, Text: " Yes"})
		s.partial("", "?")
		s.event(Event{Kind: EventSaid, Text: ","})
		s.event(Event{Kind: EventSaid, Text: " it’s Tuesday"})
		s.event(Event{Kind: EventSaid, Text: "."})
		s.final("", "Listen to that rain . Is it Tuesday today ?")
		s.event(Event{Kind: EventAudio, Audio: sine(480)})
		s.event(Event{Kind: EventSaid, Text: ", it’s Tuesday.", Final: true, Replace: true})
		s.event(Event{Kind: EventReplyDone})
		advance(time.Second)
		if len(*saved) != 2 || (*saved)[1].Text != "Yes, it’s Tuesday." || strings.TrimSpace(s.spoken[len(s.spoken)-1]) != "Yes, it’s Tuesday." {
			s.t.Errorf("saved %+v, caption %q", *saved, s.spoken)
		}
	})
	run("words-it-answers-go-out-when-the-reply-begins", func(s *talkTrace, saved *[]voicelink.Line) {
		s.final("", "Stop. Do not touch anything.")
		advance(time.Second)
		if len(s.asides) != 0 {
			s.t.Fatalf("sent %q before the voice answers", s.asides)
		}
		s.output("Okay, I stopped.")
		if want := []string{"Stop. Do not touch anything."}; !slices.Equal(s.asides, want) || len(*saved) != 0 {
			s.t.Fatalf("sent %q during the reply, saved %+v", s.asides, *saved)
		}
		s.event(Event{Kind: EventReplyDone})
		advance(time.Second)
		if len(s.asides) != 1 || len(s.calls) != 0 || len(*saved) != 2 {
			s.t.Fatalf("sent %q, calls %d, saved %+v", s.asides, len(s.calls), *saved)
		}
	})
	run("words-with-an-acknowledgment-are-marked-in-the-call", func(s *talkTrace, _ *[]voicelink.Line) {
		s.final("one", "Run the tests.")
		s.output("Let me check.")
		s.delegate("work-one")
		advance(time.Second)
		if len(s.asides) != 1 || len(s.calls) != 1 || !s.calls[0].Aside {
			s.t.Fatalf("sent %q and calls %+v", s.asides, s.calls)
		}
		s.accepted()
		s.request("two", "Also the lint.")
		advance(time.Second)
		if len(s.asides) != 1 || len(s.calls) != 2 || s.calls[1].Aside {
			s.t.Fatalf("sent %q and calls %+v", s.asides, s.calls)
		}
	})
	run("a-lone-dash-is-no-reply", func(s *talkTrace, saved *[]voicelink.Line) {
		s.final("", "I use twelve groups in the search.")
		s.event(Event{Kind: EventSaid, Text: "—", Final: true, Replace: true})
		s.event(Event{Kind: EventReplyDone})
		advance(time.Second)
		if want := []voicelink.Line{{Text: "I use twelve groups in the search."}}; !slices.Equal(*saved, want) {
			s.t.Fatalf("the chat got %+v", *saved)
		}
	})
	run("previous-final-arrives-after-followup", func(s *talkTrace, saved *[]voicelink.Line) {
		s.partial("old", "There are two cases")
		s.output("Which one failed?")
		s.event(Event{Kind: EventReplyDone})
		s.request("new", "Check the second one.")
		advance(time.Second)
		s.expect()
		s.final("old", "There are three cases.")
		advance(time.Second)
		s.expect("Check the second one.")
		if len(*saved) != 2 || (*saved)[0].Text != "There are three cases." || len(s.calls[0].History) != 0 {
			s.t.Fatal("lost or repeated the first case", *saved)
		}
	})
	run("transport-replaced-while-working", func(s *talkTrace, saved *[]voicelink.Line) {
		s.request("1", "Check the version.")
		advance(time.Second)
		s.expect("Check the version.")
		id := s.accepted()
		s.final("2", "The fixture was blue.")
		s.partial("3", "Remove")
		barrier := make(chan struct{})
		s.event(Event{Kind: EventLost, Saved: barrier})
		select {
		case <-barrier:
		default:
			s.t.Fatal("new connection cannot start")
		}
		if len(*saved) != 1 || (*saved)[0].Text != "The fixture was blue." {
			s.t.Fatal("incorrect history at reconnect", *saved)
		}
		s.command(voicelink.Up{CallID: id, Output: "Version three."})
		if len(s.sent()) != 0 {
			s.t.Fatal("sent report to a closed connection")
		}
		s.event(Event{Kind: EventBack})
		advance(time.Second)
		if len(s.sent()) != 1 || len(*saved) != 1 || !strings.Contains(strings.Join(spokenTo(s), ""), "Version three.") {
			s.t.Fatal("missing report or invented speech after reconnect", *saved, s.sent())
		}
		s.output("Version three.")
		s.event(Event{Kind: EventReplyDone})
		s.request("1", "What changed?")
		advance(time.Second)
		s.expect("Check the version.", "What changed?")
		if s.calls[1].CallID == id || len(s.calls[1].History) != 0 || s.frames != 1 {
			s.t.Fatal("old generation leaked into new call")
		}
	})
	run("reconnect-no-writer", func(s *talkTrace, _ *[]voicelink.Line) {
		other := startTrace(s.t, TranscriptionOptions{})
		defer other.stop()
		other.final("a", "I have not finished.")
		other.partial("b", "Delete")
		other.delegate("stale")
		other.event(Event{Kind: EventLost})
		other.event(Event{Kind: EventBack})
		other.request("a", "What is in this folder?")
		advance(time.Second)
		other.expect("What is in this folder?")
		if len(other.calls[0].History) != 1 || other.calls[0].History[0].Text != "I have not finished." {
			s.t.Fatal("lost background while reconnecting", other.calls[0].History)
		}
	})
	run("real-request-with-silent-provider", func(s *talkTrace, saved *[]voicelink.Line) {
		s.final("one", "Show the failing test.")
		advance(3 * transcriptGrace)
		s.expect()
		if len(s.sent()) != 1 || len(s.notices) != 1 || len(*saved) != 1 || (*saved)[0].Text != "Show the failing test." {
			s.t.Fatal("silent service lost the question or started work", s.notices, *saved)
		}
		s.request("two", "Actually, leave the tests alone.")
		advance(time.Second)
		s.expect("Actually, leave the tests alone.")
	})

	run("continuous-speech-without-service-vad", func(s *talkTrace, _ *[]voicelink.Line) {
		s.command(voicelink.Up{Audio: audio.Bytes(make([]int16, audio.LinkRate/2))})
		s.partial("", "One more clue")
		s.delegate("before-pause")
		samples := audio.Bytes(sine(audio.FrameSamples))
		for range 290 {
			s.command(voicelink.Up{Audio: samples})
			advance(audio.FrameDuration)
		}
		if len(s.notices) != 0 {
			s.t.Error("timed out over the speaker", s.notices)
		}
		s.final("", "One more clue. Check the first message.")
		for range 50 {
			s.command(voicelink.Up{Audio: audio.Bytes(make([]int16, audio.FrameSamples))})
			advance(audio.FrameDuration)
		}
		s.expect("One more clue. Check the first message.")
	})

}
