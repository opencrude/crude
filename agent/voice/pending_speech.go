package voice

import (
	"context"
	"slices"
	"sync"
	"time"

	"crude/internal/audio"
	"crude/types/voicelink"
)

// A socket may accept sound for seconds before it detects a lost peer.
// Keep only the unconfirmed part of this call. Never repeat a handoff.
const (
	retryFrames = int(30 * time.Second / audio.FrameDuration)
	quietFrames = int(500 * time.Millisecond / audio.FrameDuration)
	// gapFrames is the least speech in a gap that goes out again. "Stop" is
	// longer.
	gapFrames = int(200 * time.Millisecond / audio.FrameDuration)
	// After a gap, captions of words before it come at once, and captions of
	// the words in it came within three seconds.
	gapCaptions = 500 * time.Millisecond
	gapLimit    = 4 * time.Second
	// The microphone brings a frame each 20 ms, also in silence. A longer wait
	// is a gap between the device and the core.
	micStill  = 300 * time.Millisecond
	micSteady = 50
	// pauseFrames is the silence that ends the words before a gap.
	pauseFrames = int(captionPause / audio.FrameDuration)
	// restFrames is more than the end of a word that the detector still holds.
	restFrames = 5
)

type micFrame struct {
	pcm      []int16
	restored bool
	at       time.Time // zero for silence and for the end of a push-to-talk turn
}

// The input worker owns the detector and timer. Only the conversation
// worker can mark a connection lost or a group of words complete. Nothing
// here outlives the open microphone. No provider call holds mu.
type pendingSpeech struct {
	mu                         sync.Mutex
	wake                       chan struct{}
	frames                     []micFrame
	sent, quiet                int
	offline, playing, overflow bool
	manual, dropping           bool
	ended, commitSent          bool
	detector                   audio.Detector
	capture                    *callerAudio
	// The last gap in the sound of the service, zero when captions followed.
	gapFrom, gapTo time.Time
	// The last frame of the microphone, how many came in their rhythm, and the
	// silent ones since the last speech. Some devices send their sound in large
	// pieces, so a gap means something only after micSteady frames.
	micAt              time.Time
	micFrames, micMute int
	// A gap cut a sentence. rest counts the frames of speech after it, and
	// restFrom and restTo tell when the service got them.
	halved           bool
	rest             int
	restFrom, restTo time.Time
}

// cutOff reports that the device cannot tell now if the person speaks. Speech
// stops for the service then, and it takes half a sentence for a whole one: in
// one real call "How many minutes are" started work.
func (b *pendingSpeech) cutOff() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.manual || b.micFrames < micSteady {
		return false
	}
	if time.Since(b.micAt) >= micStill {
		return b.halved || b.micMute < pauseFrames
	}
	// The captions of the rest come later than its sound.
	return b.halved && (b.rest < restFrames || b.playing || time.Since(b.restTo) < gapLimit)
}

// listen follows the microphone, also while its sound waits for the service.
func (b *pendingSpeech) listen(speech bool) {
	now := time.Now()
	if wait := now.Sub(b.micAt); wait >= micStill && b.micFrames >= micSteady {
		if !b.halved {
			b.halved = b.micMute < pauseFrames
			b.rest, b.restFrom, b.restTo = 0, time.Time{}, time.Time{}
		}
	} else if wait >= audio.FrameDuration/2 {
		b.micFrames++
	}
	b.micAt = now
	if speech {
		b.micMute = 0
		b.rest++
	} else if b.micMute++; b.micMute >= pauseFrames && b.rest < restFrames {
		b.halved = false // the sentence was whole
	}
}

// served notes speech that goes to the service now.
func (b *pendingSpeech) served() {
	b.restTo = time.Now()
	if b.restFrom.IsZero() {
		b.restFrom = b.restTo
	}
}

// forget drops the sentence that a gap cut. The person says it again.
func (b *pendingSpeech) forget() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.halved = false
	b.frames, b.sent, b.quiet, b.overflow = nil, 0, 0, false
}

// stoodStill notes a gap that ends now.
func (b *pendingSpeech) stoodStill(gap time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	if b.gapTo.IsZero() {
		b.gapFrom = now.Add(-gap)
	}
	b.gapTo = now
}

// captioned notes that the service hears the person.
func (b *pendingSpeech) captioned() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if time.Since(b.gapTo) >= gapCaptions {
		b.gapTo = time.Time{}
	}
	// The captions of the first half can come after the gap too.
	if !b.restFrom.IsZero() && time.Since(b.restFrom) >= gapCaptions {
		b.halved = false
	}
}

// repeat plays speech again that fell into a gap and got no caption. In one
// real call, "Wait, what exactly does that do?" went into a gap of two seconds
// and never reached the service. During a gap no reply plays, so this speech is
// not an echo. It goes out again only once.
func (b *pendingSpeech) repeat() {
	if b.gapTo.IsZero() || b.manual || b.offline || b.playing {
		return
	}
	last, first, count := b.gapTo, 0, 0
	for i, f := range b.frames[:b.sent] {
		if f.at.IsZero() {
			continue
		}
		if last = f.at; f.restored || f.at.Before(b.gapFrom) || f.at.After(b.gapTo) {
			continue
		}
		if count++; count == 1 {
			first = i
		}
	}
	if time.Since(last) < gapLimit || time.Since(b.gapTo) < gapLimit {
		return
	}
	b.gapTo = time.Time{}
	if count < gapFrames {
		return
	}
	// The sentence can start before the gap. Keep the pause before it.
	for quiet := 0; first > 0 && quiet < int(joinSpeech/audio.FrameDuration); first-- {
		if quiet++; !b.frames[first-1].at.IsZero() {
			quiet = 0
		}
	}
	b.sent, b.playing = first, true
	if b.capture != nil {
		b.capture.take() // the recording has these words only once
	}
	select {
	case b.wake <- struct{}{}:
	default:
	}
}

// pause is called before the lost connection is released for replacement.
func (b *pendingSpeech) pause() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.offline, b.playing, b.sent = true, false, 0
	b.commitSent = false
}

func (b *pendingSpeech) resume() (waiting, lost bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.offline = false
	if b.overflow || b.quiet == len(b.frames) {
		lost = b.overflow
		if lost && !b.ended {
			b.dropping = true
		}
		b.frames = nil
		b.sent, b.quiet, b.overflow = 0, 0, false
		return false, lost
	}
	b.playing = true
	select {
	case b.wake <- struct{}{}:
	default:
	}
	return true, false
}

// acknowledge retires only frames already sent, never speech still queued
// behind them. The original capture time follows its own request.
func (b *pendingSpeech) acknowledge() time.Time {
	if b == nil {
		return time.Time{}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.manual && !b.commitSent {
		return time.Time{}
	}
	b.commitSent = false
	end := b.confirmed()
	var at time.Time
	for _, frame := range b.frames[:end] {
		if frame.restored && !frame.at.IsZero() && (at.IsZero() || frame.at.Before(at)) {
			at = frame.at
		}
	}
	if end < b.sent && b.capture != nil {
		b.capture.split()
	}
	clear(b.frames[:end])
	b.frames = b.frames[end:]
	b.sent -= end
	b.quiet = min(b.quiet, len(b.frames))
	b.overflow = false
	return at
}

// A final can arrive in the middle of the next phrase. A service clock
// is not a microphone position. Keep the open phrase with its lead-in,
// but never rewind a completed request or an explicit push-to-talk turn.
func (b *pendingSpeech) confirmed() int {
	if b.manual {
		return b.sent
	}
	const pause = int(joinSpeech / audio.FrameDuration)
	start := b.sent
	for start > 0 && b.frames[start-1].at.IsZero() {
		start--
	}
	if start == 0 || b.sent-start >= pause {
		return b.sent
	}
	quiet := 0
	for i := start - 1; i >= 0; i-- {
		if b.frames[i].at.IsZero() {
			quiet++
			continue
		}
		if quiet >= pause {
			return i + 1
		}
		quiet = 0
	}
	return b.sent
}

// keep returns true if the packet must wait for the replacement path.
func (b *pendingSpeech) keep(samples []int16, age time.Duration) bool {
	commit := len(samples) == 0
	f := micFrame{pcm: samples, restored: age > 0}
	if !commit {
		if b.manual {
			if audio.Level(samples) > audio.SpeechFloor {
				f.at = time.Now().Add(-age)
			}
		} else {
			speaking, pause := b.detector.Speech(samples, audio.LinkRate)
			if speaking && pause == 0 {
				f.at = time.Now().Add(-age)
			}
			if pause >= joinSpeech {
				b.detector.Reset()
			}
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.playing && b.sent == len(b.frames) {
		b.playing = false
	}
	if !commit {
		b.listen(!f.at.IsZero())
	}
	b.repeat()
	// A page can deliver more than one saved frame per tick. The same
	// clock as provider recovery paces them, without replaying sent audio.
	if f.restored && !b.offline && !b.playing {
		b.playing = true
		select {
		case b.wake <- struct{}{}:
		default:
		}
	}
	wait := b.offline || b.playing
	if commit || !b.manual && f.at.IsZero() && b.quiet+1 >= quietFrames {
		b.ended = true
	} else if !f.at.IsZero() {
		b.ended = false
	}
	if commit && !wait {
		b.commitSent = true
	}
	if b.dropping {
		// Never send just the tail of a request that crossed the limit.
		if f.at.IsZero() {
			b.quiet++
		} else {
			b.quiet = 0
		}
		if b.ended {
			b.dropping = false
			b.quiet = 0
		}
		return true
	}
	// Retain a short pause, not the whole idle time between sentences.
	if !commit && f.at.IsZero() && b.quiet >= quietFrames {
		// Speech detection trails the first consonant. Slide the retained
		// silence so the next onset has its real lead-in, not old silence.
		length := quietFrames
		if wait {
			length = min(length, len(b.frames)-b.sent)
		}
		if length > 0 {
			tail := b.frames[len(b.frames)-length:]
			copy(tail, tail[1:])
			tail[len(tail)-1] = f
		}
		return wait
	}
	if commit && b.quiet == len(b.frames) {
		return wait
	}
	if len(b.frames) >= retryFrames {
		b.overflow = true
		if b.sent == 0 {
			return wait
		}
		b.frames[0] = micFrame{}
		b.frames = b.frames[1:]
		b.sent--
	}
	if !commit && f.at.IsZero() {
		b.quiet++
	} else {
		b.quiet = 0
	}
	b.frames = append(b.frames, f)
	if !wait {
		b.sent++
		if !f.at.IsZero() {
			b.served()
		}
	}
	return wait
}

func (b *pendingSpeech) next() (micFrame, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.playing || b.sent == len(b.frames) {
		b.playing = false
		return micFrame{}, false
	}
	b.frames[b.sent].restored = true
	frame := b.frames[b.sent]
	b.sent++
	if !frame.at.IsZero() {
		b.served()
	}
	if len(frame.pcm) == 0 {
		b.commitSent = true
	}
	return frame, true
}

// One writer sends both restored and fresh samples. Bursts and even 2x
// playback lost words on WebRTC. Do not delay typed input or Stop.
func (b *pendingSpeech) inputs(ctx context.Context, up <-chan voicelink.Up) func(func(voicelink.Up, []int16) bool) {
	return func(yield func(voicelink.Up, []int16) bool) {
		var tick *time.Ticker
		var due <-chan time.Time
		defer func() {
			if tick != nil {
				tick.Stop()
			}
		}()
		for {
			select {
			case <-ctx.Done():
				return
			case <-b.wake:
				if tick != nil {
					tick.Stop()
				}
				tick = time.NewTicker(audio.FrameDuration)
				due = tick.C
			case <-due:
				if frame, ok := b.next(); !ok {
					tick.Stop()
					due = nil
				} else if ctx.Err() != nil || !yield(voicelink.Up{Commit: len(frame.pcm) == 0}, frame.pcm) {
					return
				}
			case m, ok := <-up:
				if !ok {
					return
				}
				if len(m.Audio) > 0 {
					age := min(max(m.Age, 0), 2*time.Minute)
					for pcm := range slices.Chunk(m.Audio, 2*audio.FrameSamples) {
						samples := audio.Samples(pcm)
						if len(samples) > 0 && !b.keep(samples, age) && !yield(voicelink.Up{}, samples) {
							return
						}
						age = max(0, age-audio.FrameDuration)
					}
				} else if (!m.Commit || !b.keep(nil, 0)) && !yield(m, nil) {
					return
				}
			}
		}
	}
}
