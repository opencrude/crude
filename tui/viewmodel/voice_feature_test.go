package viewmodel

import (
	"context"
	"io"
	"strings"
	"testing"

	"crude/tui/voicecall"
	"crude/types/voicelink"
)

// silentLink is a voice stream that never answers.
type silentLink struct{ closed chan struct{} }

func (l *silentLink) Send(voicelink.Up) error { return nil }
func (l *silentLink) Recv() (voicelink.Down, error) {
	<-l.closed
	return voicelink.Down{}, io.EOF
}
func (l *silentLink) Close() error {
	select {
	case <-l.closed:
	default:
		close(l.closed)
	}
	return nil
}

type silentHost struct{}

func (silentHost) OpenVoice(context.Context, voicelink.Start) (voicelink.Link, error) {
	return &silentLink{closed: make(chan struct{})}, nil
}

func TestDictationWritesIntoTheComposerAndThePillStopsIt(t *testing.T) {
	m := newTestApp(t)
	call, err := voicecall.Start(t.Context(), silentHost{}, voicecall.Options{Start: voicelink.Start{Activity: voicelink.ActivityTranscribe}})
	if err != nil {
		t.Fatal(err)
	}
	m.voice = voiceFeature{seq: 3, activity: voicelink.ActivityTranscribe}
	m.applyVoiceStatus(voiceStatusMsg{seq: 3, call: call, status: voicecall.Status{Activity: voicelink.ActivityTranscribe, State: voicelink.StateHearing, Heard: "open the"}})
	segment, ok := m.voiceFooterSegment()
	if !ok || !strings.HasPrefix(segment.Text, "Hearing you: open the") || segment.Action != voiceFooterAction {
		t.Fatalf("footer segment %+v, %v", segment, ok)
	}
	m.composer.input.InsertText("Please")
	m.applyVoiceSpoke(voiceSpokeMsg{seq: 3, text: "open the readme"})
	if got := m.composer.input.Value(); got != "Please open the readme" {
		t.Fatalf("composer = %q", got)
	}
	// A message of an older activity changes nothing.
	m.applyVoiceSpoke(voiceSpokeMsg{seq: 2, text: "stale words"})
	if strings.Contains(m.composer.input.Value(), "stale") {
		t.Fatal("a stale activity wrote into the composer")
	}
	m.stopVoice()
	if _, ok := m.voiceFooterSegment(); ok || m.voice.seq != 3 {
		t.Fatalf("after Stop Voice: %+v", m.voice)
	}
}
