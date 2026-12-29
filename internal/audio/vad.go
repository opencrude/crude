package audio

import (
	"math"
	"time"
)

// Turns configures voice activity detection. Zero fields take the defaults
// that the realtime speech services also use (300 ms of lead-in, 500 ms of
// silence to end a turn).
type Turns struct {
	// Silence ends a turn after this much quiet.
	Silence time.Duration
	// LeadIn keeps this much audio from before speech was detected, so a
	// soft first syllable is not lost.
	LeadIn time.Duration
	// Shortest drops sounds shorter than this as noise (a cough, a click).
	Shortest time.Duration
	// Longest ends a turn that has not paused, so one transcription request
	// stays within service limits.
	Longest time.Duration
}

func (t Turns) withDefaults() Turns {
	if t.Silence <= 0 {
		t.Silence = 500 * time.Millisecond
	}
	if t.LeadIn <= 0 {
		t.LeadIn = 300 * time.Millisecond
	}
	if t.Shortest <= 0 {
		t.Shortest = 200 * time.Millisecond
	}
	if t.Longest <= 0 {
		t.Longest = 5 * time.Minute
	}
	return t
}

// Detector finds speech in a stream of frames. It tracks the noise floor in
// decibels with the asymmetric minimum tracking of Martin's minimum-statistics
// noise estimation (fast down, slow up), and calls a frame speech when it
// stands well above that floor. Hysteresis and a hangover keep a word's
// quiet consonants inside the turn.
type Detector struct {
	floor     float64 // noise floor, dBFS
	primed    bool
	onset     int // consecutive loud frames
	quiet     time.Duration
	speaking  bool
	highpass  highpass
	frameRate int
}

const (
	onsetMargin = 11.0 // dB above the floor that starts speech
	holdMargin  = 6.0  // dB above the floor that keeps speech going
	// SpeechFloor is the minimum level in dBFS for a spoken turn.
	SpeechFloor  = -58.0
	onsetFrames  = 3
	floorRiseDB  = 0.04 // per frame while quiet: about 2 dB a second
	floorFallMix = 0.25
)

// Speech reports whether frame (mono samples at rate, about 10–30 ms) is
// part of speech, given the frames before it. silence is how long the
// signal has been below the hold level, for turn ending.
func (d *Detector) Speech(frame []int16, rate int) (speech bool, silence time.Duration) {
	if d.frameRate != rate {
		d.highpass = newHighpass(rate, 100)
		d.frameRate = rate
	}
	level := d.highpass.level(frame)
	if !d.primed {
		d.floor, d.primed = max(level, -90), true
	}
	// Echo suppression can replace a block with digital silence. It counts
	// toward the end of a turn, but is not a measurement of room noise.
	// Learning it as the new floor makes the returning room start a turn.
	if level > Silence {
		if level < d.floor {
			d.floor += (level - d.floor) * floorFallMix
		} else if !d.speaking {
			d.floor = min(d.floor+floorRiseDB, level)
		}
	}
	length := Duration(len(frame), rate)
	if !d.speaking {
		if level > d.floor+onsetMargin && level > SpeechFloor {
			d.onset++
		} else {
			d.onset = 0
		}
		if d.onset >= onsetFrames {
			d.speaking, d.quiet = true, 0
		}
		return d.speaking, 0
	}
	if level > d.floor+holdMargin && level > SpeechFloor {
		d.quiet = 0
	} else {
		d.quiet += length
	}
	return true, d.quiet
}

// Reset ends the current speech, keeping the learned noise floor.
func (d *Detector) Reset() {
	d.speaking, d.onset, d.quiet = false, 0, 0
}

// Gate finds the frames that hold only the noise of a room. A Detector must be
// sure of speech; a Gate must be sure of silence, so a doubt counts as sound.
// Use it where a lost word costs more than some noise.
type Gate struct {
	floor     float64 // noise floor, dBFS
	primed    bool
	highpass  highpass
	frameRate int
}

const (
	gateMargin = 3.0   // dB above the floor that can be sound
	gateFloor  = -80.0 // dBFS; nobody can understand less than this
	gateRiseDB = 0.02  // per frame: about 1 dB a second, also during speech
)

// Sound reports whether frame (mono samples at rate, about 10–30 ms) can hold
// more than the noise of the room, given the frames before it.
func (g *Gate) Sound(frame []int16, rate int) bool {
	if g.frameRate != rate {
		g.highpass, g.frameRate = newHighpass(rate, 100), rate
	}
	level := g.highpass.level(frame)
	if level <= Silence {
		return false // not a measurement of the room, see Detector.Speech
	}
	switch {
	case !g.primed:
		g.floor, g.primed = level, true
	case level < g.floor:
		g.floor += (level - g.floor) * floorFallMix
	default:
		g.floor = min(g.floor+gateRiseDB, level)
	}
	return level > g.floor+gateMargin && level > gateFloor
}

// highpass is a one-pole DC and rumble filter, so desk thumps and
// microphone offset do not read as speech energy.
type highpass struct {
	a       float64
	lastIn  float64
	lastOut float64
}

func newHighpass(rate, cutoff int) highpass {
	rc := 1 / (2 * math.Pi * float64(cutoff))
	dt := 1 / float64(max(rate, 1))
	return highpass{a: rc / (rc + dt)}
}

func (h *highpass) level(frame []int16) float64 {
	if len(frame) == 0 {
		return -96
	}
	var sum float64
	for _, s := range frame {
		x := float64(s) / 32768
		y := h.a * (h.lastOut + x - h.lastIn)
		h.lastIn, h.lastOut = x, y
		sum += y * y
	}
	rms := math.Sqrt(sum / float64(len(frame)))
	if rms < 1.0/65536 {
		return -96
	}
	return 20 * math.Log10(rms)
}

// Segmenter cuts a stream of speech into turns. Push it frames; it returns
// the events that the frame completes. A turn's audio includes its lead-in.
type Segmenter struct {
	turns    Turns
	rate     int
	detector Detector
	lead     []int16 // ring of recent audio before speech
	turn     []int16
	voiced   time.Duration // loud time in the current turn
	active   bool
}

// Segment is what a frame completed: the start of a turn, or its end with the
// turn's audio. Dropped is a turn shorter than Turns.Shortest.
type Segment struct {
	Started bool
	Ended   bool
	Dropped bool
	Audio   []int16
}

// NewSegmenter cuts turns from mono audio at rate.
func NewSegmenter(rate int, turns Turns) *Segmenter {
	return &Segmenter{turns: turns.withDefaults(), rate: rate}
}

// Push adds one frame and reports what it changed.
func (s *Segmenter) Push(frame []int16) Segment {
	speech, silence := s.detector.Speech(frame, s.rate)
	if !s.active {
		if !speech {
			s.lead = append(s.lead, frame...)
			if keep := SamplesIn(s.turns.LeadIn, s.rate); len(s.lead) > keep {
				s.lead = append(s.lead[:0], s.lead[len(s.lead)-keep:]...)
			}
			return Segment{}
		}
		s.active = true
		s.turn = append(append(s.turn[:0], s.lead...), frame...)
		s.lead = s.lead[:0]
		s.voiced = Duration(len(frame), s.rate)
		return Segment{Started: true}
	}
	s.turn = append(s.turn, frame...)
	if silence == 0 {
		s.voiced += Duration(len(frame), s.rate)
	}
	tooLong := Duration(len(s.turn), s.rate) >= s.turns.Longest
	if silence < s.turns.Silence && !tooLong {
		return Segment{}
	}
	return s.finish()
}

// End finishes the current turn now, as push-to-talk release does.
func (s *Segmenter) End() Segment {
	if !s.active {
		return Segment{}
	}
	return s.finish()
}

// Cancel drops the current turn without reporting it.
func (s *Segmenter) Cancel() {
	s.active = false
	s.turn = s.turn[:0]
	s.detector.Reset()
}

// Active reports whether a turn is in progress.
func (s *Segmenter) Active() bool { return s.active }

func (s *Segmenter) finish() Segment {
	audio := append([]int16(nil), s.turn...)
	s.active = false
	s.turn = s.turn[:0]
	s.detector.Reset()
	if s.voiced < s.turns.Shortest {
		return Segment{Ended: true, Dropped: true}
	}
	return Segment{Ended: true, Audio: audio}
}
