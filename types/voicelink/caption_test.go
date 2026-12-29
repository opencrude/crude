package voicelink

import "testing"

// Captions of real calls.
func TestCaptionsReadLikeWrittenText(t *testing.T) {
	for given, want := range map[string]string{
		" Okay , the readme says flight times for a walk .That's a typo.": "Okay, the readme says flight times for a walk. That's a typo.",
		". It never happens when I type slowly . Okay, carry on":          "It never happens when I type slowly. Okay, carry on",
		"I moved it ,so why is it ?Windows always breaks this .Is it":     "I moved it, so why is it? Windows always breaks this. Is it",
		"typed something else, and undo ... The letters":                  "typed something else, and undo... The letters",
		"put it in .env , not in .NET or .5 of it. The file is main.go":   "put it in .env, not in .NET or .5 of it. The file is main.go",
		"—come in, come in .¿Dónde está ?":                                "—come in, come in. ¿Dónde está?",
		" . ":                                                             "",
	} {
		if got := Tidy(given); got != want {
			t.Errorf("%q: got %q, want %q", given, got, want)
		}
	}
}
