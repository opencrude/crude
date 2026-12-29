package voice

import (
	"context"
	"slices"
	"strings"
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
	heard   []int16
	commits int
}

func (l *listeningLine) Append(samples []int16) error {
	l.heard = append(l.heard, samples...)
	return nil
}
func (l *listeningLine) Commit() error { l.commits++; return nil }

func TestTalkCrossesLoss(t *testing.T) {
	for _, name := range []string{"still-talking", "manual-send-offline", "silent", "too-long", "second-loss", "empty-final", "manual-early-final", "late-final", "late-in-pause", "same-request"} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				first := newWireConv()
				third := &listeningLine{wireConv: newWireConv()}
				attempts := 0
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
					attempts++
					if attempts == 1 {
						return second, nil
					}
					return third, nil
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
					advance(time.Second)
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
				if name == "silent" || name == "too-long" {
					if slices.ContainsFunc(second.heard, func(x int16) bool { return x != 0 }) || len(requests) > 1 || len(clips) > 1 {
						t.Fatal("repeated speech or a truncated command")
					}
					said := strings.Join(second.log(), " ")
					if (name == "silent") != (said == "" && len(notices) == 0) || name == "too-long" && !strings.Contains(said, prompt.VoiceWordsLost) {
						t.Fatalf("unexpected loss report: %q, %q", said, notices)
					}
					return
				}
				var got []int16
				for i := 0; i < len(second.heard); i += audio.FrameSamples {
					if second.heard[i] != 0 {
						got = append(got, second.heard[i])
					}
				}
				want := append(slices.Repeat([]int16{7000}, 20), slices.Repeat([]int16{8000}, 25)...)
				if name == "still-talking" {
					want = append(want, slices.Repeat([]int16{9000}, 10)...)
				}
				if !slices.Equal(got, want) {
					t.Fatalf("restored %d/%d frames, or out of order: %v", len(got), len(want), got)
				}
				if manual && second.commits != 1 {
					t.Errorf("sent %d turn ends", second.commits)
				}
				finish(second.wireConv, "This is the next task.")
				speak(0, 50)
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
				for i := 0; i < len(line.heard); i += audio.FrameSamples {
					if line.heard[i] == 7000 {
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
	for name, want := range map[string]string{"goes on": half + "\n" + rest, "was whole": half, "device gone": half} {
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
				advance(time.Second)
				s.event(Event{Kind: EventHeard, Text: half, Final: true})
				s.delegate("early")
				advance(7 * time.Second)
				s.expect()
				switch name {
				case "goes on":
					microphone(true, 60)
					s.event(Event{Kind: EventHeard, Text: rest, Final: true})
					microphone(false, 200)
				case "was whole":
					microphone(false, 200)
				default:
					advance(micLimit)
				}
				s.expect(want)
			})
		})
	}
}
