package voice

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"crude/agent/provider"
	"crude/internal/audio"
	"crude/types/setting"
	"crude/types/voicelink"
)

// narrator is a call whose model does what script says for each text.
type narrator struct {
	Conversation
	events chan Event
	script func(n *narrator, text string)
	closed bool
}

func (n *narrator) Append([]int16) error { return nil }
func (n *narrator) Events() <-chan Event { return n.events }
func (n *narrator) Close() error         { n.closed = true; return nil }
func (n *narrator) Tell(text string) error {
	_, text, _ = strings.Cut(text, "\n\n")
	go n.script(n, text)
	return nil
}

// sound sends d of a tone, or of silence, as the media track of a call does.
func (n *narrator) sound(d time.Duration, level int16) {
	frame := make([]int16, audio.SamplesIn(audio.FrameDuration, audio.LinkRate))
	for i := range frame {
		frame[i] = level
	}
	for ; d > 0; d -= audio.FrameDuration {
		time.Sleep(audio.FrameDuration)
		n.events <- Event{Kind: EventAudio, Audio: slices.Clone(frame)}
	}
}

func (n *narrator) speak(text string) {
	n.sound(time.Second, 0)
	n.events <- Event{Kind: EventSaid, Text: text}
	n.sound(time.Second, 3000)
}

func narrators(scripts ...func(*narrator, string)) (*liveUtterances, *[]*narrator) {
	var calls []*narrator
	return &liveUtterances{converse: func(context.Context, ConversationConfig) (Conversation, error) {
		if len(calls) == len(scripts) {
			return nil, errors.New("no more calls")
		}
		n := &narrator{events: make(chan Event, 1<<16), script: scripts[len(calls)]}
		calls = append(calls, n)
		return n, nil
	}}, &calls
}

func say(t *testing.T, u Utterances, text string) time.Duration {
	t.Helper()
	samples := 0
	if err := u.Say(t.Context(), text, func(s []int16, _ int) error { samples += len(s); return nil }); err != nil {
		t.Fatalf("%q: %v", text, err)
	}
	return time.Duration(samples) * time.Second / audio.LinkRate
}

// The turn of a text ends about two seconds after its last word. The next text
// must not wait for that, and the late end must not cut the next text off.
func TestLiveSpeechEndsWithTheWordsNotTheTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u, calls := narrators(func(n *narrator, text string) {
			n.speak(text)
			n.sound(400*time.Millisecond, 0)
			time.Sleep(1600 * time.Millisecond)
			n.events <- Event{Kind: EventSaid, Text: text, Final: true}
			n.events <- Event{Kind: EventReplyDone}
		})
		defer u.Close()
		for _, text := range []string{"First text.", "Second text!", "Third: text?"} {
			start := time.Now()
			sound := say(t, u, text)
			if took := time.Since(start); took > 3*time.Second {
				t.Errorf("%q took %v", text, took)
			}
			if want := time.Second + liveTail; sound != want {
				t.Errorf("%q has %v of sound, want %v without the silence around it", text, sound, want)
			}
		}
		if len(*calls) != 1 {
			t.Errorf("%d calls, want one", len(*calls))
		}
		time.Sleep(5 * time.Second) // the last turn ends
	})
}

// A breath at the end of a text can come after the text counts as read. It is
// not the next text: that one was then lost, and came before the one after it.
func TestLiveSpeechIgnoresTheBreathOfTheLastText(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var asked []string
		u, _ := narrators(func(n *narrator, text string) {
			asked = append(asked, text)
			if len(asked) == 2 {
				n.sound(60*time.Millisecond, 3000)
				n.events <- Event{Kind: EventSaid, Text: asked[0], Final: true}
				n.events <- Event{Kind: EventReplyDone}
				n.sound(2*time.Second, 0)
			}
			n.speak(text)
			n.sound(400*time.Millisecond, 0)
		})
		defer u.Close()
		for _, text := range []string{"First text.", "Second text.", "Third text."} {
			if sound, want := say(t, u, text), time.Second+liveTail; sound != want {
				t.Errorf("%q has %v of sound, want %v", text, sound, want)
			}
		}
		if len(asked) != 3 {
			t.Errorf("asked %q", asked)
		}
		time.Sleep(5 * time.Second)
	})
}

// The model said only "So," for "So, how is it going?", and the short file
// counted as complete.
func TestLiveSpeechAsksForTheEndOfAText(t *testing.T) {
	const text = "So, how is it going in **room 5**?"
	for _, c := range []struct {
		name  string
		stall bool // the turn stays open after the first word
		words bool // the model says one word each time
	}{{name: "the turn ends"}, {name: "the turn stalls", stall: true}, {name: "the end never comes", words: true}} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var asked []string
				script := func(n *narrator, text string) {
					asked = append(asked, text)
					switch {
					case len(asked) == 1 || c.words:
						n.speak(strings.Fields(text)[0])
					default:
						n.speak(text)
					}
					if c.stall {
						n.sound(5*time.Second, 0)
						return
					}
					n.sound(100*time.Millisecond, 0)
					if len(asked) == 2 && !c.words {
						// Its captions can lack a word, but not the transcript.
						n.events <- Event{Kind: EventSaid, Text: text, Final: true, Replace: true}
					}
					n.events <- Event{Kind: EventReplyDone}
				}
				u, _ := narrators(script, script)
				defer u.Close()
				var sound int
				err := u.Say(t.Context(), text, func(s []int16, _ int) error { sound += len(s); return nil })
				if c.words {
					if !errors.Is(err, errVoiceEnd) {
						t.Fatalf("a text without its end counts as read: %v", err)
					}
					return
				}
				if err != nil || len(asked) != 2 || asked[1] != "how is it going in **room 5**?" {
					t.Fatalf("asked %q: %v", asked, err)
				}
				if got := time.Duration(sound) * time.Second / audio.LinkRate; got < 2*time.Second || got > 3*time.Second {
					t.Errorf("%v of sound, want both parts", got)
				}
				time.Sleep(6 * time.Second)
			})
		})
	}
}

func TestLiveSpeechKeepsAPauseInsideTheText(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		u, _ := narrators(func(n *narrator, text string) {
			first, second, _ := strings.Cut(text, ", ")
			n.speak(first)
			n.sound(1200*time.Millisecond, 0) // the words are not complete
			n.events <- Event{Kind: EventSaid, Text: second}
			n.sound(time.Second, 3000)
			n.sound(time.Second, 0)
		})
		defer u.Close()
		if sound, want := say(t, u, "One long sentence, with a pause."), 3200*time.Millisecond+liveTail; sound != want {
			t.Errorf("%v of sound, want both halves and the pause: %v", sound, want)
		}
		time.Sleep(5 * time.Second)
	})
}

// The model decides by itself when to speak, and now and then it says nothing.
func TestLiveSpeechAsksAgainWhenTheVoiceStaysSilent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		silent := func(n *narrator, _ string) { n.sound(liveStart+time.Second, 0) }
		speaks := func(n *narrator, text string) { n.speak(text); n.sound(time.Second, 0) }
		u, calls := narrators(silent, speaks, silent, silent)
		defer u.Close()
		if sound := say(t, u, "Are you there?"); sound < time.Second {
			t.Errorf("%v of sound", sound)
		}
		if len(*calls) != 2 || !(*calls)[0].closed {
			t.Fatal("the silent call was not replaced")
		}
		_ = u.hangUp()
		if err := u.Say(t.Context(), "Hello?", func([]int16, int) error { return nil }); !errors.Is(err, errVoiceSilent) {
			t.Errorf("a voice that never speaks: %v", err)
		}
		time.Sleep(2 * liveStart)
	})
}

func TestLiveSpeechDropsTheRestAfterAnInterruption(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		speaks := func(n *narrator, text string) { n.speak(text); n.sound(time.Second, 0) }
		u, calls := narrators(speaks, speaks)
		defer u.Close()
		ctx, cancel := context.WithCancel(t.Context())
		err := u.Say(ctx, "An old text.", func([]int16, int) error { cancel(); return nil })
		if !errors.Is(err, context.Canceled) || !(*calls)[0].closed {
			t.Fatalf("interrupted: %v; the old call goes on: %v", err, !(*calls)[0].closed)
		}
		if sound := say(t, u, "A new text."); sound != time.Second+liveTail {
			t.Errorf("the next text has %v of sound", sound)
		}
		time.Sleep(5 * time.Second)
	})
}

func TestLiveSpeechPartsFitOneRequest(t *testing.T) {
	for _, text := range []string{strings.Repeat("A plain sentence. ", 200), strings.Repeat("یک جمله ساده. ", 200), strings.Repeat("短い文です。", 300)} {
		parts := liveParts(text)
		if len(parts) < 2 || string(letters(strings.Join(parts, " "))) != string(letters(text)) {
			t.Errorf("%d parts lose words of %.20q", len(parts), text)
		}
		for _, part := range parts {
			if len(part) > contextLimit {
				t.Errorf("a part has %d bytes", len(part))
			}
		}
	}
}

type batchVoice struct{ said []string }

func (v *batchVoice) Batch() int { return 24 }
func (v *batchVoice) Say(_ context.Context, text string, _ Sink) error {
	v.said = append(v.said, text)
	return nil
}
func (v *batchVoice) Close() error { return nil }

func TestSlowVoiceTakesWaitingSentencesTogether(t *testing.T) {
	v := &batchVoice{}
	s := newSpeaker(v, func(voicelink.Down) error { return nil })
	s.add("One two. Three four. Five six. Seven.", true)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	_ = s.run(ctx)
	if want := []string{"One two. Three four.", "Five six. Seven."}; !slices.Equal(v.said, want) {
		t.Fatalf("said %q, want %q", v.said, want)
	}
}

// A person who only signs in with ChatGPT gets every voice job, and Automatic
// picks the account without another choice.
func TestChatGPTSignInOffersEveryVoiceJob(t *testing.T) {
	accounts := map[string]provider.Account{
		"claude": {ID: "claude", ProviderID: "anthropic"},
		"me":     {ID: "me", ProviderID: "chatgpt", Connection: provider.Template{ProviderURL: "https://chatgpt.com/backend-api/codex"}},
	}
	now := time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)
	for _, kind := range Kinds {
		choice, err := Choose(kind, setting.VoiceRoute{}, accounts, "claude", now)
		if err != nil || choice.AccountID != "me" || choice.Model == "" {
			t.Errorf("%s: %+v %v", kind, choice, err)
		}
	}
	c := client(t, "chatgpt", "https://chatgpt.com/backend-api/codex", Transcription)
	if u, err := c.endpoint(c.service.Path, false); err != nil || u.String() != "https://chatgpt.com/backend-api/transcribe" {
		t.Errorf("dictation goes to %v %v", u, err)
	}
}
