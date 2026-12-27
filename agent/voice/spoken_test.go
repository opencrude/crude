package voice

import (
	"strings"
	"testing"
)

func TestSpokenFromFindsTheInterruptedSentence(t *testing.T) {
	const text = "One is **done**.\nTwo has `code`. Three waits"
	for said, want := range map[string]string{
		"One is done.":              text,
		"Two has code. Three waits": "Two has `code`. Three waits",
		"Three waits":               "Three waits",
	} {
		if at := SpokenFrom(text, said); at < 0 || strings.TrimSpace(text[at:]) != want {
			t.Errorf("%q starts at %d", said, at)
		}
	}
	if at := SpokenFrom(text, "Other words."); at != -1 {
		t.Errorf("unknown words start at %d", at)
	}
}
