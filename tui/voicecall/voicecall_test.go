package voicecall

import (
	"bytes"
	"context"
	"io"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"crude/internal/audio"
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
		Spoke:   func(s Spoken) { spoke <- s.Text },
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
	link.down <- voicelink.Down{Heard: &voicelink.Text{Text: "open the readme", Replace: true, Final: true, ItemID: "turn-1"}, Call: &voicelink.Call{Request: "open the readme"}}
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

// The turns before the current words tell who they are for.
func TestStatusKeepsTheTurnsBefore(t *testing.T) {
	link := &fakeLink{down: make(chan voicelink.Down, 16)}
	var mu sync.Mutex
	var last Status
	call, err := Start(t.Context(), host{link}, Options{
		Start:   voicelink.Start{Activity: voicelink.ActivityConverse},
		Devices: func(audiodevice.Mode) (audiodevice.Backend, error) { return &quiet{}, nil },
		Update:  func(s Status) { mu.Lock(); last = s; mu.Unlock() },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer call.Stop()
	link.down <- voicelink.Down{Ready: &voicelink.Ready{Engine: voicelink.EngineRealtime, Speaks: true}}
	for _, text := range []voicelink.Text{
		{Text: "One", Final: true}, {Text: " Hel"}, {Text: "lo"}, {Text: "Hello", Final: true, Replace: true},
		{Text: "", Final: true}, {Text: "Yes, this\nis him", Final: true}, {Text: "Bye", Final: true}, {Text: "So,"}, {Text: " next"},
	} {
		link.down <- voicelink.Down{Heard: &text}
	}
	until(t, "the turns", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return last.Heard == "So, next" && last.Earlier == "Hello\nYes, this is him\nBye"
	})
}

func TestRealtimeAnswersTheCall(t *testing.T) {
	link := &fakeLink{down: make(chan voicelink.Down, 16)}
	spoke := make(chan string, 4)
	call, err := Start(t.Context(), host{link}, Options{
		Start:   voicelink.Start{Activity: voicelink.ActivityConverse},
		Devices: func(audiodevice.Mode) (audiodevice.Backend, error) { return &quiet{}, nil },
		Spoke:   func(s Spoken) { spoke <- s.CallID + ":" + s.Text },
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
	until(t, "the messages arrive", func() bool {
		control = nil
		for _, m := range link.sent() {
			if len(m.Audio) == 0 {
				control = append(control, m)
			}
		}
		return len(control) == 2
	})
	if len(control) != 2 || control[0].Tell != "running go test" || control[1].CallID != "c1" || control[1].Output != "All tests pass." {
		t.Fatalf("sent %+v", control)
	}
}

func TestVoiceStopRejectsLateReady(t *testing.T) {
	link := &fakeLink{down: make(chan voicelink.Down)}
	var opened atomic.Int32
	c, err := Start(t.Context(), host{link}, Options{Start: voicelink.Start{Activity: voicelink.ActivityTranscribe}, Devices: func(audiodevice.Mode) (audiodevice.Backend, error) { opened.Add(1); return &quiet{}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	c.Stop()
	was := opened.Load()
	close(link.down)
	_ = c.handle(voicelink.Down{Ready: &voicelink.Ready{}})
	if opened.Load() != was {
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

// loud is a device whose microphone hears a loud room all the time.
type loud struct{ quiet }

func (l *loud) CancelsEcho() bool { return true }
func (l *loud) Start(process func(out, in []int16), _ func(error)) error {
	l.stop = make(chan struct{})
	go func() {
		out, in := make([]int16, 480), make([]int16, 480)
		for i := range in {
			in[i] = int16(8000 * (1 - 2*(i%2)))
		}
		for {
			select {
			case <-l.stop:
				return
			case <-time.After(5 * time.Millisecond):
				process(out, in)
			}
		}
	}()
	return nil
}

// Push to talk recorded the reply from the speakers into the person's next
// turn, and nothing said whose turn it was.
func TestPushToTalkTakesTurns(t *testing.T) {
	link := &fakeLink{down: make(chan voicelink.Down, 16)}
	states := make(chan Status, 64)
	call, err := Start(t.Context(), host{link}, Options{
		Start:   voicelink.Start{Activity: voicelink.ActivityConverse, PushToTalk: true},
		Devices: func(audiodevice.Mode) (audiodevice.Backend, error) { return &loud{}, nil },
		Spoke:   func(Spoken) {},
		Update:  func(s Status) { states <- s },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer call.Stop()
	until := func(what string, ok func(Status) bool) {
		t.Helper()
		for deadline := time.After(3 * time.Second); ; {
			select {
			case s := <-states:
				if ok(s) {
					return
				}
			case <-deadline:
				t.Fatalf("never reached: %s", what)
			}
		}
	}
	sent := func() (frames int) {
		for _, m := range link.sent() {
			if len(m.Audio) > 0 {
				frames++
			}
		}
		return frames
	}
	link.down <- voicelink.Down{Ready: &voicelink.Ready{Engine: voicelink.EngineRelay, Speaks: true}}
	until("the person's first turn", func(s Status) bool { return s.Turn })
	for deadline := time.Now().Add(3 * time.Second); sent() == 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the open microphone sent nothing")
		}
	}
	call.EndTurn()
	until("the sent turn", func(s Status) bool { return !s.Turn && s.State == voicelink.StateTranscribing })
	before := sent()
	link.down <- voicelink.Down{Heard: &voicelink.Text{Text: "run the tests", Replace: true, Final: true}, Call: &voicelink.Call{Request: "run the tests"}, State: voicelink.StateListening}
	link.down <- voicelink.Down{Audio: make([]byte, 9600), State: voicelink.StateSpeaking}
	until("the reply", func(s Status) bool { return s.State == voicelink.StateSpeaking })
	time.Sleep(60 * time.Millisecond)
	if after := sent(); after > before+1 { // the rest of the last frame
		t.Fatalf("the microphone sent %d frames during the reply", after-before)
	}
	link.down <- voicelink.Down{Spoken: true, State: voicelink.StateListening}
	until("the next turn", func(s Status) bool { return s.Turn })

	time.Sleep(50 * time.Millisecond)
	call.EndTurn()
	until("a turn without words", func(s Status) bool { return !s.Turn })
	link.down <- voicelink.Down{Heard: &voicelink.Text{Replace: true, Final: true}, State: voicelink.StateListening}
	until("another turn, with the reason", func(s Status) bool { return s.Turn && s.Missed })

	time.Sleep(50 * time.Millisecond)
	call.EndTurn()
	until("the second turn", func(s Status) bool { return !s.Turn })
	link.down <- voicelink.Down{Audio: make([]byte, 480000), State: voicelink.StateSpeaking}
	until("the second reply", func(s Status) bool { return s.State == voicelink.StateSpeaking })
	call.TakeTurn() // ten seconds of speech are left
	until("the turn that the person took", func(s Status) bool { return s.Turn })
}

// A closed microphone must not send a turn of silence, which a service can
// transcribe as invented words.
func TestPushToTalkKeepsASilentTurnOpen(t *testing.T) {
	link := &fakeLink{down: make(chan voicelink.Down, 16)}
	notice := make(chan string, 16)
	call, err := Start(t.Context(), host{link}, Options{
		Start:   voicelink.Start{Activity: voicelink.ActivityConverse, PushToTalk: true},
		Devices: func(audiodevice.Mode) (audiodevice.Backend, error) { return &quiet{}, nil },
		Update: func(s Status) {
			if s.Notice != "" {
				notice <- s.Notice
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer call.Stop()
	link.down <- voicelink.Down{Ready: &voicelink.Ready{Engine: voicelink.EngineRelay, Speaks: true}}
	for turn := 0; turn < audio.LinkRate; { // a second of silence
		time.Sleep(20 * time.Millisecond)
		call.mu.Lock()
		turn = call.length
		call.mu.Unlock()
	}
	call.EndTurn()
	select {
	case <-notice:
	case <-time.After(3 * time.Second):
		t.Fatal("the person was not told that the microphone is silent")
	}
	for _, m := range link.sent() {
		if m.Commit {
			t.Fatal("a silent turn was sent")
		}
	}
}

// slowLink takes its time for each message.
type slowLink struct {
	fakeLink
	wait time.Duration
}

func newSlowLink(wait time.Duration) *slowLink {
	link := &slowLink{wait: wait}
	link.down = make(chan voicelink.Down, 16)
	return link
}

func (l *slowLink) Send(m voicelink.Up) error {
	time.Sleep(l.wait)
	return l.fakeLink.Send(m)
}

type slowHost struct{ link *slowLink }

func (h slowHost) OpenVoice(context.Context, voicelink.Start) (voicelink.Link, error) {
	return h.link, nil
}

// step is a device that hears only what the test feeds it.
type step struct{ process func(out, in []int16) }

func (s *step) Start(process func(out, in []int16), _ func(error)) error {
	s.process = process
	return nil
}
func (s *step) Close() error      { return nil }
func (s *step) CancelsEcho() bool { return true }

func manualCall(t *testing.T, link *slowLink, engine string) (*Call, *step) {
	t.Helper()
	device := &step{}
	call, err := Start(t.Context(), slowHost{link}, Options{
		Start:   voicelink.Start{Activity: voicelink.ActivityConverse, PushToTalk: true},
		Devices: func(audiodevice.Mode) (audiodevice.Backend, error) { return device, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(call.Stop)
	link.down <- voicelink.Down{Ready: &voicelink.Ready{Engine: engine, Account: "Yek", Speaks: true}}
	until(t, "the turn opens", func() bool { return state(call).Turn })
	return call, device
}

func state(c *Call) Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.status
}

func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(3 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("timeout: %s", what)
		}
	}
}

func tone(n int) []int16 {
	out := make([]int16, n)
	for i := range out {
		out[i] = int16(8000 * (1 - 2*(i/40%2)))
	}
	return out
}

// Every sound of a turn reaches the core before the end of the turn, also the
// last piece that fills no frame.
func TestTurnEndsAfterItsLastSound(t *testing.T) {
	link := newSlowLink(5 * time.Millisecond)
	call, device := manualCall(t, link, voicelink.EngineRelay)
	const samples = 10*audio.FrameSamples + 7
	device.process(make([]int16, samples), tone(samples))
	until(t, "the microphone arrives", func() bool { call.mu.Lock(); defer call.mu.Unlock(); return call.length == samples })
	call.EndTurn()
	until(t, "the turn ends", func() bool { sent := link.sent(); return len(sent) > 0 && sent[len(sent)-1].Commit })
	time.Sleep(20 * time.Millisecond)
	bytes, sent := 0, link.sent()
	for i, m := range sent {
		bytes += len(m.Audio)
		if m.Commit != (i == len(sent)-1) {
			t.Errorf("message %d of %d: commit %v", i, len(sent), m.Commit)
		}
	}
	if bytes != 2*samples {
		t.Errorf("%d bytes arrived, want %d", bytes, 2*samples)
	}
}

// After the person takes the turn, the end of the old reply must neither
// sound nor close their microphone. A later reply still speaks.
func TestLateSoundOfAnInterruptedReply(t *testing.T) {
	link := newSlowLink(0)
	call, device := manualCall(t, link, voicelink.EngineRealtime)
	device.process(make([]int16, audio.FrameSamples), tone(audio.FrameSamples))
	until(t, "the microphone arrives", func() bool { call.mu.Lock(); defer call.mu.Unlock(); return call.length > 0 })
	call.EndTurn()
	speech := voicelink.Down{Audio: audio.Bytes(tone(audio.FrameSamples)), State: voicelink.StateSpeaking}
	link.down <- speech
	until(t, "the reply speaks", func() bool { return state(call).State == voicelink.StateSpeaking })
	call.TakeTurn()
	link.down <- speech
	link.down <- voicelink.Down{Notice: "seen"}
	until(t, "the late sound", func() bool { return state(call).Notice == "seen" })
	if s := state(call); !s.Turn || s.State != voicelink.StateListening {
		t.Errorf("the late sound changed the turn: %+v", s)
	}
	// A slow connection can deliver more of it much later.
	call.mu.Lock()
	call.stale = time.Now().Add(-time.Minute)
	call.mu.Unlock()
	link.down <- speech
	link.down <- voicelink.Down{Notice: "seen again"}
	until(t, "the later sound", func() bool { return state(call).Notice == "seen again" })
	if s := state(call); !s.Turn || s.State != voicelink.StateListening {
		t.Errorf("the later sound changed the turn: %+v", s)
	}
	call.Replied("", "The tests pass.")
	link.down <- speech
	until(t, "the next reply speaks", func() bool { return state(call).State == voicelink.StateSpeaking })
}

// The voice says "I check that" and hands the request over at the same time.
// It is one reply: its played sound counts from the first word, and the words
// of the next reply do not join it.
func TestAHandoffDoesNotSplitTheReply(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		link := &fakeLink{down: make(chan voicelink.Down, 8)}
		device := &step{}
		call, err := Start(t.Context(), host{link}, Options{Start: voicelink.Start{Activity: voicelink.ActivityConverse}, Spoke: func(Spoken) {}, Devices: func(audiodevice.Mode) (audiodevice.Backend, error) { return device, nil }})
		if err != nil {
			t.Fatal(err)
		}
		defer call.Stop()
		defer close(link.down)
		send := func(m voicelink.Down) { link.down <- m; synctest.Wait() }
		send(voicelink.Down{Ready: &voicelink.Ready{Engine: voicelink.EngineRealtime, Account: "Fixture", Speaks: true}})
		device.process(make([]int16, len(yourTurn)), nil) // consume only the opening cue
		play := func() {
			send(voicelink.Down{Audio: audio.Bytes(tone(audio.FrameSamples)), State: voicelink.StateSpeaking})
			device.process(make([]int16, audio.FrameSamples), nil)
		}
		for range 2 { // the second reply counts from zero again
			send(voicelink.Down{Said: &voicelink.Text{Text: "I check"}})
			play()
			play()
			send(voicelink.Down{Call: &voicelink.Call{CallID: "1", Request: "Check it."}, State: voicelink.StateThinking})
			play()
			send(voicelink.Down{Interrupted: true, State: voicelink.StateHearing})
			if said := state(call).Said; said != "I check" {
				t.Errorf("the caption is %q", said)
			}
		}
		sent := slices.DeleteFunc(link.sent(), func(m voicelink.Up) bool { return !m.Cancel })
		want := (3 * audio.FrameDuration).Milliseconds()
		if len(sent) != 2 || sent[0].PlayedMS != want || sent[1].PlayedMS != want {
			t.Fatalf("the service hears %+v, want %d ms each time", sent, want)
		}
	})
}

// An open microphone has an end: the turn is sent, or, when nobody spoke, the
// conversation stops.
func TestOpenTurnHasALimit(t *testing.T) {
	before := longestTurn
	longestTurn = 400 * time.Millisecond
	defer func() { longestTurn = before }()
	quietFrame := make([]int16, audio.FrameSamples)
	link := newSlowLink(0)
	call, device := manualCall(t, link, voicelink.EngineRelay)
	for i := range 25 {
		in := quietFrame
		if i > 8 {
			in = tone(audio.FrameSamples)
		}
		device.process(make([]int16, audio.FrameSamples), in)
	}
	until(t, "the turn is sent", func() bool { return !state(call).Turn && state(call).Notice != "" })
	call, device = manualCall(t, newSlowLink(0), voicelink.EngineRelay)
	for range 25 {
		device.process(make([]int16, audio.FrameSamples), quietFrame)
	}
	until(t, "the conversation stops", func() bool { return state(call).Ended && state(call).Err != nil })
}

// The server can finish before the speaker has played its final syllable.
// A realtime stream can also keep sending silence after that syllable.
func TestManualTurnWaitsForSpeechNotSilence(t *testing.T) {
	for _, engine := range []string{voicelink.EngineRelay, voicelink.EngineRealtime} {
		t.Run(engine, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				link := newSlowLink(0)
				call, device := manualCall(t, link, engine)
				defer close(link.down)
				device.process(make([]int16, len(yourTurn)), tone(audio.FrameSamples))
				synctest.Wait()
				call.EndTurn()
				device.process(make([]int16, len(turnSent)), nil)
				tail := tone(3 * audio.FrameSamples)
				link.down <- voicelink.Down{Audio: audio.Bytes(tail), State: voicelink.StateSpeaking}
				link.down <- voicelink.Down{Spoken: engine == voicelink.EngineRelay, State: voicelink.StateListening}
				synctest.Wait()
				if state(call).Turn {
					t.Fatal("microphone reopened with 60 ms of speech still queued")
				}
				link.down <- voicelink.Down{Audio: make([]byte, 20*audio.FrameSamples)}
				synctest.Wait()
				device.process(make([]int16, len(tail)), tail)
				until(t, "turn after the last spoken sample", func() bool { return state(call).Turn })
				synctest.Wait()
				if got := len(link.sent()); got != 2 {
					t.Fatalf("got %d upstream messages, want only the first frame and its commit", got)
				}
			})
		})
	}
}

// A busy cleaner can deliver the previous turn's microphone after the
// person takes the turn back. It must not be sent as new speech.
func TestManualTurnRejectsCaptureBacklog(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		link := newSlowLink(0)
		call, device := manualCall(t, link, voicelink.EngineRelay)
		defer close(link.down)
		hold := make(chan struct{})
		started := make(chan struct{})
		synctest.Wait()
		call.options.Update = func(s Status) {
			if s.Open && s.Turn {
				select {
				case <-started:
				default:
					close(started)
					<-hold
				}
			}
		}
		device.process(make([]int16, len(yourTurn)), tone(audio.FrameSamples))
		<-started
		call.EndTurn()
		link.down <- voicelink.Down{Audio: audio.Bytes(tone(audio.FrameSamples)), State: voicelink.StateSpeaking}
		synctest.Wait()
		device.process(make([]int16, len(turnSent)+audio.FrameSamples), tone(audio.FrameSamples))
		call.TakeTurn()
		close(hold)
		synctest.Wait()
		if !state(call).Turn {
			t.Fatal("the person did not get the turn")
		}
		sent := link.sent()
		for _, m := range sent[2:] {
			if len(m.Audio) > 0 {
				t.Fatal("sent the reply's microphone backlog as the next turn")
			}
		}
		device.process(make([]int16, audio.FrameSamples), tone(audio.FrameSamples))
		synctest.Wait()
		if len(link.sent()) != len(sent)+1 {
			t.Fatal("did not send the person's new speech")
		}
	})
}

func TestManualTurnDoesNotCommitResidualNoise(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		link := newSlowLink(0)
		call, device := manualCall(t, link, voicelink.EngineRelay)
		defer close(link.down)
		noise := tone(audio.FrameSamples)
		for i := range noise {
			noise[i] /= 320
		} // -62 dBFS: above digital silence but below speech.
		for range 30 {
			device.process(make([]int16, len(noise)), noise)
		}
		synctest.Wait()
		call.EndTurn()
		synctest.Wait()
		if !state(call).Turn {
			t.Fatal("sent a turn with only echo-canceller noise")
		}
		for _, m := range link.sent() {
			if m.Commit {
				t.Fatal("committed noise for transcription")
			}
		}
		device.process(make([]int16, audio.FrameSamples), tone(audio.FrameSamples))
		synctest.Wait()
		call.EndTurn()
		synctest.Wait()
		if state(call).Turn {
			t.Fatal("could not send a real answer after noise")
		}
	})
}

// A live model or voice.say can speak before the person presses Send.
// The reply cannot share the open turn or erase the person's first words.
func TestManualTurnPausesForUnsolicitedSpeech(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		link := newSlowLink(0)
		call, device := manualCall(t, link, voicelink.EngineRelay)
		defer close(link.down)
		first := tone(audio.FrameSamples + 17)
		device.process(make([]int16, len(yourTurn)), first)
		synctest.Wait()
		reply := tone(5 * audio.FrameSamples)
		link.down <- voicelink.Down{Audio: audio.Bytes(reply), State: voicelink.StateSpeaking}
		synctest.Wait()
		if state(call).Turn {
			t.Fatal("kept recording after a reply started")
		}
		device.process(make([]int16, len(reply)), reply)
		synctest.Wait()
		link.down <- voicelink.Down{Spoken: true, State: voicelink.StateListening}
		synctest.Wait()
		if !state(call).Turn {
			t.Fatal("did not return the turn")
		}
		last := tone(audio.FrameSamples)
		device.process(make([]int16, len(yourTurn)), last)
		synctest.Wait()
		call.EndTurn()
		synctest.Wait()
		var got []byte
		for _, m := range link.sent() {
			got = append(got, m.Audio...)
		}
		if !bytes.Equal(got, audio.Bytes(append(first, last...))) {
			t.Fatalf("received %d samples, want both parts of the person's turn and no reply", len(got)/2)
		}
	})
}

// A device callback can finish while the echo cleaner is still delivering
// the previous frame. Pressing Send must include both, but not a later frame.
func TestSendDuringCaptureBacklog(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		link := newSlowLink(0)
		c, device := manualCall(t, link, voicelink.EngineRelay)
		defer close(link.down)
		started, hold := make(chan struct{}), make(chan struct{})
		synctest.Wait()
		c.options.Update = func(s Status) {
			if s.Open && s.Turn {
				select {
				case <-started:
				default:
					close(started)
					<-hold
				}
			}
		}
		device.process(make([]int16, len(yourTurn)), tone(audio.FrameSamples))
		<-started
		device.process(nil, tone(audio.FrameSamples+17))
		c.EndTurn()
		device.process(nil, tone(audio.FrameSamples))
		close(hold)
		synctest.Wait()
		n, commits := 0, 0
		for _, m := range link.sent() {
			if commits > 0 {
				t.Fatal("audio sent after commit")
			}
			n += len(m.Audio) / 2
			if m.Commit {
				commits++
			}
		}
		if n != 2*audio.FrameSamples+17 || commits != 1 {
			t.Fatalf("Send delivered %d samples and %d commits", n, commits)
		}
	})
}

func TestTentativeSpeechHoldsButDoesNotEraseSound(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		link := &fakeLink{down: make(chan voicelink.Down, 8)}
		device := &step{}
		call, err := Start(t.Context(), host{link}, Options{Start: voicelink.Start{Activity: voicelink.ActivityConverse}, Devices: func(audiodevice.Mode) (audiodevice.Backend, error) { return device, nil }})
		if err != nil {
			t.Fatal(err)
		}
		defer call.Stop()
		defer close(link.down)
		send := func(m voicelink.Down) { link.down <- m; synctest.Wait() }
		send(voicelink.Down{Ready: &voicelink.Ready{Engine: voicelink.EngineRealtime, Account: "Fixture", Speaks: true}})
		device.process(make([]int16, len(yourTurn)), nil) // consume only the opening cue
		frame := tone(audio.FrameSamples)
		read := func() []int16 { out := make([]int16, len(frame)); device.process(out, nil); return out }
		for _, confirmed := range []bool{false, true} {
			send(voicelink.Down{State: voicelink.StateListening})
			send(voicelink.Down{Audio: audio.Bytes(frame), State: voicelink.StateSpeaking})
			send(voicelink.Down{State: voicelink.StateHearing})
			if audio.Level(read()) > audio.AudibleLevel {
				t.Fatal("kept speaking over the microphone")
			}
			if confirmed {
				send(voicelink.Down{Interrupted: true, State: voicelink.StateHearing})
			}
			send(voicelink.Down{State: voicelink.StateSpeaking})
			if got := read(); confirmed && audio.Level(got) > audio.AudibleLevel || !confirmed && !bytes.Equal(audio.Bytes(got), audio.Bytes(frame)) {
				t.Fatal("played stale audio or lost held syllables", confirmed)
			}
		}
		if sent := link.sent(); len(sent) != 1 || !sent[0].Cancel || sent[0].PlayedMS != 0 {
			t.Fatalf("an earlier sound counted toward a reply that never played: %+v", sent)
		}
	})
}

// The person said goodbye. The microphone closes at once, the voice ends its
// own goodbye, and no silent call stays open.
func TestLeaveEndsAfterTheFarewell(t *testing.T) {
	for _, tc := range []struct {
		name     string
		before   int // frames of the farewell that arrived before
		after    int // frames that arrive 300 ms later
		from, to time.Duration
	}{
		{"silent voice", 0, 0, farewellStart, farewellStart + 200*time.Millisecond},
		{"farewell is over", 5, 0, 0, farewellPause + 300*time.Millisecond},
		{"farewell comes", 0, 40, 1500 * time.Millisecond, 1900 * time.Millisecond},
		{"voice never stops", 0, 1000, farewellMost, farewellMost + 200*time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				link := &fakeLink{down: make(chan voicelink.Down, 2048)}
				device := &step{}
				var ended atomic.Bool
				call, err := Start(t.Context(), host{link}, Options{
					Start:   voicelink.Start{Activity: voicelink.ActivityConverse},
					Devices: func(audiodevice.Mode) (audiodevice.Backend, error) { return device, nil },
					Update:  func(s Status) { ended.Store(s.Ended) },
				})
				if err != nil {
					t.Fatal(err)
				}
				defer close(link.down)
				link.down <- voicelink.Down{Ready: &voicelink.Ready{Engine: voicelink.EngineRealtime, Account: "Fixture", Speaks: true}}
				synctest.Wait()
				frame := tone(audio.FrameSamples)
				play := func(n int) {
					for range n {
						link.down <- voicelink.Down{Audio: audio.Bytes(frame), State: voicelink.StateSpeaking}
					}
					synctest.Wait()
				}
				play(tc.before)
				device.process(make([]int16, 20*audio.FrameSamples), nil) // the speaker plays it
				time.Sleep(100 * time.Millisecond)
				call.Leave(tc.before > 0)
				at := time.Now()
				device.process(make([]int16, len(frame)), frame)
				synctest.Wait()
				if s := state(call); s.State != voicelink.StateLeaving || s.Turn {
					t.Fatalf("the microphone stays open: %+v", s)
				}
				if slices.ContainsFunc(link.sent(), func(m voicelink.Up) bool { return len(m.Audio) > 0 }) {
					t.Fatal("the call still sends the microphone")
				}
				for !ended.Load() && time.Since(at) < 5*time.Second {
					if tc.after > 0 && time.Since(at) == 300*time.Millisecond {
						play(tc.after)
					}
					device.process(make([]int16, audio.FrameSamples/2), nil)
					time.Sleep(10 * time.Millisecond)
					synctest.Wait()
				}
				if took := time.Since(at); took < tc.from || took > tc.to {
					t.Errorf("the call ended after %v, want %v to %v", took, tc.from, tc.to)
				}
				if s := state(call); s.Err != nil || !s.Ended {
					t.Errorf("status %+v", s)
				}
			})
		})
	}
}

// Gemini ends a reply without its final text. The screen then showed all the
// replies of the call as one.
func TestAnEmptyFinalCaptionKeepsTheWords(t *testing.T) {
	words, done := merge("", true, voicelink.Text{Text: "Run the"})
	words, done = merge(words, done, voicelink.Text{Text: " script"})
	words, done = merge(words, done, voicelink.Text{Final: true, Replace: true})
	if words != "Run the script" || !done {
		t.Fatalf("%q %t", words, done)
	}
	if words, _ = merge(words, done, voicelink.Text{Final: true, Replace: true}); words != "" {
		t.Errorf("a turn without words shows the old ones: %q", words)
	}
}

func TestEachReplyStartsItsOwnText(t *testing.T) {
	link := &fakeLink{down: make(chan voicelink.Down, 16)}
	defer close(link.down)
	var said atomic.Value
	call, err := Start(t.Context(), host{link}, Options{
		Start:   voicelink.Start{Activity: voicelink.ActivityConverse},
		Devices: func(audiodevice.Mode) (audiodevice.Backend, error) { return &step{}, nil },
		Update:  func(s Status) { said.Store(s.Said) },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer call.Stop()
	link.down <- voicelink.Down{Ready: &voicelink.Ready{Engine: voicelink.EngineRealtime, Account: "Fixture", Speaks: true}}
	for _, m := range []voicelink.Down{
		{Said: &voicelink.Text{Text: "Tokyo"}}, {Said: &voicelink.Text{Text: "."}}, {State: voicelink.StateListening},
		{Heard: &voicelink.Text{Text: "And the seasons?", Final: true}}, {Said: &voicelink.Text{Text: "Four"}}, {Said: &voicelink.Text{Text: "."}},
	} {
		link.down <- m
	}
	until(t, "the second reply alone", func() bool { text, _ := said.Load().(string); return text == "Four." })
}
