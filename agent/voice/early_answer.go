package voice

import (
	"strings"
	"time"

	"crude/internal/audio"
)

// earlyAnswer is the start of a new answer that came in the last words of the
// person, after an interruption. The service answers "Thank you" while they
// still say "and good night", and a caption comes up to a second before its
// sound. The start waits until the quiet shows that they finished. Without it
// a real call showed "welcome—goodnight.".
type earlyAnswer struct {
	events []Event
	bytes  int
	sound  time.Time        // when its first sound came
	until  <-chan time.Time // when the quiet can be long enough
}

// includes reports that e belongs to the start that waits. Sound before the
// first sound of the answer is the end of the answer that they cut.
func (a *earlyAnswer) includes(e Event) bool {
	return len(a.events) > 0 && (e.Kind != EventAudio || !a.sound.IsZero())
}

// keep is false when the start is too long to wait.
func (a *earlyAnswer) keep(e Event, quiet time.Duration) bool {
	if a.bytes += len(e.Text); a.bytes > maxDialogue || len(a.events) >= 512 {
		return false
	}
	if e.Kind == EventAudio && a.sound.IsZero() {
		a.sound = time.Now()
	}
	a.events = append(a.events, e)
	a.wait(quiet)
	return true
}

func (a *earlyAnswer) wait(quiet time.Duration) {
	a.until = time.After(max(joinSpeech-quiet, audio.FrameDuration))
}

// spokenOver reports that the person spoke after the answer began to sound. It
// answered only a part of what they say.
func (a *earlyAnswer) spokenOver(quiet time.Duration) bool {
	return !a.sound.IsZero() && quiet < time.Since(a.sound)
}

// skip notes the events of a cut reply that nobody hears.
func (r *spokenReply) skip(events []Event) {
	for _, e := range events {
		switch e.Kind {
		case EventSaid:
			r.endMS = max(r.endMS, e.endMS)
			r.clipped = !e.Final && e.ItemID == ""
		case EventReplyDone:
			r.ended = true
		}
	}
}

// audible reports words or sound that a person would notice.
func audible(e Event) bool {
	return e.Kind == EventSaid && worded(e.Text) || e.Kind == EventAudio && audio.Level(e.Audio) > audio.AudibleLevel
}

// partOf reports that a final caption has only the start or the end of the
// words before it. In a real call ", it's Tuesday." came after "Yes, it's
// Tuesday.".
func partOf(final, words string) bool {
	final, words = strings.Join(strings.Fields(final), ""), strings.Join(strings.Fields(words), "")
	return strings.HasPrefix(words, final) || strings.HasSuffix(words, final)
}
