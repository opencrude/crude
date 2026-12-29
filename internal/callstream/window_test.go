package callstream

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"crude/internal/audio"
	"crude/types/voicelink"
)

func TestUnconfirmedTailCrossesCarriersOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source, target := New[int](), New[int]()
		for i := 1; i <= 5; i++ {
			if err := source.Queue(i, 100, 10); err != nil {
				t.Fatal(err)
			}
		}
		var received []int
		stop := errors.New("cut")
		deliver := func(n int, h voicelink.Delivery) error {
			ok, err := target.Receive(h, nil)
			if err != nil {
				return err
			}
			if ok {
				received = append(received, n)
			}
			if n == 3 || n == 5 {
				return stop
			}
			return nil
		}
		if err := source.Write(t.Context(), 0, deliver); !errors.Is(err, stop) {
			t.Fatal(err)
		}
		if !slices.Equal(received, []int{1, 2, 3}) {
			t.Fatal(received)
		}
		if ok, err := target.Receive(voicelink.Delivery{Sequence: 3}, nil); err != nil || ok {
			t.Fatal("duplicate accepted")
		}
		if ok, err := target.Receive(voicelink.Delivery{Sequence: 5}, nil); !errors.Is(err, ErrOrder) || ok {
			t.Fatal("missing packet skipped")
		}
		time.Sleep(8 * time.Second)
		if err := source.Write(t.Context(), target.Accepted(), deliver); !errors.Is(err, stop) {
			t.Fatal(err)
		}
		if !slices.Equal(received, []int{1, 2, 3, 4, 5}) {
			t.Fatal(received)
		}
		if _, err := source.Receive(voicelink.Delivery{Through: 5}, nil); err != nil {
			t.Fatal(err)
		}
		if source.bytes != 0 || source.sound != 0 || len(source.pending) > 0 {
			t.Fatal("confirmed audio retained")
		}
		if err := source.Queue(6, 1, maxSound+1); err == nil {
			t.Fatal("unbounded sound")
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		if err := source.Write(ctx, 4, deliver); !errors.Is(err, ErrOrder) {
			t.Fatal("rewound a confirmed message")
		}
	})
}

func TestInterruptedAdmissionDoesNotAdvanceReceipt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := New[int]()
		h := voicelink.Delivery{Sequence: 1}
		if _, err := w.Receive(h, func(time.Duration) error {
			if w.Accepted() != 0 {
				t.Fatal("premature acknowledgment")
			}
			return context.Canceled
		}); !errors.Is(err, context.Canceled) || w.Accepted() != 0 {
			t.Fatal("admission not rolled back")
		}
		time.Sleep(25 * time.Second)
		if ok, err := w.Receive(h, func(age time.Duration) error {
			if age != 25*time.Second {
				t.Fatal(age)
			}
			return nil
		}); !ok || err != nil || w.Accepted() != 1 {
			t.Fatal("did not replay unadmitted message")
		}
		if _, err := w.Receive(voicelink.Delivery{Through: 1}, nil); !errors.Is(err, ErrOrder) {
			t.Fatal("confirmed never offered data")
		}
	})
}

func TestReturningWriterDoesNotReportThePreviousStall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		w := New[int]()
		for n := range 5 {
			if err := w.Queue(n, 1, 1); err != nil {
				t.Fatal(err)
			}
		}
		go func() { _ = w.Write(ctx, 0, func(int, voicelink.Delivery) error { return nil }) }()
		synctest.Wait()
		time.Sleep(25 * time.Second)
		if !w.Stalled(3 * time.Second) {
			t.Fatal("missed the stall")
		}
		cancel()
		synctest.Wait()
		ctx2, stop := context.WithCancel(t.Context())
		defer stop()
		go func() { _ = w.Write(ctx2, 1, func(int, voicelink.Delivery) error { return nil }) }()
		synctest.Wait()
		if w.Stalled(3 * time.Second) {
			t.Fatal("reported a second loss as the old backlog began draining")
		}
		time.Sleep(2 * time.Second)
		if _, err := w.Receive(voicelink.Delivery{Through: 2}, nil); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Second)
		if w.Stalled(3 * time.Second) {
			t.Fatal("ignored delivery progress")
		}
		time.Sleep(2 * time.Second)
		if !w.Stalled(3 * time.Second) {
			t.Fatal("second real loss ignored")
		}
	})
}

// A live track can send a period every 20 ms even when there is no speech.
// A phone away for 90 s must hear the answer once, not 85 seconds of quiet.
func TestSpeakerReturnsAfterNinetySeconds(t *testing.T) {
	for _, seconds := range []int{5, 35} {
		synctest.Test(t, func(t *testing.T) {
			down := New[voicelink.Down]()
			phone := New[int]()
			away := false
			send := func(m voicelink.Down) {
				t.Helper()
				if err := QueueReply(down, m, away); err != nil {
					t.Fatalf("%ds answer, after %v: %v", seconds, time.Since(down.start), err)
				}
			}
			start := 10 * 50
			for n := range 90 * 50 {
				frame := make([]int16, audio.FrameSamples)
				if n >= start && n < start+seconds*50 {
					for i := range frame {
						frame[i] = int16(n + 1000)
					}
				}
				m := voicelink.Down{Audio: audio.Bytes(frame)}
				if n == 20 {
					m.Notice = "still here"
				}
				if n == start+10 {
					m.Said = &voicelink.Text{Text: "The answer.", Final: true}
				}
				send(m)
				if n == start+25 { // the old carrier accepted writes before the loss was detected
					for seq := range uint64(inFlight) {
						_, _ = down.Next(seq)
					}
					away = true
					DiscardQuiet(down)
				}
				time.Sleep(audio.FrameDuration)
			}
			if d := time.Since(down.start); d != 90*time.Second {
				t.Fatal(d)
			}
			count, notices, captions := 0, 0, 0
			for {
				m, h := down.Next(phone.Accepted())
				if h.Sequence == 0 {
					break
				}
				ok, err := phone.Receive(h, func(time.Duration) error {
					if m.Notice == "still here" {
						notices++
					}
					if m.Said != nil && m.Said.Text == "The answer." && m.Said.Final {
						captions++
					}
					for _, v := range audio.Samples(m.Audio) {
						want := int16(start + max(0, seconds-30)*50 + 1000 + count/audio.FrameSamples)
						if v != want {
							t.Fatalf("sample %d: got %d want %d", count, v, want)
						}
						count++
					}
					return nil
				})
				if !ok || err != nil {
					t.Fatalf("skipped reply: %v", err)
				}
				if _, err := down.Receive(voicelink.Delivery{Through: phone.Accepted()}, nil); err != nil {
					t.Fatal(err)
				}
			}
			if count != min(30, seconds)*audio.LinkRate || notices != 1 || captions != 1 || down.sound != 0 || down.bytes != 0 {
				t.Fatalf("%ds: %d samples %d notices %d captions %d retained", seconds, count, notices, captions, down.bytes)
			}
			send(voicelink.Down{State: voicelink.StateListening})
			if m, h := down.Next(phone.Accepted()); m.State != voicelink.StateListening || h.Sequence != phone.Accepted()+1 {
				t.Fatal("call stopped or old speech returned")
			}
		})
	}
}

func TestSpeakerReceiptsUnblockAFullFlight(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		w := New[int]()
		for n := range 2 * inFlight {
			if err := w.Queue(n, 1, 1); err != nil {
				t.Fatal(err)
			}
		}
		got := make(chan uint64, 2*inFlight)
		go func() { _ = w.Write(ctx, 0, func(_ int, h voicelink.Delivery) error { got <- h.Sequence; return nil }) }()
		for pass := range 2 {
			synctest.Wait()
			if len(got) != inFlight {
				t.Fatalf("pass %d: delivered %d", pass, len(got))
			}
			for i := range inFlight {
				if n := <-got; n != uint64(pass*inFlight+i+1) {
					t.Fatalf("message order: %d", n)
				}
			}
			if _, err := w.Receive(voicelink.Delivery{Through: uint64((pass + 1) * inFlight)}, nil); err != nil {
				t.Fatal(err)
			}
		}
	})
}
