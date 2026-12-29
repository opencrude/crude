package voice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"crude/agent/prompt"
	"crude/internal/audio"
	"crude/types/voicelink"
)

// The runners below hold one voice activity between a device and the voice
// services. up delivers the device's messages and closes when it leaves;
// down sends to the device and may be called from several goroutines, which
// each runner serializes.

// Down sends one message to the device.
type Down func(voicelink.Down) error

func serialized(down Down) Down {
	var mu sync.Mutex
	return func(m voicelink.Down) error {
		mu.Lock()
		defer mu.Unlock()
		return down(m)
	}
}

// inputs stops a blocked receiver when the service ends before the device.
func inputs(ctx context.Context, up <-chan voicelink.Up) func(func(voicelink.Up) bool) {
	return func(yield func(voicelink.Up) bool) {
		for {
			select {
			case <-ctx.Done():
				return
			case m, ok := <-up:
				if !ok || !yield(m) {
					return
				}
			}
		}
	}
}

// RunSpeech reads streamed text aloud until up closes.
func RunSpeech(ctx context.Context, u Utterances, up <-chan voicelink.Up, down Down) error {
	down = serialized(down)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s := newSpeaker(u, down)
	go func() {
		defer cancel()
		for m := range inputs(ctx, up) {
			switch {
			case m.Cancel:
				s.cancel()
			case m.Text != "" || m.Flush:
				s.add(m.Text, m.Flush)
			}
		}
	}()
	return s.run(ctx)
}

// TranscriptionOptions configure the person's side of an activity.
type TranscriptionOptions struct {
	Request    TranscriptionRequest
	PushToTalk bool
	// Keep stores the sound of a turn for the agent and returns its
	// reference, or empty. nil keeps nothing.
	Keep func(context.Context, audio.Clip) string
	// Turns tunes turn detection; zero is the services' usual timing.
	Turns audio.Turns
	// Record commits a conversational exchange to the addressed session
	// without creating an input admission or starting work.
	Record func(context.Context, []voicelink.Line, string) error
	// Reread turns the recording of a turn into text, when the live service
	// heard only a part of it. nil keeps what the service heard.
	Reread func(context.Context, audio.Clip) (string, error)
	// speech tells when the microphone last heard speech. RunRealtime sets it.
	speech  *speechClock
	pending *pendingSpeech
}

// speechClock is the time of the last speech on the microphone. Captions come
// late, so they do not tell whether the person still speaks.
type speechClock struct {
	start time.Time
	last  atomic.Int64
}

func (c *speechClock) heard() { c.last.Store(int64(max(1, time.Since(c.start)))) }

// unused reports that the microphone brought no speech since the call began.
func (c *speechClock) unused() bool { return c != nil && c.last.Load() == 0 }

// quietFor is the time since the last speech. It is very long when there was
// none, and without a microphone.
func (c *speechClock) quietFor() time.Duration {
	if c == nil || c.last.Load() == 0 {
		return math.MaxInt64
	}
	return time.Since(c.start) - time.Duration(c.last.Load())
}

// RunTranscription turns the person's speech into text until up closes.
func RunTranscription(ctx context.Context, c *Client, options TranscriptionOptions, up <-chan voicelink.Up, down Down) error {
	down = serialized(down)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	l := newListener(ctx, c, options, down, nil)
	go func() {
		defer cancel()
		for m := range inputs(ctx, up) {
			if len(m.Audio) > 0 {
				l.hear(audio.Samples(m.Audio), m.Age)
			}
			if m.Flush || m.Commit {
				l.end()
			}
			if m.Cancel {
				l.drop()
			}
		}
	}()
	_ = down(voicelink.Down{State: voicelink.StateListening})
	return l.run(ctx)
}

// RunListen hears the microphone for an agent until the device sends Flush. c
// writes down each turn and save keeps the sound; either may be nil. When the
// device leaves without Flush, the sound so far is still saved.
func RunListen(ctx context.Context, c *Client, options TranscriptionOptions, save func(context.Context, audio.Clip) (voicelink.Saved, error), up <-chan voicelink.Up, down Down) error {
	down = serialized(down)
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	var l *listener
	heard := make(chan error, 1)
	if c != nil {
		l = newListener(run, c, options, down, nil)
		go func() { heard <- l.run(run) }()
	}
	_ = down(voicelink.Down{State: voicelink.StateListening})
	clip := audio.Clip{Rate: audio.LinkRate}
	ended := false
	for m := range inputs(ctx, up) {
		if len(m.Audio) > 0 {
			samples := audio.Samples(m.Audio)
			if save != nil {
				clip.Samples = append(clip.Samples, samples...)
			}
			if l != nil {
				l.hear(samples, 0)
			}
		}
		if m.Flush {
			ended = true
			break
		}
	}
	var err error
	if l != nil {
		if ended {
			l.close()
		} else {
			cancel()
		}
		if err = <-heard; errors.Is(err, context.Canceled) {
			err = nil
		}
	}
	if save != nil && len(clip.Samples) > 0 {
		keep, stop := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer stop()
		saved, failed := save(keep, clip)
		if failed != nil {
			return errors.Join(PlainError("Crude could not save the recording: "+failed.Error()), err)
		}
		_ = down(voicelink.Down{Saved: &saved})
	}
	return err
}

// playAhead is how much sound a device holds before it plays.
const playAhead = 3 * time.Second

// RunPlay plays a clip on the device until its end, or until Cancel.
func RunPlay(ctx context.Context, clip audio.Clip, up <-chan voicelink.Up, down Down) error {
	down = serialized(down)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		defer cancel()
		for m := range inputs(ctx, up) {
			if m.Cancel {
				return
			}
		}
	}()
	samples := clip.At(audio.LinkRate).Samples
	step := audio.SamplesIn(100*time.Millisecond, audio.LinkRate)
	start := time.Now()
	for sent := 0; sent < len(samples); {
		n := min(step, len(samples)-sent)
		if err := down(voicelink.Down{Audio: audio.Bytes(samples[sent : sent+n]), State: voicelink.StateSpeaking}); err != nil {
			return err
		}
		sent += n
		if early := audio.Duration(sent, audio.LinkRate) - time.Since(start) - playAhead; early > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(early):
			}
		}
	}
	return down(voicelink.Down{Spoken: true, State: voicelink.StateListening})
}

// RunRelay uses separate listening and speech services. Both routes use
// Down.Heard for captions and Down.Call for actual agent input. A relay
// speaks the reply as the device streams it back (Up.Text). The
// person can interrupt the reply by speaking. u may be nil when no account
// can speak; replies are then only shown.
func RunRelay(ctx context.Context, c *Client, u Utterances, options TranscriptionOptions, up <-chan voicelink.Up, down Down) error {
	down = serialized(down)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var s *speaker
	if u != nil {
		s = newSpeaker(u, down)
	}
	interrupt := func() {
		if s != nil {
			// The device may still have queued sound after synthesis finishes.
			s.cancel()
			_ = down(voicelink.Down{Interrupted: true})
		}
	}
	l := newListener(ctx, c, options, down, interrupt)
	l.conversation = func(heard *voicelink.Text, clip audio.Clip, restored time.Time) error {
		m := voicelink.Down{Heard: heard, State: voicelink.StateListening}
		if text := strings.TrimSpace(heard.Text); text != "" {
			m.Call = &voicelink.Call{Request: text}
			if !restored.IsZero() {
				m.Call.Ago = time.Since(restored)
			}
			if options.Keep != nil {
				m.Call.Voice = options.Keep(ctx, clip)
			}
		}
		return down(m)
	}
	go func() {
		defer cancel()
		for m := range inputs(ctx, up) {
			if m.WordsLost {
				l.drop()
				_ = down(voicelink.Down{Notice: "The connection was lost. Please repeat what you said."})
			}
			if len(m.Audio) > 0 {
				l.hear(audio.Samples(m.Audio), m.Age)
			}
			if m.Commit {
				l.end()
			}
			if m.Cancel && s != nil {
				s.cancel()
			}
			if s != nil && (m.Text != "" || m.Flush) {
				s.add(m.Text, m.Flush)
			}
		}
	}()
	_ = down(voicelink.Down{State: voicelink.StateListening})
	errs := make(chan error, 2)
	go func() { errs <- l.run(ctx) }()
	if s != nil {
		go func() { errs <- s.run(ctx) }()
	}
	err := <-errs
	cancel()
	if s != nil {
		if other := <-errs; err == nil && !errors.Is(other, context.Canceled) {
			err = other
		}
	}
	return err
}

// RunRealtime connects the microphone and speakers to the same agent as chat.
// A provider tool call is only a return address; it never creates human input.
func RunRealtime(ctx context.Context, conv Conversation, up <-chan voicelink.Up, down Down, options TranscriptionOptions) error {
	down = serialized(down)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var capture *callerAudio
	if options.Keep != nil || options.Reread != nil {
		capture = &callerAudio{}
		if !options.PushToTalk {
			capture.segment = audio.NewSegmenter(audio.LinkRate, audio.Turns{Shortest: 60 * time.Millisecond, Silence: joinSpeech})
		}
	}
	options.pending = &pendingSpeech{capture: capture, wake: make(chan struct{}, 1), manual: options.PushToTalk}
	control := make(chan voicelink.Up)
	broken := make(chan error, 1)
	options.speech = &speechClock{start: time.Now()}
	// Captions can trail the microphone by seconds. Signal only a new
	// onset: steady background sound must not interrupt every answer.
	activity := make(chan struct{}, 1)
	go func() {
		var detector audio.Detector
		var active bool
		defer cancel()
		for m, samples := range options.pending.inputs(ctx, up) {
			var err error
			switch {
			case len(samples) > 0:
				if err = conv.Append(samples); err != nil {
					if errors.Is(err, errOffline) {
						err = nil // retained until the next media path is ready
					}
					break
				}
				capture.push(samples)
				if !options.PushToTalk {
					for frame := range slices.Chunk(samples, audio.FrameSamples) {
						speaking, quiet := detector.Speech(frame, audio.LinkRate)
						if speaking && quiet == 0 {
							options.speech.heard()
						}
						if quiet >= joinSpeech {
							detector.Reset()
							active = false
						}
						if !active && speaking && quiet == 0 {
							active = true
							select {
							case activity <- struct{}{}:
							default:
							}
						}
					}
				}
			case m.Typed != "":
				err = conv.Note(prompt.VoiceTyped(m.Typed))
			case m.Tell != "":
				err = conv.Note(prompt.VoiceAgentProgress(m.Tell, options.speech.start, time.Now()))
			case m.WordsLost:
				options.pending.forget() // before the sound that follows
				fallthrough
			default:
				select {
				case control <- m:
				case <-ctx.Done():
					return
				}
				if m.Cancel {
					err = conv.Interrupt(time.Duration(m.PlayedMS) * time.Millisecond)
				} else if m.Commit {
					err = conv.Commit()
				}
			}
			if err != nil {
				broken <- err
				return
			}
		}
	}()
	if err := down(voicelink.Down{State: voicelink.StateListening}); err != nil {
		return err
	}
	err := runDialogue(ctx, conv, down, control, activity, capture, options)
	select {
	case cause := <-broken: // the end of the dialogue only follows from it
		return cause
	default:
		return err
	}
}

func relayEvent(e Event, down Down) error {
	switch e.Kind {
	case EventAudio:
		m := voicelink.Down{Audio: audio.Bytes(e.Audio)}
		if audio.Level(e.Audio) > audio.AudibleLevel {
			// A call carries silence too while nobody speaks.
			m.State = voicelink.StateSpeaking
		}
		return down(m)
	case EventSpeechStarted:
		return down(voicelink.Down{Interrupted: true, State: voicelink.StateHearing})
	case EventSpeechStopped:
		return down(voicelink.Down{State: voicelink.StateThinking})
	case EventHeard:
		return down(voicelink.Down{Heard: &voicelink.Text{Text: e.Text, Final: e.Final, Replace: e.Replace, ItemID: e.ItemID}})
	case EventSaid:
		return down(voicelink.Down{Said: &voicelink.Text{Text: e.Text, Final: e.Final, Replace: e.Replace, ItemID: e.ItemID}})
	case EventReplyDone:
		return down(voicelink.Down{State: voicelink.StateListening})
	case EventError:
		return down(voicelink.Down{Notice: PublicError(e.Err)})
	case EventLost:
		return down(voicelink.Down{Interrupted: true, State: voicelink.StateReconnecting})
	case EventBack:
		return down(voicelink.Down{State: voicelink.StateListening})
	case EventClosed:
		if e.Err != nil {
			return e.Err
		}
		return errors.New("the live voice conversation ended")
	}
	return nil
}

// DelegateTool is the hand-off tool a live speech model receives.
func DelegateTool() Tool {
	return Tool{
		Name:        prompt.VoiceDelegateTool,
		Description: prompt.VoiceDelegateDescription,
		Parameters: json.RawMessage(fmt.Sprintf(`{"type":"object","properties":{"request":{"type":"string","description":%q}},"required":["request"]}`,
			prompt.VoiceDelegateRequest)),
	}
}

// --- speaker ---

// speaker turns streamed text into a queue of sentences and speaks them in
// order. cancel stops the current sentence and drops the rest.
type speaker struct {
	u    Utterances
	down Down

	mu         sync.Mutex
	sentences  Sentences
	queue      []string
	flush      bool // Spoken is owed once the queue empties
	generation uint64
	stop       context.CancelFunc
	wake       chan struct{}
}

func newSpeaker(u Utterances, down Down) *speaker {
	return &speaker{u: u, down: down, wake: make(chan struct{}, 1)}
}

func (s *speaker) add(text string, flush bool) {
	s.mu.Lock()
	s.queue = append(s.queue, s.sentences.Add(text)...)
	if flush {
		s.queue = append(s.queue, s.sentences.Flush()...)
		s.flush = true
	}
	s.mu.Unlock()
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// next takes the next sentence, or as many waiting sentences as a service
// that starts slowly wants at once. It runs under s.mu.
func (s *speaker) next() string {
	text := s.queue[0]
	s.queue = s.queue[1:]
	if u, ok := s.u.(interface{ Batch() int }); ok {
		for len(s.queue) > 0 && len(text)+1+len(s.queue[0]) <= u.Batch() {
			text += " " + s.queue[0]
			s.queue = s.queue[1:]
		}
	}
	return text
}

func (s *speaker) cancel() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.queue = nil
	s.sentences = Sentences{}
	s.flush = false
	s.generation++
	if s.stop != nil {
		s.stop()
	}
}

func (s *speaker) run(ctx context.Context) error {
	for {
		s.mu.Lock()
		if len(s.queue) == 0 {
			spoken := s.flush
			s.flush = false
			s.mu.Unlock()
			if spoken {
				if err := s.down(voicelink.Down{Spoken: true, State: voicelink.StateListening}); err != nil {
					return err
				}
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-s.wake:
			}
			continue
		}
		text := s.next()
		sayCtx, stop := context.WithCancel(ctx)
		s.stop = stop
		generation := s.generation
		s.mu.Unlock()
		// The device shows the words that it plays.
		_ = s.down(voicelink.Down{Said: &voicelink.Text{Text: text, Replace: true, Final: true}})
		var res *audio.Resampler
		err := s.u.Say(sayCtx, text, func(samples []int16, rate int) error {
			if rate != audio.LinkRate {
				if res == nil {
					res = audio.NewResampler(rate, audio.LinkRate)
				}
				samples = res.Process(samples)
			}
			s.mu.Lock()
			current := s.generation == generation
			s.mu.Unlock()
			if !current {
				return context.Canceled
			}
			return s.down(voicelink.Down{Audio: audio.Bytes(samples), State: voicelink.StateSpeaking})
		})
		if res != nil && sayCtx.Err() == nil {
			if tail := res.Flush(); len(tail) > 0 {
				_ = s.down(voicelink.Down{Audio: audio.Bytes(tail)})
			}
		}
		stop()
		s.mu.Lock()
		s.stop = nil
		s.mu.Unlock()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil && !errors.Is(err, context.Canceled) {
			if derr := s.down(voicelink.Down{Notice: "Crude could not speak a sentence: " + PublicError(err)}); derr != nil {
				return derr
			}
		}
	}
}

// --- listener ---

// listener cuts the person's audio into turns (or takes push-to-talk turns)
// and transcribes each turn in order.
type listener struct {
	ctx          context.Context
	client       *Client
	options      TranscriptionOptions
	down         Down
	onStart      func()
	conversation func(*voicelink.Text, audio.Clip, time.Time) error

	mu       sync.Mutex
	segment  *audio.Segmenter
	closed   bool    // no more turns follow
	held     []int16 // push-to-talk audio of the current turn
	restored time.Time
	turns    chan listenerTurn
	count    int
}

func newListener(ctx context.Context, c *Client, options TranscriptionOptions, down Down, onStart func()) *listener {
	return &listener{
		ctx: ctx, client: c, options: options, down: down, onStart: onStart,
		segment: audio.NewSegmenter(audio.LinkRate, options.Turns),
		turns:   make(chan listenerTurn, 16),
	}
}

type listenerTurn struct {
	samples  []int16
	restored time.Time
}

func (l *listener) hear(samples []int16, age time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return
	}
	if age > 0 && l.restored.IsZero() && audio.Level(samples) > audio.SpeechFloor {
		l.restored = time.Now().Add(-min(age, 2*time.Minute))
	}
	if l.options.PushToTalk {
		if len(l.held) == 0 {
			_ = l.down(voicelink.Down{State: voicelink.StateHearing})
		}
		l.held = append(l.held, samples...)
		return
	}
	for len(samples) > 0 {
		n := min(len(samples), audio.FrameSamples)
		segment := l.segment.Push(samples[:n])
		samples = samples[n:]
		if segment.Started {
			if l.onStart != nil {
				l.onStart()
			}
			_ = l.down(voicelink.Down{State: voicelink.StateHearing})
		}
		if segment.Ended {
			if segment.Dropped {
				l.restored = time.Time{}
				_ = l.down(voicelink.Down{State: voicelink.StateListening})
			} else {
				l.queue(segment.Audio)
			}
		}
	}
}

func (l *listener) end() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.options.PushToTalk {
		if len(l.held) == 0 {
			_ = l.down(voicelink.Down{Heard: &voicelink.Text{Final: true, Replace: true}, State: voicelink.StateListening})
			return
		}
		l.queue(l.held)
		l.held = nil
		return
	}
	if segment := l.segment.End(); segment.Ended && !segment.Dropped {
		l.queue(segment.Audio)
	}
}

// close ends the listener after the turns that wait.
func (l *listener) close() {
	l.end()
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.closed {
		l.closed = true
		close(l.turns)
	}
}

func (l *listener) drop() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.held = nil
	l.restored = time.Time{}
	l.segment.Cancel()
	_ = l.down(voicelink.Down{State: voicelink.StateListening})
}

// queue hands a finished turn to the transcription worker. A full queue
// means transcription is far behind the person; the turn is still kept by
// waiting, since dropping speech would lose what they said.
func (l *listener) queue(turn []int16) {
	select {
	case l.turns <- listenerTurn{samples: turn, restored: l.restored}:
		l.restored = time.Time{}
	case <-l.ctx.Done():
	}
}

func (l *listener) run(ctx context.Context) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case turn, ok := <-l.turns:
			if !ok {
				return nil
			}
			l.count++
			item := fmt.Sprintf("turn-%d", l.count)
			if err := l.down(voicelink.Down{State: voicelink.StateTranscribing}); err != nil {
				return err
			}
			req := l.options.Request
			req.Audio = audio.Clip{Samples: turn.samples, Rate: audio.LinkRate}
			t, err := l.client.Transcribe(ctx, req, func(text string) {
				_ = l.down(voicelink.Down{Heard: &voicelink.Text{Text: text, Replace: true, ItemID: item}})
			})
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				if derr := l.down(voicelink.Down{Notice: "Crude could not transcribe what you said: " + PublicError(err), State: voicelink.StateListening}); derr != nil {
					return derr
				}
				continue
			}
			heard := &voicelink.Text{Text: t.Text, Final: true, Replace: true, ItemID: item}
			if l.conversation != nil {
				if err := l.conversation(heard, req.Audio, turn.restored); err != nil {
					return err
				}
				continue
			}
			if err := l.down(voicelink.Down{Heard: heard, State: voicelink.StateListening}); err != nil {
				return err
			}
		}
	}
}
