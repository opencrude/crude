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
)

type micFrame struct {
	pcm []int16
	at  time.Time // zero for silence and for the end of a push-to-talk turn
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
	recovered                  time.Time
}

// pause is called before the lost connection is released for replacement.
func (b *pendingSpeech) pause() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.offline, b.playing, b.sent = true, false, 0
	b.recovered = time.Time{}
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
	clear(b.frames[:b.sent])
	b.frames = b.frames[b.sent:]
	b.sent = 0
	b.quiet = min(b.quiet, len(b.frames))
	b.overflow = false
	at := b.recovered
	b.recovered = time.Time{}
	return at
}

// keep returns true if the packet must wait for the replacement path.
func (b *pendingSpeech) keep(samples []int16) bool {
	commit := len(samples) == 0
	f := micFrame{pcm: samples}
	if !commit {
		if b.manual {
			if audio.Level(samples) > audio.SpeechFloor {
				f.at = time.Now()
			}
		} else {
			speaking, pause := b.detector.Speech(samples, audio.LinkRate)
			if speaking && pause == 0 {
				f.at = time.Now()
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
		if !b.playing || b.sent == 0 {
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
	frame := b.frames[b.sent]
	b.sent++
	if !frame.at.IsZero() {
		b.recovered = frame.at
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
					for pcm := range slices.Chunk(m.Audio, 2*audio.FrameSamples) {
						samples := audio.Samples(pcm)
						if len(samples) > 0 && !b.keep(samples) && !yield(voicelink.Up{}, samples) {
							return
						}
					}
				} else if (!m.Commit || !b.keep(nil)) && !yield(m, nil) {
					return
				}
			}
		}
	}
}
