package webshell

import (
	"bytes"
	"encoding/binary"
	"testing"
	"testing/synctest"
	"time"

	"crude/internal/audio"
	"crude/internal/audiodevice"
	"crude/internal/termstream"
	"crude/types/voicelink"
)

func TestViewerSoundRunsOnThePagesClock(t *testing.T) {
	var out bytes.Buffer
	sound := &viewerSound{out: termstream.NewWriter(&out)}
	backend, err := sound.open(audiodevice.Both)
	if err != nil {
		t.Fatal(err)
	}
	var heard []int16
	var failure error
	err = backend.Start(func(play, in []int16) {
		heard = append(heard, in...)
		for i := range play {
			play[i] = 100
		}
	}, func(err error) { failure = err })
	if err != nil {
		t.Fatal(err)
	}
	mic := make([]int16, audio.FrameSamples)
	mic[0] = 7
	sound.period(termstream.AudioIn{Kind: termstream.AudioMicrophone, PCM: audio.Bytes(mic), Samples: len(mic)})
	if len(heard) != audio.FrameSamples || heard[0] != 7 {
		t.Fatalf("the device heard %d samples", len(heard))
	}
	frames := termstream.NewReader(&out)
	open, _ := frames.Read()
	play, _ := frames.Read()
	if open.Kind != termstream.KindSound || !bytes.Equal(open.Data, []byte{termstream.SoundOpen, termstream.SoundBoth}) {
		t.Fatalf("first frame %d %v", open.Kind, open.Data)
	}
	if play.Kind != termstream.KindSound || play.Data[0] != termstream.SoundPlay || len(play.Data) != 1+2*audio.FrameSamples {
		t.Fatalf("second frame %d, %d bytes", play.Kind, len(play.Data))
	}
	if !backend.(audiodevice.EchoFree).CancelsEcho() {
		t.Fatal("the page's echo cancellation is not used")
	}
	sound.rejoin("")
	if failure == nil {
		t.Fatal("another viewer took the session but voice went on")
	}
	sound.period(termstream.AudioIn{Kind: termstream.AudioTick, Samples: 480})
	if len(heard) != audio.FrameSamples {
		t.Fatal("a closed device still ran")
	}
}

func TestViewerConversationOwnership(t *testing.T) {
	for _, scenario := range []string{"return", "different", "end", "timeout"} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var out bytes.Buffer
				sound := &viewerSound{out: termstream.NewWriter(&out)}
				b, _ := sound.open(audiodevice.Both)
				d := b.(*viewerDevice)
				var back, failed int
				d.OnReturn(func(lost bool) { back++ })
				var captured time.Time
				var heard int
				if err := d.Start(func(out, in []int16) {
					captured = d.CapturedAt()
					heard += len(in)
					if len(out) != audio.FrameSamples {
						t.Errorf("speaker ran ahead: %d", len(out))
					}
				}, func(error) { failed++ }); err != nil {
					t.Fatal(err)
				}
				defer d.Close()
				frames := termstream.NewReader(&out)
				open, err := frames.Read()
				if err != nil || !termstream.ValidSound(open.Data) || len(open.Data) != 2+termstream.CallTagSize {
					t.Fatal("no conversation label")
				}
				call := string(open.Data[2:])
				switch scenario {
				case "different":
					call = ""
				case "end":
					_ = d.Close()
				case "timeout":
					time.Sleep(callLimit + time.Millisecond)
					synctest.Wait()
					if failed != 1 {
						t.Fatal("orphaned microphone")
					}
					return
				}
				sound.rejoin(call)
				if scenario == "different" {
					if failed != 1 || sound.active != nil {
						t.Fatal("a second tab took the call")
					}
					return
				}
				frame, err := frames.Read()
				if err != nil {
					t.Fatal(err)
				}
				if scenario == "end" {
					d.SetConnected(true)
					d.Flush()
					if framesRemaining := out.Len(); framesRemaining != 0 {
						t.Fatalf("late call affected a new page: %d bytes", framesRemaining)
					}
					if sound.active != nil || frame.Data[0] != termstream.SoundClose {
						t.Fatal("restarted after Stop")
					}
					return
				}
				if frame.Data[0] != termstream.SoundBack || !bytes.Equal(frame.Data, termstream.SoundReceipt(call, 0)) || failed != 0 {
					t.Fatal("same page lost its call")
				}
				sound.period(termstream.AudioIn{Kind: termstream.AudioBack})
				n := 2 * audio.FrameSamples
				period := termstream.AudioIn{Kind: termstream.AudioPeriod, Delivery: voicelink.Delivery{Sequence: 1}, Samples: audio.FrameSamples, PCM: make([]byte, n)}
				sound.period(period)
				time.Sleep(3 * time.Second)
				sound.period(period) // old carrier's receipt was lost
				period.Delivery.Sequence = 2
				sound.period(period)
				if back != 1 || heard != n || time.Since(captured) != 3*time.Second {
					t.Fatalf("back %d, heard %d, age %v", back, heard, time.Since(captured))
				}
			})
		})
	}
}

// A speaker write can be in flight when the socket closes. Return the
// unconfirmed tail once, then advance on the original microphone clock.
func TestViewerConversationReplaysOnlyUnconfirmedSound(t *testing.T) {
	var out bytes.Buffer
	sound := &viewerSound{out: termstream.NewWriter(&out)}
	b, _ := sound.open(audiodevice.Both)
	d := b.(*viewerDevice)
	d.OnReturn(func(bool) {})
	var heard []int16
	if err := d.Start(func(out, in []int16) { heard = append(heard, in[0]); out[0] = in[0] + 100 }, func(err error) { t.Error(err) }); err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	frames := termstream.NewReader(&out)
	open, err := frames.Read()
	if err != nil {
		t.Fatal(err)
	}
	send := func(n int, ack uint64) {
		t.Helper()
		pcm := make([]int16, audio.FrameSamples)
		pcm[0] = int16(n)
		sound.period(termstream.AudioIn{Kind: termstream.AudioPeriod, Delivery: voicelink.Delivery{Sequence: uint64(n), Through: ack}, Samples: len(pcm), PCM: audio.Bytes(pcm)})
	}
	expect := func(seq int) {
		t.Helper()
		f, err := frames.Read()
		if err != nil || !termstream.ValidSound(f.Data) || f.Data[0] != termstream.SoundPacket || binary.LittleEndian.Uint32(f.Data[1:]) != uint32(seq) || f.Data[9] != termstream.SoundPlay || audio.Samples(f.Data[10:])[0] != int16(seq+100) {
			t.Fatalf("wrong speaker period %d: %v", seq, err)
		}
	}
	send(1, 0)
	expect(1)
	send(2, 1)
	expect(2)
	call := string(open.Data[2:])
	sound.rejoin(call)
	back, err := frames.Read()
	if err != nil || !bytes.Equal(back.Data, termstream.SoundReceipt(call, 2)) {
		t.Fatal("wrong microphone receipt")
	}
	sound.period(termstream.AudioIn{Kind: termstream.AudioBack, Delivery: voicelink.Delivery{Through: 1}})
	expect(2)
	send(2, 1)
	send(3, 2)
	expect(3)
	if len(heard) != 3 || heard[0] != 1 || heard[1] != 2 || heard[2] != 3 {
		t.Fatalf("repeated speech: %v", heard)
	}
}
