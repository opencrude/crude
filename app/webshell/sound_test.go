package webshell

import (
	"bytes"
	"testing"

	"crude/internal/audio"
	"crude/internal/audiodevice"
	"crude/internal/termstream"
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
	sound.viewerChanged()
	if failure == nil {
		t.Fatal("another viewer took the session but voice went on")
	}
	sound.period(termstream.AudioIn{Kind: termstream.AudioTick, Samples: 480})
	if len(heard) != audio.FrameSamples {
		t.Fatal("a closed device still ran")
	}
}
