package voice

import (
	"context"
	"strings"
	"time"
	"unicode"

	"crude/internal/audio"
	"crude/types/voicelink"
)

// A live service can lose a part of what the person said, for example in a gap
// of the network, and then it answers the rest: "Okay", and not "Okay. Go
// ahead, then". The recording has all of the words.
const (
	// Quick speech has about 18 letters in a second of sound, and slow speech
	// 7. A caption with fewer letters than this does not have all the words.
	thinCaption = 5
	// thinSound is the least sound to judge. A hum is shorter.
	thinSound = time.Second
	// rereadTime bounds the wait of the chat for the words.
	rereadTime = 4 * time.Second
)

// reread returns lines with all the words of the recording, and these words,
// if the service heard only a part of them. Else it returns lines and nothing.
// Noise can become invented words, so the words that the service heard must be
// in the text too.
func (o TranscriptionOptions) reread(ctx context.Context, lines []voicelink.Line, clip audio.Clip) ([]voicelink.Line, string) {
	at := -1
	for i, line := range lines {
		if !line.Assistant {
			if at >= 0 {
				return lines, "" // the recording is of more than one turn
			}
			at = i
		}
	}
	if o.Reread == nil || at < 0 || !thin(lines[at].Text, clip) {
		return lines, ""
	}
	ctx, cancel := context.WithTimeout(ctx, rereadTime)
	defer cancel()
	text, err := o.Reread(ctx, clip)
	known, all := spacedWords(lines[at].Text), spacedWords(text)
	if err != nil || len(all) <= len(known) || !strings.Contains(all, known) {
		return lines, ""
	}
	full := append([]voicelink.Line(nil), lines...)
	full[at].Text = strings.TrimSpace(text)
	return full, full[at].Text
}

// spacedWords is text without marks and capitals, with a space around each word.
func spacedWords(text string) string {
	words := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.IsMark(r) })
	return " " + strings.Join(words, " ") + " "
}

// thin reports a caption that is much too short for the sound of its words.
func thin(caption string, clip audio.Clip) bool {
	sound := clip.Voiced()
	count := 0
	for _, r := range letters(caption) {
		count++
		if unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul) {
			count += 2 // one of these is a syllable or a word
		}
	}
	return sound >= thinSound && float64(count) < thinCaption*sound.Seconds()
}
