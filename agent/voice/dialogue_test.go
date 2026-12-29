package voice

import (
	"slices"
	"testing"

	"crude/types/voicelink"
)

func TestWordsOfOneSpeakerAreOneLine(t *testing.T) {
	said := func(text string, cut bool) utterance {
		return utterance{Assistant: true, Text: text, cut: cut}
	}
	heard := func(text string) utterance { return utterance{Text: text} }
	var lines []voicelink.Line
	for _, u := range []utterance{
		heard(" What is the capital"), heard(" of Australia again ?"),
		said("I’ll leave your export and test it with a", true), said(" file— Canberra.", false),
		heard("Ha"), said("Got it, the", true),
	} {
		lines = write(lines, u)
	}
	want := []voicelink.Line{
		{Text: "What is the capital of Australia again?"},
		{Assistant: true, Text: "I’ll leave your export and test it with a file— Canberra."},
		{Text: "Ha"},
		{Assistant: true, Text: "Got it, the…"},
	}
	if !slices.Equal(lines, want) {
		t.Errorf("got  %+v\nwant %+v", lines, want)
	}
}
