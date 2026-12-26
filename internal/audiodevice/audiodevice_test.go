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
	d, err := New(func(Mode) (Backend, error) { return &loopback{}, nil }, Both, func(s []int16) {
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
	d, err := New(func(Mode) (Backend, error) { return &loopback{}, nil }, Playback, func([]int16) { t.Error("capture called for Playback") })
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	d.Close()
}
