package voice

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"crude/internal/audio"
	"crude/types/voicelink"
)

// "Okay. Go ahead, then." reached the service as "Okay." on a bad network. The
// recording has all the words, so the chat and the check of the shell get them.
func TestWordsThatTheServiceLostComeFromTheRecording(t *testing.T) {
	const all = "Okay. Go ahead, then."
	for _, test := range []struct {
		name, caption, text, want string
		next, hangUp              bool
		reads                     int
	}{
		{name: "lost words", caption: "Okay.", text: all, want: all, reads: 1},
		{name: "all the words", caption: "Okay. Go ahead, then.", text: "never read", want: all},
		{name: "a laugh", caption: "Ha.", text: "Thank you for watching.", want: "Ha.", reads: 1},
		{name: "the next turn has them", caption: "Okay.", text: all, want: "Okay.", next: true, reads: 1},
		{name: "the call ends", caption: "Okay.", text: all, want: "Okay.", hangUp: true, reads: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var lines []voicelink.Line
				reads := 0
				s := startTrace(t, TranscriptionOptions{
					Reread: func(ctx context.Context, clip audio.Clip) (string, error) {
						reads++
						select {
						case <-time.After(time.Second):
						case <-ctx.Done():
							return "", ctx.Err()
						}
						return test.text, nil
					},
					Record: func(_ context.Context, l []voicelink.Line, _ string) error { lines = append(lines, l...); return nil },
				})
				defer s.stop()
				s.command(voicelink.Up{Audio: audio.Bytes(make([]int16, audio.LinkRate/2))})
				s.command(voicelink.Up{Audio: audio.Bytes(sine(audio.LinkRate * 3 / 2))})
				s.final("first", test.caption)
				s.output("I wait for your go-ahead.")
				s.event(Event{Kind: EventReplyDone})
				if test.next {
					s.partial("second", "Go ahead")
				}
				if test.hangUp {
					began := time.Now()
					s.stop()
					if err := <-s.done; !errors.Is(err, context.Canceled) {
						t.Errorf("the call ended with %v", err)
					}
					if waited := time.Since(began); waited != 0 {
						t.Errorf("the end of the call waited %v", waited)
					}
				}
				advance(2 * time.Second)
				if len(lines) != 2 || lines[0].Text != test.want || !lines[1].Assistant {
					t.Errorf("the chat has %+v", lines)
				}
				s.mu.Lock()
				defer s.mu.Unlock()
				if want := []string{test.caption, test.want}; !slices.Equal(slices.Compact(want), s.asides) {
					t.Errorf("the shell checks %q", s.asides)
				}
				if reads != test.reads {
					t.Errorf("read the recording %d times", reads)
				}
			})
		})
	}
}

func TestThinCaption(t *testing.T) {
	speech := func(d time.Duration) audio.Clip {
		return audio.Clip{Rate: audio.LinkRate, Samples: append(make([]int16, audio.LinkRate/4), sine(audio.SamplesIn(d, audio.LinkRate))...)}
	}
	for _, test := range []struct {
		caption string
		sound   time.Duration
		want    bool
	}{
		{"Okay.", 1500 * time.Millisecond, true},
		{"Mm-hm", 700 * time.Millisecond, false},
		{"Wait a second", 1500 * time.Millisecond, false},
		{"صبر کن", 900 * time.Millisecond, false},
		{"好的，继续吧", 1200 * time.Millisecond, false},
		{strings.Repeat("word ", 10), 4 * time.Second, false},
	} {
		if got := thin(test.caption, speech(test.sound)); got != test.want {
			t.Errorf("%q in %v is thin: %v", test.caption, test.sound, got)
		}
	}
}

// A firewall or a VPN can refuse the connection. That is no lost call and no
// problem of the account.
func TestARefusedConnectionNamesTheNetwork(t *testing.T) {
	err := fmt.Errorf("could not reach the voice service: %w", &net.OpError{Op: "dial", Net: "tcp", Err: os.ErrPermission})
	if text := PublicError(err); !strings.Contains(text, "cannot connect") || !strings.Contains(text, "VPN") {
		t.Errorf("the person reads %q", text)
	}
}
