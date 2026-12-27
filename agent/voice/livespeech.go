package voice

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"
	"unicode"

	"crude/agent/prompt"
	"crude/internal/audio"
)

// A ChatGPT sign-in has no speech endpoint: its voice is the GPT-Live model of
// a call. That model decides by itself when to speak, so each text goes to it
// as a direct request to read, and a text that it leaves out is asked again on
// a new call.

const (
	// livePart is the text of one request in bytes; with the request around
	// it, it fits in one piece of context.
	livePart = contextLimit - 80
	// liveStart is how long the model can take to start to speak.
	liveStart = 8 * time.Second
	// The sound of a call never stops. A text ends when its last words were
	// said and a short silence follows, or after a long silence.
	liveQuiet = 300 * time.Millisecond
	livePause = 1500 * time.Millisecond
	// liveTail is the silence that stays after a text, as between sentences.
	liveTail = 200 * time.Millisecond
	// liveFloor is the level below which a frame is silence, in dBFS.
	liveFloor = -60
)

var errVoiceSilent = errors.New("the voice did not read the text")

type liveUtterances struct {
	converse func(context.Context, ConversationConfig) (Conversation, error)
	req      SpeechRequest

	mu   sync.Mutex // one text at a time
	conv Conversation
	stop context.CancelFunc // the microphone of the call
	owed int                // finished texts whose turn has not ended yet
}

func (c *Client) liveUtterances(ctx context.Context, req SpeechRequest) (Utterances, error) {
	u := &liveUtterances{converse: c.Converse, req: req}
	if err := u.open(ctx); err != nil {
		return nil, err
	}
	return u, nil
}

// open starts a call. The model needs a microphone that is never silent on the
// wire, so the call sends empty sound.
func (u *liveUtterances) open(ctx context.Context) error {
	conv, err := u.converse(ctx, ConversationConfig{Model: u.req.Model, Voice: u.req.Voice, Instructions: prompt.VoiceNarrator(u.req.Style)})
	if err != nil {
		return err
	}
	microphone, stop := context.WithCancel(context.Background())
	u.conv, u.stop, u.owed = conv, stop, 0
	go func() {
		tick := time.NewTicker(audio.FrameDuration)
		defer tick.Stop()
		empty := make([]int16, audio.SamplesIn(audio.FrameDuration, audio.LinkRate))
		for {
			select {
			case <-microphone.Done():
				return
			case <-tick.C:
				if conv.Append(empty) != nil {
					return
				}
			}
		}
	}()
	return nil
}

func (u *liveUtterances) hangUp() error {
	if u.conv == nil {
		return nil
	}
	u.stop()
	err := u.conv.Close()
	u.conv = nil
	return err
}

// Batch asks for longer texts: each request costs the model a second before
// it starts to speak.
func (u *liveUtterances) Batch() int { return livePart }

func (u *liveUtterances) Close() error {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.hangUp()
}

// Say reads text in parts that the service takes at once.
func (u *liveUtterances) Say(ctx context.Context, text string, sink Sink) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	for _, part := range liveParts(text) {
		err := u.read(ctx, part, sink)
		if errors.Is(err, errVoiceSilent) {
			// Nothing was heard, so asking again cannot repeat words.
			err = u.read(ctx, part, sink)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func liveParts(text string) []string {
	limit := livePart
	if n := len([]rune(text)); n > 0 && len(text) > n {
		limit = livePart * n / len(text) // letters that need several bytes
	}
	return SplitText(text, limit)
}

// read speaks one part. A call that did not finish it is closed: the model
// would go on with the old words.
func (u *liveUtterances) read(ctx context.Context, text string, sink Sink) (err error) {
	defer func() {
		if err != nil {
			_ = u.hangUp()
		}
	}()
	if u.conv == nil {
		if err := u.open(ctx); err != nil {
			return err
		}
	}
	if err := u.conv.Tell(prompt.VoiceReadNow(text)); err != nil {
		return errVoiceSilent // the call ended since the last text
	}
	want := letters(text)
	var said strings.Builder
	var held []int16 // silence that belongs to the text if more words follow
	started := false
	start := time.NewTimer(liveStart)
	defer start.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-start.C:
			if !started {
				return errVoiceSilent
			}
		case e, ok := <-u.conv.Events():
			if !ok || e.Kind == EventClosed {
				if !started {
					return errVoiceSilent
				}
				return errors.New("the voice call closed")
			}
			switch e.Kind {
			case EventError:
				return e.Err
			case EventSaid:
				if !e.Final {
					said.WriteString(e.Text)
				}
			case EventReplyDone:
				if u.owed > 0 {
					u.owed-- // the turn of an earlier text
				} else if started {
					return sinkTail(sink, held)
				}
			case EventAudio:
				if audio.Level(e.Audio) < liveFloor {
					if !started {
						continue
					}
					held = append(held, e.Audio...)
					quiet := time.Duration(len(held)) * time.Second / audio.LinkRate
					if quiet >= livePause || quiet >= liveQuiet && len(letters(said.String())) >= len(want) {
						u.owed++
						return sinkTail(sink, held)
					}
					continue
				}
				started = true
				if err := sink(append(held, e.Audio...), audio.LinkRate); err != nil {
					return err
				}
				held = nil
			}
		}
	}
}

func sinkTail(sink Sink, held []int16) error {
	if n := audio.SamplesIn(liveTail, audio.LinkRate); len(held) > n {
		held = held[:n]
	}
	if len(held) == 0 {
		return nil
	}
	return sink(held, audio.LinkRate)
}

// letters keeps what a transcript and its text have in common.
func letters(text string) []rune {
	var out []rune
	for _, r := range text {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			out = append(out, unicode.ToLower(r))
		}
	}
	return out
}
