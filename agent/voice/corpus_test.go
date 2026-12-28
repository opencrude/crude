package voice

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"crude/internal/audio"
	"crude/types/voicelink"
)

type talkCase struct{ ID, Previous, Speech, Want string }

func talkCorpus(t *testing.T) []talkCase {
	t.Helper()
	var all []talkCase
	for _, path := range []string{"testdata/talk.json", "testdata/holdout.json"} {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var rows []talkCase
		if err := json.Unmarshal(raw, &rows); err != nil {
			t.Fatal(err)
		}
		all = append(all, rows...)
	}
	return all
}

// Every answer, however short, must survive an overlap and an unrelated
// tool argument. The second utterance arrives before the first receipt.
// This measures delivery, not recognition or intent classification.
func TestTalkConversations(t *testing.T) {
	for _, q := range talkCorpus(t) {
		t.Run(q.ID, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := startTrace(t, TranscriptionOptions{})
				defer s.stop()
				// In this run the agent explicitly asks for a literal value,
				// even for words that serve as a mic check in the opening run.
				prev := q.Previous
				if prev == "" {
					prev = "What exact sentence should I use in the fixture?"
				}
				s.command(voicelink.Up{Output: prev})
				s.output(prev)
				s.event(Event{Kind: EventReplyDone})
				s.start("one")
				s.partial("one", "I think")
				s.delegate("earlier")
				advance(750 * time.Millisecond)
				s.expect()
				s.final("one", q.Speech)
				advance(time.Second)
				s.expect(q.Speech)
				history := s.calls[0].History
				if len(history) != 1 || !history[0].Assistant || history[0].Text != prev {
					s.t.Fatal("lost the question the caller answered", history)
				}
				s.start("two")
				id := s.accepted()
				s.command(voicelink.Up{CallID: id, Output: "This is obsolete."})
				s.output("This is obsolete.")
				const fix = "Actually, explain first. Do not edit anything."
				s.final("two", fix)
				s.delegate("later")
				advance(time.Second)
				s.expect(q.Speech, fix)
				if len(s.calls[1].History) != 0 || len(s.spoken) != 1 || s.frames != 1 {
					s.t.Fatal("old answer escaped or original request replayed", s.spoken)
				}
				id = s.accepted()
				s.command(voicelink.Up{CallID: id, Output: "I will explain."})
				s.output("I will explain.")
				s.event(Event{Kind: EventReplyDone})
				if len(s.spoken) != 2 || s.spoken[1] != "I will explain." || s.frames != 2 {
					s.t.Fatal("correction silenced the next reply")
				}
			})
		})
	}
}

// An explicit directory and live account are required. The fixture contains
// synthetic speech only. This check compares words, not ASR punctuation.
func TestLiveRecordedTalk(t *testing.T) {
	dir := os.Getenv("CRUDE_TALK_WAV_DIR")
	if dir == "" {
		t.Skip("requires prerecorded speech")
	}
	c := liveAccount(t, Transcription)
	count := 0
	for _, q := range talkCorpus(t) {
		data, err := os.ReadFile(filepath.Join(dir, q.ID+".wav"))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		count++
		t.Run(q.ID, func(t *testing.T) {
			clip, err := audio.DecodeWAV(data)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			up := make(chan voicelink.Up, 2)
			up <- voicelink.Up{Audio: audio.Bytes(clip.At(audio.LinkRate).Samples)}
			up <- voicelink.Up{Commit: true}
			var text string
			var calls int
			start := time.Now()
			err = RunRelay(ctx, c, nil, TranscriptionOptions{PushToTalk: true, Request: TranscriptionRequest{Language: os.Getenv("CRUDE_TALK_LANGUAGE")}}, up, func(d voicelink.Down) error {
				if d.Call != nil {
					calls++
					text = d.Call.Request
				}
				if d.Notice != "" || d.Heard != nil && d.Heard.Final {
					cancel()
				}
				return nil
			})
			if ctx.Err() != context.Canceled {
				t.Fatal("no final transcript", err)
			}
			t.Logf("commit to transcript: %d ms; %d submissions", time.Since(start).Milliseconds(), calls)
			if calls != 1 || !strings.EqualFold(string(letters(text)), string(letters(q.Speech))) {
				t.Errorf("transcript differs: %q, want %q", text, q.Speech)
			}
		})
	}
	if count == 0 {
		t.Fatal("no script recordings found")
	}
}

// The semantic target is intentionally separate from transport fidelity.
// A reliable transcript is not evidence that the person finished a thought.
func TestTalkIntentEvaluation(t *testing.T) {
	if os.Getenv("CRUDE_TALK_EVAL") != "1" {
		t.Skip("opt-in speech intent evaluation")
	}
	for _, phase := range []string{"opening", "after-reply", "busy"} {
		t.Run(phase, func(t *testing.T) {
			for _, q := range talkCorpus(t) {
				t.Run(q.ID, func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						s := startTrace(t, TranscriptionOptions{})
						defer s.stop()
						if phase != "opening" {
							s.delegate("log")
							s.final("log", "Check the test log.")
							advance(time.Second)
							s.expect("Check the test log.")
							id := s.accepted()
							if phase == "after-reply" {
								s.command(voicelink.Up{CallID: id, Output: "One failure."})
								s.output("One failure.")
								s.event(Event{Kind: EventReplyDone})
							}
						}
						if q.Previous != "" {
							s.command(voicelink.Up{Output: q.Previous})
							s.output(q.Previous)
							if q.ID != "backchannel" {
								s.event(Event{Kind: EventReplyDone})
							}
						}
						start, base, audible := time.Now(), len(s.calls), s.frames
						s.start("script")
						s.final("script", q.Speech)
						advance(7 * time.Second)
						outcome := "wait"
						if len(s.calls) > base {
							outcome = "send"
							if len(s.calls) != base+1 || s.calls[base].Request != q.Speech {
								t.Fatal("wrong request")
							}
						} else if s.frames > audible {
							outcome = "contact"
						} else if q.ID == "backchannel" {
							outcome = "listen"
						}
						delay := time.Duration(0)
						if outcome == "send" {
							delay = s.submitted.Sub(start)
						}
						t.Logf("%s %s expected=%s actual=%s delay=%v", phase, q.ID, q.Want, outcome, delay)
						if outcome != q.Want || delay > joinSpeech {
							t.Errorf("unexpected turn or extra wait: %s (%v)", outcome, delay)
						}
					})
				})
			}
		})
	}
}
