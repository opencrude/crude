package voicecall

import (
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"crude/internal/audio"
	"crude/internal/audiodevice"
	"crude/types/voicelink"
)

// A person speaks as soon as they start a call, and the service needs seconds
// to connect. Their words arrive whole, once and in order.
func TestWordsBeforeTheConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		device, link := &step{}, &fakeLink{down: make(chan voicelink.Down, 4)}
		var hints []bool
		call, err := Start(t.Context(), host{link}, Options{
			Start:   voicelink.Start{Activity: voicelink.ActivityConverse},
			Devices: func(audiodevice.Mode) (audiodevice.Backend, error) { return device, nil },
			Update:  func(s Status) { hints = append(hints, s.Open && s.Ready.Account == "") },
		})
		if err != nil {
			t.Fatal(err)
		}
		defer close(link.down)
		defer call.Stop()
		synctest.Wait()
		hear := func(count int, sound []int16) {
			for range count {
				device.process(make([]int16, audio.FrameSamples), sound)
				time.Sleep(audio.FrameDuration)
			}
		}
		silence, word := make([]int16, audio.FrameSamples), tone(audio.FrameSamples)
		hear(100, silence)
		hear(40, word)
		hear(30, silence)
		synctest.Wait()
		if len(link.sent()) != 0 {
			t.Fatal("sound went to a service that is not connected")
		}
		if len(hints) != 1 || !hints[0] {
			t.Errorf("the screen does not know that the microphone is open: %v", hints)
		}
		link.down <- voicelink.Down{Ready: &voicelink.Ready{Engine: voicelink.EngineRealtime, Account: "Yek", Speaks: true}}
		synctest.Wait()
		hear(10, word)
		synctest.Wait()
		up := link.sent()
		loud, first := 0, -1
		for i, m := range up {
			if audio.Level(audio.Samples(m.Audio)) > audio.SpeechFloor {
				if loud++; first < 0 {
					first = i
				}
			}
		}
		if loud != 50 || first > earlyLead || len(up) != first+80 {
			t.Fatalf("%d messages with %d loud ones from %d", len(up), loud, first)
		}
		if old := up[first].Age; old != 70*audio.FrameDuration || up[len(up)-1].Age != 0 {
			t.Errorf("the first word is %v old, the last one %v", old, up[len(up)-1].Age)
		}
	})
}

// Without a microphone the call ends with the reason, but not before the core
// had its chance to refuse the call for a better one.
func TestNoMicrophoneBeforeTheConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		link := &fakeLink{down: make(chan voicelink.Down, 4)}
		var last Status
		call, err := Start(t.Context(), host{link}, Options{
			Start:   voicelink.Start{Activity: voicelink.ActivityConverse},
			Devices: func(audiodevice.Mode) (audiodevice.Backend, error) { return nil, errors.New("no microphone") },
			Update:  func(s Status) { last = s },
		})
		if err != nil {
			t.Fatal(err)
		}
		defer close(link.down)
		defer call.Stop()
		synctest.Wait()
		if last.Ended {
			t.Fatal("the call ended before the answer of the core")
		}
		link.down <- voicelink.Down{Ready: &voicelink.Ready{Engine: voicelink.EngineRealtime, Account: "Yek", Speaks: true}}
		synctest.Wait()
		if !last.Ended || last.Err == nil || last.Err.Error() != "no microphone" {
			t.Errorf("status %+v", last)
		}
	})
}
