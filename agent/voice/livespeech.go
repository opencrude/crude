package voice

import (
	"context"
	"errors"
	"slices"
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
	// liveStall is that silence when words of the text are still missing.
	liveStall = 4 * time.Second
	// liveAsks is how often the model is asked for the end of one text.
	liveAsks = 3
	// liveTail is the silence that stays after a text, as between sentences.
	liveTail = 200 * time.Millisecond
	// liveSound is the sound that begins a text without a word of it.
	liveSound = 500 * time.Millisecond
	// liveFloor is the level below which a frame is silence, in dBFS.
	liveFloor = -60
)

var (
	errVoiceSilent = errors.New("the voice did not read the text")
	errVoiceEnd    = errors.New("the voice did not read the end of the text")
)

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
		silent := false
		for asks := 0; part != ""; asks++ {
			if asks == liveAsks {
				return errVoiceEnd
			}
			rest, err := u.read(ctx, part, sink)
			if errors.Is(err, errVoiceSilent) && !silent {
				// Nothing was heard, so asking again cannot repeat words.
				silent = true
				continue
			}
			if err != nil {
				return err
			}
			part = rest
		}
	}
	return nil
}

// unread returns the end of text that the model did not say. It is empty when
// the words differ from the text, for example a number that is read as words.
func unread(text, said string) string {
	heard := letters(said)
	if want := letters(text); len(heard) == 0 || len(heard) >= len(want) || !slices.Equal(want[:len(heard)], heard) {
		return ""
	}
	n := len(heard)
	return strings.TrimSpace(strings.TrimLeftFunc(text, func(r rune) bool {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			n--
		}
		return n >= 0
	}))
}

func liveParts(text string) []string {
	limit := livePart
	if n := len([]rune(text)); n > 0 && len(text) > n {
		limit = livePart * n / len(text) // letters that need several bytes
	}
	return SplitText(text, limit)
}

// read speaks one part and returns the end that the model left out. A call
// that did not finish is closed: the model would go on with the old words.
func (u *liveUtterances) read(ctx context.Context, text string, sink Sink) (rest string, err error) {
	defer func() {
		if err != nil {
			_ = u.hangUp()
		}
	}()
	if u.conv == nil {
		if err := u.open(ctx); err != nil {
			return "", err
		}
	}
	if err := u.conv.Tell(prompt.VoiceReadNow(text)); err != nil {
		return "", errVoiceSilent // the call ended since the last text
	}
	want := letters(text)
	var said strings.Builder
	var held []int16 // silence that belongs to the text if more words follow
	// A breath after the last text can come now. In one real call it counted as
	// this text, and then the next one began with these words.
	var early []int16
	started := false
	start := time.NewTimer(liveStart)
	defer start.Stop()
	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-start.C:
			if !started {
				return "", errVoiceSilent
			}
		case e, ok := <-u.conv.Events():
			if !ok || e.Kind == EventClosed {
				if !started {
					return "", errVoiceSilent
				}
				return "", errors.New("the voice call closed")
			}
			switch e.Kind {
			case EventError:
				return "", e.Err
			case EventSaid:
				if e.Final && u.owed == 0 {
					said.Reset() // the whole transcript of this text
				}
				if !e.Final || u.owed == 0 {
					said.WriteString(e.Text)
				}
			case EventReplyDone:
				if u.owed > 0 {
					u.owed-- // the turn of an earlier text
				} else if started {
					return unread(text, said.String()), sinkTail(sink, held)
				}
			case EventAudio:
				silent := audio.Level(e.Audio) < liveFloor
				if !started && (len(early) > 0 || !silent) {
					if early = append(early, e.Audio...); silent {
						held = append(held, e.Audio...)
					} else {
						held = nil
					}
					if audio.Duration(len(held), audio.LinkRate) >= liveQuiet {
						early, held = nil, nil
					}
					if started = len(early) > 0 && (len(letters(said.String())) > 0 || audio.Duration(len(early), audio.LinkRate) >= liveSound); started {
						if err := sink(early, audio.LinkRate); err != nil {
							return "", err
						}
						held = nil
					}
					continue
				}
				if silent {
					if !started {
						continue
					}
					held = append(held, e.Audio...)
					quiet := audio.Duration(len(held), audio.LinkRate)
					if quiet >= livePause || quiet >= liveQuiet && len(letters(said.String())) >= len(want) {
						rest := unread(text, said.String())
						if rest == "" {
							u.owed++
							return "", sinkTail(sink, held)
						}
						if quiet >= liveStall {
							return rest, errors.Join(sinkTail(sink, held), u.hangUp())
						}
					}
					continue
				}
				if err := sink(append(held, e.Audio...), audio.LinkRate); err != nil {
					return "", err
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
