package voicecall

import (
	"context"
	"io"
	"sync"
	"testing"
	"time"

	"crude/internal/audiodevice"
	"crude/types/voicelink"
)

type fakeLink struct {
	down chan voicelink.Down
	mu   sync.Mutex
	up   []voicelink.Up
}

func (l *fakeLink) Send(m voicelink.Up) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.up = append(l.up, m)
	return nil
}

func (l *fakeLink) Recv() (voicelink.Down, error) {
	m, ok := <-l.down
	if !ok {
		return voicelink.Down{}, io.EOF
	}
	return m, nil
}

func (l *fakeLink) Close() error { return nil }

func (l *fakeLink) sent() []voicelink.Up {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]voicelink.Up(nil), l.up...)
}

type host struct{ link *fakeLink }

func (h host) OpenVoice(context.Context, voicelink.Start) (voicelink.Link, error) { return h.link, nil }

// quiet is a device that plays into nothing and hears silence.
type quiet struct{ stop chan struct{} }

func (q *quiet) Start(process func(out, in []int16), _ func(error)) error {
	q.stop = make(chan struct{})
	go func() {
		out, in := make([]int16, 240), make([]int16, 240)
		for {
			select {
			case <-q.stop:
				return
			case <-time.After(10 * time.Millisecond):
				process(out, in)
			}
		}
	}()
	return nil
}

func (q *quiet) Close() error { close(q.stop); return nil }

func TestRelayConversation(t *testing.T) {
	link := &fakeLink{down: make(chan voicelink.Down, 16)}
	spoke := make(chan string, 4)
	ended := make(chan Status, 1)
	call, err := Start(t.Context(), host{link}, Options{
		Start:   voicelink.Start{Activity: voicelink.ActivityConverse},
		Devices: func(audiodevice.Mode) (audiodevice.Backend, error) { return &quiet{}, nil },
		Spoke:   func(text, _ string) { spoke <- text },
		Update: func(s Status) {
			if s.Ended {
				ended <- s
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	link.down <- voicelink.Down{Ready: &voicelink.Ready{Engine: voicelink.EngineRelay, Speaks: true}}
	link.down <- voicelink.Down{Heard: &voicelink.Text{Text: "open the", ItemID: "turn-1"}}
	link.down <- voicelink.Down{Heard: &voicelink.Text{Text: "open the readme", Replace: true, Final: true, ItemID: "turn-1"}}
	if got := <-spoke; got != "open the readme" {
		t.Fatalf("spoke %q", got)
	}
	call.Speak("It has three parts. ")
	link.down <- voicelink.Down{Audio: make([]byte, 9600)}
	link.down <- voicelink.Down{Interrupted: true}
	time.Sleep(50 * time.Millisecond)
	call.Speak("This part is dropped.")
	call.Replied("", "")
	close(link.down)
	if s := <-ended; s.Err != nil {
		t.Fatalf("ended with %v", s.Err)
	}
	var texts []string
	for _, m := range link.sent() {
		if m.Text != "" {
			texts = append(texts, m.Text)
		}
		if m.Flush {
			t.Fatal("an interrupted reply was flushed")
		}
	}
	if len(texts) != 1 {
		t.Fatalf("sent reply text %q, want only the part before the interruption", texts)
	}
}

func TestRealtimeAnswersTheCall(t *testing.T) {
	link := &fakeLink{down: make(chan voicelink.Down, 16)}
	spoke := make(chan string, 4)
	call, err := Start(t.Context(), host{link}, Options{
		Start:   voicelink.Start{Activity: voicelink.ActivityConverse},
		Devices: func(audiodevice.Mode) (audiodevice.Backend, error) { return &quiet{}, nil },
		Spoke:   func(text, id string) { spoke <- id + ":" + text },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer call.Stop()
	link.down <- voicelink.Down{Ready: &voicelink.Ready{Engine: voicelink.EngineRealtime, Speaks: true}}
	link.down <- voicelink.Down{Call: &voicelink.Call{CallID: "c1", Request: "run the tests"}}
	if got := <-spoke; got != "c1:run the tests" {
		t.Fatalf("spoke %q", got)
	}
	call.Progress("running go test")
	call.Replied("c1", "All tests pass.")
	var control []voicelink.Up
	for _, m := range link.sent() {
		if len(m.Audio) == 0 {
			control = append(control, m)
		}
	}
	if len(control) != 2 || control[0].Tell != "running go test" || control[1].CallID != "c1" || control[1].Output != "All tests pass." {
		t.Fatalf("sent %+v", control)
	}
}

func TestVoiceStopRejectsLateReady(t *testing.T) {
	link := &fakeLink{down: make(chan voicelink.Down)}
	opened := false
	c, err := Start(t.Context(), host{link}, Options{Start: voicelink.Start{Activity: voicelink.ActivityTranscribe}, Devices: func(audiodevice.Mode) (audiodevice.Backend, error) { opened = true; return &quiet{}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	c.Stop()
	close(link.down)
	_ = c.handle(voicelink.Down{Ready: &voicelink.Ready{}})
	if opened {
		_ = c.device.Close()
		t.Fatal("a late Ready opened a stopped microphone")
	}
}

func TestVoiceReadAloudEndsAfterPlayback(t *testing.T) {
	link := &fakeLink{down: make(chan voicelink.Down, 4)}
	ended := make(chan Status, 1)
	q := &quiet{}
	call, err := Start(t.Context(), host{link}, Options{Start: voicelink.Start{Activity: voicelink.ActivitySpeak}, Devices: func(mode audiodevice.Mode) (audiodevice.Backend, error) {
		if mode != audiodevice.Playback {
			t.Error("read opened a microphone")
		}
		return q, nil
	}, Update: func(s Status) {
		if s.Ended {
			ended <- s
		}
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer call.Stop()
	defer close(link.down)
	link.down <- voicelink.Down{Ready: &voicelink.Ready{}}
	link.down <- voicelink.Down{Audio: make([]byte, 4800)}
	link.down <- voicelink.Down{Spoken: true}
	select {
	case s := <-ended:
		if s.Err != nil || call.device.Pending() != 0 {
			t.Fatal("playback was cut short", s.Err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Reading aloud never ended")
	}
}
