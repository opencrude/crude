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
