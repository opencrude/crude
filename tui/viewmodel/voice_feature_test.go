package viewmodel

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"unicode"

	tea "charm.land/bubbletea/v2"

	"crude/internal/audiodevice"
	"crude/tui/screens/panelchrome"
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

// silentCall is a call that never gets an answer and has no sound devices. A
// test must not open the microphone of the computer that runs it.
func silentCall(t *testing.T, activity string) *voicecall.Call {
	t.Helper()
	call, err := voicecall.Start(t.Context(), silentHost{}, voicecall.Options{
		Start:   voicelink.Start{Activity: activity},
		Devices: func(audiodevice.Mode) (audiodevice.Backend, error) { return nil, errors.New("no sound devices") },
	})
	if err != nil {
		t.Fatal(err)
	}
	return call
}

func TestDictationWritesIntoTheComposerAndThePillStopsIt(t *testing.T) {
	m := newTestApp(t)
	call := silentCall(t, voicelink.ActivityTranscribe)
	m.voice = voiceFeature{seq: 3, activity: voicelink.ActivityTranscribe}
	m.applyVoiceStatus(voiceStatusMsg{seq: 3, call: call, status: voicecall.Status{Activity: voicelink.ActivityTranscribe, State: voicelink.StateHearing, Heard: "open the"}})
	segment, ok := m.voiceFooterSegment()
	if !ok || !strings.Contains(segment.Text, "Hearing you: open the") || segment.Action != voiceFooterAction {
		t.Fatalf("footer segment %+v, %v", segment, ok)
	}
	m.composer.input.InsertText("Please")
	m.applyVoiceSpoke(voiceSpokeMsg{seq: 3, spoken: voicecall.Spoken{Text: "open the readme"}})
	if got := m.composer.input.Value(); got != "Please open the readme" {
		t.Fatalf("composer = %q", got)
	}
	// A message of an older activity changes nothing.
	m.applyVoiceSpoke(voiceSpokeMsg{seq: 2, spoken: voicecall.Spoken{Text: "stale words"}})
	if strings.Contains(m.composer.input.Value(), "stale") {
		t.Fatal("a stale activity wrote into the composer")
	}
	m.stopVoice()
	if _, ok := m.voiceFooterSegment(); ok || m.voice.seq != 3 {
		t.Fatalf("after Stop Voice: %+v", m.voice)
	}
}

func TestVoiceStopAlwaysMounted(t *testing.T) {
	m := newEditorPaintApp(t, t.TempDir())
	m.AddOrchestrator("owner")
	hostOnBrowser(t, m)
	for _, grid := range []struct {
		w, h            int
		touch, keyboard bool
	}{{136, 35, false, false}, {38, 12, false, false}, {38, 23, true, false}, {32, 12, true, false}, {34, 14, true, true}} {
		m.Update(tea.WindowSizeMsg{Width: grid.w, Height: grid.h})
		useFinger(t, m, grid.touch)
		m.setViewerKeyboard(grid.keyboard)
		m.voice = voiceFeature{activity: voicelink.ActivityConverse, agentID: "owner", status: voicecall.Status{State: voicelink.StateSpeaking, Said: strings.Repeat("sample ", 40)}}
		m.View()
		r, ok := m.footerSegmentRect(voiceFooterAction)
		if !ok || r.Empty() || r.Y+r.H > grid.h || r.X+r.W > grid.w {
			t.Errorf("no visible Stop at %+v: %+v", grid, r)
			continue
		}
		rowJourneyClick(t, m, r.X+r.W/2, r.Y+r.H/2, tea.MouseLeft)
		if m.voice.activity != "" {
			t.Errorf("Stop did not close at %+v", grid)
		}
	}
}

func TestVoiceDictationAtCaret(t *testing.T) {
	m := newTestApp(t)
	call := silentCall(t, voicelink.ActivityTranscribe)
	defer call.Stop()
	m.voice = voiceFeature{seq: 5, call: call, activity: voicelink.ActivityTranscribe}
	m.composer.input.SetInput("Hello world")
	m.composer.input.SetCursorFlat(6)
	m.applyVoiceSpoke(voiceSpokeMsg{seq: 5, spoken: voicecall.Spoken{Text: "bright"}})
	if got := m.composer.input.Value(); got != "Hello bright world" {
		t.Fatalf("dictation joined the wrong words: %q", got)
	}
}

func TestVoiceDesktopResizePlainTerminal(t *testing.T) {
	root := t.TempDir()
	m := newEditorPaintApp(t, root)
	restrictSyntheticFixture(t, m, root)
	m.AddOrchestrator("owner")
	cfg := m.ws.AppDefaults()
	cfg.UI.ShowIcons, cfg.UI.UseNerdFont = new(false), new(false)
	wsOf(m).SetAppDefaults(cfg)
	m.ApplyThemePreset(themePresetFromSettings(cfg))
	if panelchrome.NerdFont(m.Theme) || m.phoneChrome() {
		t.Fatal("not a plain desktop")
	}
	m.composer.input.SetInput("Keep the draft")
	call := silentCall(t, voicelink.ActivityConverse)
	defer call.Stop()
	m.voice = voiceFeature{activity: voicelink.ActivityConverse, agentID: "owner", seq: 7, call: call, manual: true, status: voicecall.Status{Turn: true, State: voicelink.StateHearing, Heard: "Show the changes", Ready: voicelink.Ready{Account: "Live"}}}
	for _, w := range []int{132, 86, 62, 61, 60, 59, 48, 40, 36, 32, 28, 32, 40, 60, 61, 86, 132} {
		h := max(10, w/4)
		m.Update(tea.WindowSizeMsg{Width: w, Height: h})
		m.View()
		for y := range h {
			if strings.ContainsFunc(shellBufferRow(m, y), func(r rune) bool { return r == '\ufffd' || unicode.Is(unicode.Co, r) }) {
				t.Errorf("private glyphs on plain desktop at %d row %d: %q", w, y, shellBufferRow(m, y))
			}
		}
		for _, id := range []string{voiceFooterAction, voiceTurnAction} {
			r, ok := m.footerSegmentRect(id)
			if !ok || r.Empty() || r.X+r.W > w || r.Y+r.H > h {
				t.Errorf("%d x %d: lost %s: %v", w, h, id, r)
			}
		}
		if m.composer.input.Value() != "Keep the draft" || m.voice.seq != 7 || m.phoneChrome() {
			t.Fatal("resize changed owner or draft")
		}
	}
}
