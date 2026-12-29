package voice

import (
	"context"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"crude/agent/prompt"
	"crude/internal/audio"
	"crude/types/voicelink"
)

// A socket may accept microphone packets after the service stopped hearing
// them. Only a final or a handoff, not a successful write, retires the sound.
type listeningLine struct {
	*wireConv
	recordMu sync.Mutex
	heard    []int16
	commits  int
}

func (l *listeningLine) Append(samples []int16) error {
	l.recordMu.Lock()
	defer l.recordMu.Unlock()
	l.heard = append(l.heard, samples...)
	return nil
}
func (l *listeningLine) Commit() error {
	l.recordMu.Lock()
	defer l.recordMu.Unlock()
	l.commits++
	return nil
}
func (l *listeningLine) received() ([]int16, int) {
	l.recordMu.Lock()
	defer l.recordMu.Unlock()
	return slices.Clone(l.heard), l.commits
}

func TestTalkCrossesLoss(t *testing.T) {
	for _, name := range []string{"still-talking", "manual-send-offline", "silent", "too-long", "second-loss", "empty-final", "manual-early-final", "late-final", "late-in-pause", "same-request"} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				first := newWireConv()
				third := &listeningLine{wireConv: newWireConv()}
				var attempts atomic.Int32
				second := &listeningLine{wireConv: newWireConv()}
				online := make(chan struct{})
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				live := Durable(ctx, first, func(ctx context.Context) (Conversation, error) {
					select {
					case <-online:
					case <-ctx.Done():
						return nil, ctx.Err()
					}
					if attempts.Add(1) == 1 {
						return second, nil
					}
					if name == "second-loss" {
						return third, nil
					}
					// A second dial can also wake when the long outage ends. Only
					// the first successful connection owns this simulated microphone.
					<-ctx.Done()
					return nil, ctx.Err()
				})
				defer live.Close()
				manual := strings.HasPrefix(name, "manual-")
				up := make(chan voicelink.Up, 16)
				var requests []*voicelink.Call
				var clips [][]int16
				var notices []string
				go func() {
					_ = RunRealtime(ctx, live, up, func(m voicelink.Down) error {
						if m.Call != nil {
							requests = append(requests, m.Call)
						}
						if m.Notice != "" {
							notices = append(notices, m.Notice)
						}
						return nil
					}, TranscriptionOptions{PushToTalk: manual, Keep: func(_ context.Context, c audio.Clip) string {
						clips = append(clips, c.Samples)
						return "recording"
					}})
				}()
				command := func(m voicelink.Up) { up <- m; synctest.Wait() }
				speak := func(value int16, n int) {
					for range n {
						var samples [audio.FrameSamples]int16
						for i := range samples {
							if i%20 < 10 {
								samples[i] = value
							} else {
								samples[i] = -value
							}
						}
						command(voicelink.Up{Audio: audio.Bytes(samples[:])})
						advance(audio.FrameDuration)
					}
				}
				finish := func(c *wireConv, words string) {
					c.events <- Event{Kind: EventHeard, Final: true, Replace: true, Text: words}
					c.events <- Event{Kind: EventCall, Name: prompt.VoiceDelegateTool, CallID: "work"}
					switch { // an open microphone always sends
					case c == first && strings.HasPrefix(name, "late-"):
						speak(7000, 50)
					case manual:
						advance(time.Second)
					default:
						speak(0, 50)
					}
				}
				speak(0, 20)
				speak(15000, 12)
				if manual {
					command(voicelink.Up{Commit: true})
				}
				late := strings.HasPrefix(name, "late-")
				if name == "same-request" {
					speak(0, 30)
					speak(14000, 20)
					speak(0, 30)
				}
				if late {
					first.events <- Event{Kind: EventHeard, Text: "First task."}
					synctest.Wait()
					speak(0, 30)
					speak(7000, 20) // B has begun before A's final arrives.
					if name == "late-in-pause" {
						speak(0, 8)
					}
				}
				if name == "empty-final" {
					first.events <- Event{Kind: EventHeard, ItemID: "a", Text: "First task."}
					first.events <- Event{Kind: EventSpeechStopped, ItemID: "a"}
					first.events <- Event{Kind: EventHeard, ItemID: "a", Final: true}
					first.events <- Event{Kind: EventCall, Name: prompt.VoiceDelegateTool, CallID: "work"}
					advance(time.Second)
				} else {
					finish(first, "First task.")
				}
				if len(requests) != 1 {
					t.Fatal("first task did not start")
				}
				command(voicelink.Up{Admitted: requests[0].CallID})
				if !late {
					speak(0, 25)
				}
				if name != "silent" && !late {
					speak(7000, 20)
					first.events <- Event{Kind: EventHeard, Text: "This", Final: name == "manual-early-final"}
					synctest.Wait()
				}
				first.events <- Event{Kind: EventClosed, Err: errWire}
				advance(time.Second)
				switch name {
				case "too-long":
					speak(8000, 1600)
				case "silent":
					speak(0, 1600)
				default:
					speak(8000, 25)
				}
				if manual {
					command(voicelink.Up{Commit: true})
				}
				close(online)
				synctest.Wait()
				if name == "second-loss" {
					advance(280 * time.Millisecond)
					second.events <- Event{Kind: EventClosed, Err: errWire}
					advance(time.Second)
					second = third
				}
				if name == "still-talking" {
					speak(9000, 10)
					speak(0, 35)
				}
				advance(3 * time.Second)
				heard, commits := second.received()
				if name == "silent" || name == "too-long" {
					if slices.ContainsFunc(heard, func(x int16) bool { return x != 0 }) || len(requests) > 1 || len(clips) > 1 {
						t.Fatal("repeated speech or a truncated command")
					}
					said := strings.Join(second.log(), " ")
					if (name == "silent") != (said == "" && len(notices) == 0) || name == "too-long" && !strings.Contains(said, prompt.VoiceWordsLost) {
						t.Fatalf("unexpected loss report: %q, %q", said, notices)
					}
					return
				}
				var got []int16
				for i := 0; i < len(heard); i += audio.FrameSamples {
					if heard[i] != 0 {
						got = append(got, heard[i])
					}
				}
				begun := 20
				if late {
					begun += 50
				}
				want := append(slices.Repeat([]int16{7000}, begun), slices.Repeat([]int16{8000}, 25)...)
				if name == "still-talking" {
					want = append(want, slices.Repeat([]int16{9000}, 10)...)
				}
				if !slices.Equal(got, want) {
					t.Fatalf("restored %d/%d frames, or out of order: %v", len(got), len(want), got)
				}
				if manual && commits != 1 {
					t.Errorf("sent %d turn ends", commits)
				}
				finish(second.wireConv, "This is the next task.")
				if len(requests) != 2 || requests[0].Ago != 0 || requests[1].Ago < 2*time.Second || requests[1].Request != "This is the next task." || requests[1].Voice != "recording" {
					t.Fatalf("lost or repeated request: %+v", requests)
				}
				if len(clips) != 2 || slices.Contains(clips[0], int16(7000)) || !slices.Contains(clips[0], int16(15000)) || !slices.Contains(clips[1], int16(7000)) || !slices.Contains(clips[1], int16(8000)) || slices.Contains(clips[1], int16(15000)) {
					t.Fatalf("lost or repeated request/recording: %d requests, %d recordings", len(requests), len(clips))
				}
				if len(notices) != 0 || len(second.log()) != 0 {
					t.Errorf("false lost speech: %q %q", notices, second.log())
				}
			})
		})
	}
}

// A gap of the network can swallow a sentence while the call stays open. The
// sentence goes out again only if no caption of it comes.
func TestSpeechInAGapGoesOutAgain(t *testing.T) {
	for name, times := range map[string]int{"no caption": 2, "a caption": 1, "a caption of older words": 2, "before the gap": 1, "a short noise": 1, "two gaps": 2} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				line := &listeningLine{wireConv: newWireConv()}
				up := make(chan voicelink.Up, 16)
				var requests []*voicelink.Call
				var clips [][]int16
				go func() {
					_ = RunRealtime(ctx, line, up, func(m voicelink.Down) error {
						if m.Call != nil {
							requests = append(requests, m.Call)
						}
						return nil
					}, TranscriptionOptions{Keep: func(_ context.Context, c audio.Clip) string {
						clips = append(clips, c.Samples)
						return "recording"
					}})
				}()
				speak := func(value int16, n int) {
					for range n {
						samples := make([]int16, audio.FrameSamples)
						for i := range samples {
							samples[i] = value * int16(1-2*(i/10%2))
						}
						up <- voicelink.Up{Audio: audio.Bytes(samples)}
						advance(audio.FrameDuration)
					}
				}
				gap := func(length time.Duration) {
					line.events <- Event{Kind: EventGap, Gap: length}
					synctest.Wait()
				}
				speak(0, 200)
				if name == "a caption of older words" {
					speak(9000, 30)
					speak(0, 40)
				}
				words := 60
				if name == "a short noise" {
					words = 5
				}
				speak(7000, words)
				if name == "before the gap" {
					speak(0, 200)
				}
				gap(time.Second)
				if name == "a caption of older words" {
					line.events <- Event{Kind: EventHeard, Text: "Hello.", Final: true}
				}
				speak(0, 100)
				if name == "a caption" {
					line.events <- Event{Kind: EventHeard, Text: "Wait"}
				}
				speak(0, 200)
				if name == "two gaps" {
					gap(time.Second) // in the sentence that goes out again
				}
				speak(0, 600)
				var got int
				heard, _ := line.received()
				for i := 0; i < len(heard); i += audio.FrameSamples {
					if heard[i] == 7000 {
						got++
					}
				}
				if got != times*words {
					t.Fatalf("the service got %d frames of speech, want %d times %d", got, times, words)
				}
				if name != "no caption" {
					return
				}
				line.events <- Event{Kind: EventHeard, Final: true, Replace: true, Text: "Wait, what does that do?"}
				line.events <- Event{Kind: EventCall, Name: prompt.VoiceDelegateTool, CallID: "work"}
				advance(time.Second)
				if len(requests) != 1 || len(clips) != 1 {
					t.Fatalf("%d requests with %d recordings", len(requests), len(clips))
				}
				spoken := 0
				for i := 0; i < len(clips[0]); i += 10 {
					if clips[0][i] == 7000 || clips[0][i] == -7000 {
						spoken++
					}
				}
				if want := words * audio.FrameSamples / 10; spoken < want*9/10 || spoken > want*11/10 {
					t.Errorf("the recording has %d parts of the sentence, want %d", spoken, want)
				}
			})
		})
	}
}

// The network between the device and the core stands still in the middle of a
// sentence. The service hears silence and takes the first half for a request.
func TestHalfASentenceStartsNoWork(t *testing.T) {
	const half, rest = "How many minutes are", "in three and a half hours?"
	for name, want := range map[string][]string{"goes on": {half + "\n" + rest}, "was whole": {half}, "a pause before": {half}, "device gone": nil} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := startTrace(t, TranscriptionOptions{})
				defer s.stop()
				microphone := func(speech bool, n int) {
					for range n {
						frame := make([]int16, audio.FrameSamples)
						if speech {
							frame = sine(audio.FrameSamples)
						}
						s.command(voicelink.Up{Audio: audio.Bytes(frame)})
						advance(audio.FrameDuration)
					}
				}
				microphone(false, 150)
				microphone(true, 60)
				if name == "a pause before" {
					microphone(false, 50)
				}
				advance(time.Second)
				s.event(Event{Kind: EventHeard, Text: half, Final: true})
				s.delegate("early")
				advance(7 * time.Second)
				if name == "a pause before" {
					s.expect(want...)
					return
				}
				s.expect()
				switch name {
				case "goes on":
					microphone(true, 60)
					s.event(Event{Kind: EventHeard, Text: rest, Final: true})
					microphone(false, 200)
				case "was whole":
					microphone(false, 200)
				default:
					advance(3 * time.Minute)
				}
				s.expect(want...)
			})
		})
	}
}

// A page catches up two packets at a time. Never burst into the provider
// or use arrival time to answer a newer question with older words.
func TestTalkRestoresBrowserAudioAtCaptureTime(t *testing.T) {
	for _, before := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			line := &listeningLine{wireConv: newWireConv()}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			up := make(chan voicelink.Up, 32)
			var request *voicelink.Call
			go func() {
				_ = RunRealtime(ctx, line, up, func(m voicelink.Down) error {
					if m.Call != nil {
						request = m.Call
					}
					return nil
				}, TranscriptionOptions{PushToTalk: true})
			}()
			asked := time.Now().Add(-3 * time.Second)
			age := time.Second
			if before {
				age = 5 * time.Second
			}
			for i := range 16 {
				up <- voicelink.Up{Audio: audio.Bytes(slices.Repeat([]int16{int16(7000 + i)}, audio.FrameSamples)), Age: age - time.Duration(i)*audio.FrameDuration}
			}
			up <- voicelink.Up{Commit: true}
			synctest.Wait()
			if heard, _ := line.received(); len(heard) != 0 {
				t.Fatal("recovery burst into the provider")
			}
			for i := range 16 {
				advance(audio.FrameDuration)
				if heard, _ := line.received(); len(heard) != (i+1)*audio.FrameSamples || heard[i*audio.FrameSamples] != int16(7000+i) {
					t.Fatalf("frame %d: %d samples", i, len(heard))
				}
			}
			advance(audio.FrameDuration)
			if _, commits := line.received(); commits != 1 {
				t.Fatalf("commits %d", commits)
			}
			line.events <- Event{Kind: EventHeard, Final: true, Replace: true, Text: "Please use the second choice."}
			line.events <- Event{Kind: EventCall, Name: prompt.VoiceDelegateTool, CallID: "answer"}
			advance(time.Second)
			if request == nil || request.Ago <= 0 || (request.Ago > time.Since(asked)) != before {
				t.Fatalf("before %v: wrong age at the permission boundary: %+v", before, request)
			}
		})
	}
}

func TestRestoredAsideCannotAnswerANewerQuestion(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		before := time.Now()
		advance(time.Second)
		asked := time.Now()
		advance(time.Second)
		after := time.Now()
		advance(time.Second)
		d := dialogue{turns: []utterance{
			{Text: "Earlier words", final: true, recovered: before},
			{Text: "New words", final: true, recovered: after},
		}}
		aside := d.asides(0, 2)
		advance(time.Second)
		m := aside.message()
		if m.Aside != "Earlier words\nNew words" || m.AsideAgo <= time.Since(asked) {
			t.Fatalf("a mixed answer postdates its oldest words: %+v", m)
		}
		d.turns[1].aside = false
		m = d.asides(0, 2).message()
		if m.Aside != "New words" || m.AsideAgo <= 0 || m.AsideAgo >= time.Since(asked) {
			t.Fatalf("a newer answer inherited old speech: %+v", m)
		}
	})
}

// A phone sends the sound of a gap with its age, two frames in each period.
func TestAgedPhoneDelivery(t *testing.T) {
	for _, scenario := range []string{"cut", "new call", "late-prefix", "complete", "overflow", "dual-gap"} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				tr := startTrace(t, TranscriptionOptions{})
				defer tr.stop()
				prefix, tail := "Change the route to", "the old bridge, not the new crossing."
				if scenario == "complete" {
					prefix = "Use the old bridge."
				}
				feed := func(voice bool, age time.Duration) {
					frame := make([]int16, audio.FrameSamples)
					if voice {
						frame = sine(audio.FrameSamples)
					}
					tr.command(voicelink.Up{Audio: audio.Bytes(frame), Age: age})
				}
				quiet := 150
				if scenario == "new call" {
					quiet = 15
				}
				for range quiet {
					feed(false, 0)
					advance(audio.FrameDuration)
				}
				for range 45 {
					feed(true, 0)
					advance(audio.FrameDuration)
				}
				if scenario != "late-prefix" {
					advance(time.Second)
					tr.request("prefix", prefix)
					advance(7 * time.Second)
				} else {
					advance(8 * time.Second)
				}
				tr.expect()
				if scenario == "overflow" {
					advance(24 * time.Second) // the page can no longer keep this turn
					tr.command(voicelink.Up{WordsLost: true})
					for range 350 {
						feed(false, 0)
						advance(audio.FrameDuration)
					}
					tr.expect()
					return
				}
				for i := range 1050 {
					if i == 4 && scenario == "late-prefix" {
						tr.request("prefix", prefix)
					}
					if i == 100 && scenario == "dual-gap" {
						advance(2 * time.Second)
					}
					age := 8*time.Second - time.Duration(i)*audio.FrameDuration/2
					if scenario == "dual-gap" && i >= 100 {
						age += 2 * time.Second
					}
					age = max(0, age)
					feed(scenario != "complete" && i < 65, age)
					if i == 200 && scenario != "complete" {
						tr.expect()
						tr.final("tail", tail)
					}
					if i%2 == 1 {
						advance(audio.FrameDuration)
					}
				}
				for range 300 {
					feed(false, 0)
					advance(audio.FrameDuration)
				}
				if scenario == "complete" {
					tr.expect(prefix)
				} else {
					tr.expect(prefix + "\n" + tail)
				}
			})
		})
	}
}

// A phone lost its connection in "How many minutes are | in three and a half
// hours?". The service asked "Minutes in what span of time?", and the person
// heard that after they had said it.
func TestAnswerToHalfASentenceWaits(t *testing.T) {
	const half, rest, stale, answer = "How many minutes are", "in three and a half hours?", "Minutes in what span of time?", "Two hundred ten."
	for _, name := range []string{"goes on", "goes on early", "was whole", "rest is lost"} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var saved []voicelink.Line
				s := startTrace(t, TranscriptionOptions{Record: func(_ context.Context, lines []voicelink.Line, _ string) error {
					saved = append(saved, lines...)
					return nil
				}})
				defer s.stop()
				// The service sends silence too while nobody speaks.
				run := func(n int, mic, service []int16) {
					for range n {
						if mic != nil {
							s.command(voicelink.Up{Audio: audio.Bytes(mic)})
						}
						s.event(Event{Kind: EventAudio, Audio: service})
						advance(audio.FrameDuration)
					}
				}
				say := func(words string, mic []int16) {
					s.event(Event{Kind: EventSaid, Text: words})
					run(75, mic, sine(480))
					s.event(Event{Kind: EventSaid, Text: words, Final: true, Replace: true})
					s.event(Event{Kind: EventReplyDone})
				}
				silence := make([]int16, 480)
				run(150, silence, silence)
				run(60, sine(480), silence)
				run(40, nil, silence)
				s.final("", half)
				before := s.frames
				if name == "goes on early" { // in the middle of the answer
					s.event(Event{Kind: EventSaid, Text: stale})
					run(20, nil, sine(480))
				} else {
					say(stale, nil)
					run(300, nil, silence)
				}
				if s.frames != before || len(s.spoken) != 0 {
					t.Fatalf("played %d frames and %q while the device was gone", s.frames-before, s.spoken)
				}
				if name == "was whole" {
					run(75, silence, silence)
					run(100, silence, silence)
					if len(saved) != 2 || saved[1].Text != stale || !slices.Contains(s.spoken, stale) {
						t.Fatalf("saved %+v, captions %q", saved, s.spoken)
					}
					return
				}
				if name == "rest is lost" {
					s.command(voicelink.Up{WordsLost: true})
					run(75, silence, silence)
					before = s.frames
					say("Please say that again.", silence)
					run(100, silence, silence)
					if slices.Contains(s.spoken, stale) || !slices.Contains(s.spoken, "Please say that again.") || s.frames-before < 75 {
						t.Fatalf("captions %q, %d frames", s.spoken, s.frames-before)
					}
					return
				}
				if name == "goes on early" {
					run(20, sine(480), sine(480))
				}
				run(40, sine(480), silence)
				s.partial("", rest)
				run(40, silence, silence)
				s.final("", rest)
				before = s.frames
				say(answer, silence)
				run(100, silence, silence)
				want := []voicelink.Line{{Text: half + " " + rest}, {Assistant: true, Text: answer}}
				if !slices.Equal(saved, want) || slices.Contains(s.spoken, stale) || s.frames-before < 75 {
					t.Fatalf("saved %+v, captions %q, %d frames", saved, s.spoken, s.frames-before)
				}
			})
		})
	}
}
