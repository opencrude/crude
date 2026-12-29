package audiodevice

import (
	"sync"
	"testing"
	"time"

	"crude/internal/audio"
)

// loopback is a device whose microphone hears the speakers.
type loopback struct {
	process func(out, in []int16)
	stop    chan struct{}
	wg      sync.WaitGroup
}

func (l *loopback) Start(process func(out, in []int16), _ func(error)) error {
	l.process, l.stop = process, make(chan struct{})
	l.wg.Go(func() {
		out := make([]int16, audio.FrameSamples)
		for {
			select {
			case <-l.stop:
				return
			default:
			}
			l.process(out, append([]int16(nil), out...))
			time.Sleep(time.Millisecond)
		}
	})
	return nil
}

func (l *loopback) Close() error {
	close(l.stop)
	l.wg.Wait()
	return nil
}

func TestDuplexPlaysAndStops(t *testing.T) {
	var mu sync.Mutex
	heard := 0
	d, err := New(func(Mode) (Backend, error) { return &loopback{}, nil }, Both, func(s []int16, _ int64, _ time.Time) {
		mu.Lock()
		heard += len(s)
		mu.Unlock()
	})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	speech := make([]int16, audio.LinkRate*10)
	for i := range speech {
		speech[i] = int16(i % 2000)
	}
	d.Play(speech)
	deadline := time.Now().Add(5 * time.Second)
	for d.Pending() > 9*time.Second && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	played := d.Stop()
	if played <= 0 || played > time.Second+100*time.Millisecond {
		t.Fatalf("played %v before Stop", played)
	}
	if d.Pending() != 0 {
		t.Fatalf("pending %v after Stop", d.Pending())
	}
	mu.Lock()
	defer mu.Unlock()
	if heard == 0 {
		t.Fatal("capture received no audio")
	}
}

func TestPlaybackOpensNoMicrophone(t *testing.T) {
	d, err := New(func(Mode) (Backend, error) { return &loopback{}, nil }, Playback, func([]int16, int64, time.Time) { t.Error("capture called for Playback") })
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	d.Close()
}

// A clocked backend feeds real playback back to the microphone at a delay.
// Wait for each cleaned period so the test cannot overrun the device queue.
type clocked struct{ process func(out, in []int16) }

func (b *clocked) Start(process func(out, in []int16), _ func(error)) error {
	b.process = process
	return nil
}
func (*clocked) Close() error { return nil }

func TestConversationHearsInterruptionNotPlayback(t *testing.T) {
	b := &clocked{}
	frames := make(chan []int16, 1)
	d, err := New(func(Mode) (Backend, error) { return b, nil }, Both, func(s []int16, _ int64, _ time.Time) { frames <- append([]int16(nil), s...) })
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	const period = audio.FrameSamples / 2
	const interrupt = audio.LinkRate
	reply := make([]int16, 2*audio.LinkRate)
	seed := uint32(12)
	for i := range reply {
		seed = 1664525*seed + 1013904223
		reply[i] = int16(seed>>16) / 4
	}
	d.Play(reply)
	played := make([]int16, len(reply))
	mic := make([]int16, period)
	var clean []int16
	turns := audio.NewSegmenter(audio.LinkRate, audio.Turns{})
	deadline := time.After(5 * time.Second)
	for i := 0; i < len(reply); i += period {
		for j := range mic {
			mic[j] = 0
			if i >= 8*period {
				mic[j] = played[i+j-8*period] / 3
			}
			if i >= interrupt {
				mic[j] += int16(7000 * (1 - 2*((i+j)/48%2)))
			}
		}
		b.process(played[i:i+period], mic)
		select {
		case s := <-frames:
			clean = append(clean, s...)
		case <-deadline:
			t.Fatal("capture stalled")
		}
		if len(clean) < audio.FrameSamples {
			continue
		}
		if turns.Push(clean[:audio.FrameSamples]).Started {
			if i < interrupt {
				t.Fatalf("playback started a turn after %v", audio.Duration(i, audio.LinkRate))
			}
			if i > interrupt+audio.LinkRate/5 || d.Pending() == 0 {
				t.Fatalf("late interruption at %v", audio.Duration(i, audio.LinkRate))
			}
			return
		}
		clean = clean[audio.FrameSamples:]
	}
	t.Fatal("could not speak over playback")
}
