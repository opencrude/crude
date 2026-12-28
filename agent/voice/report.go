package voice

import (
	"strings"
	"time"

	"crude/internal/audio"
)

// A report waits longer than a local join between two transcript items.
// This does not delay a direct answer, microphone or work admission.
const reportPause = 700 * time.Millisecond

// reportProgress belongs to one playback, not to the underlying task.
// Keep the source as well as captions: a voice model may paraphrase them.
type reportProgress struct {
	text, caption string
	samples       int
}

func (p *reportProgress) observe(e Event) {
	switch e.Kind {
	case EventAudio:
		p.samples += len(e.Audio)
	case EventSaid:
		if e.Replace && e.Text != "" {
			p.caption = ""
		}
		if len(p.caption)+len(e.Text) <= maxDialogue {
			p.caption += e.Text
		}
	}
}

// A caption can arrive before its sound. Start over for very short cuts.
// Otherwise skip only whole sentences that match the spoken prefix. Never
// use a report as a prompt or continue from the middle of a word.
func (p reportProgress) remaining(played time.Duration) string {
	if played < 2*time.Second || p.samples == 0 {
		return p.text
	}
	if played < audio.Duration(p.samples, audio.LinkRate)-audio.FrameDuration {
		return p.text
	}
	heard := strings.TrimSpace(p.caption)
	var parts Sentences
	sentences := parts.Add(p.text)
	sentences = append(sentences, parts.Flush()...)
	for i, part := range sentences {
		after, ok := strings.CutPrefix(heard, part)
		if !ok {
			if i == 0 && played >= 5*time.Second {
				return ""
			}
			return strings.Join(sentences[i:], " ")
		}
		heard = strings.TrimSpace(after)
	}
	return ""
}
