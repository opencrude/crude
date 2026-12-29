package workspace

import (
	"slices"
	"testing"

	"crude/types/voicelink"
)

func TestVoiceAnswerAcceptsOnlyWhatTheRequestOffers(t *testing.T) {
	permission := voicelink.Question{Choices: []voicelink.Choice{{ID: "allow"}, {ID: "deny"}}}
	questions := voicelink.Question{Items: []voicelink.Item{{Question: "Which one?"}, {Question: "Why?"}}}
	for _, c := range []struct {
		q       voicelink.Question
		text    string
		choice  string
		items   []string
		refused bool
		agent   bool
		leave   bool
	}{
		{q: permission, text: `{"choice":"allow"}`, choice: "allow"},
		{q: permission, text: "```json\n{\"choice\":\"deny\"}\n```", choice: "deny"},
		{q: permission, text: `{"choice":""}`},
		{q: permission, text: `{"choice":"always"}`, refused: true},
		{q: permission, text: `I think so`, refused: true},
		{q: questions, text: `{"items":["The left one",""]}`, items: []string{"The left one", ""}},
		{q: questions, text: `{"items":["",""]}`},
		{q: questions, text: `{"items":["a","b","c"]}`, refused: true},
		{q: voicelink.Question{Handed: true}, text: `{"agent":false}`},
		{q: voicelink.Question{Handed: true, Work: "Edit"}, text: `{"agent":true}`, agent: true},
		{q: voicelink.Question{Handed: true}, text: `{}`, refused: true},
		{q: voicelink.Question{Handed: true}, text: `{"stop":false}`, refused: true},
		{q: voicelink.Question{Leaving: true, Work: "Edit"}, text: `{"leave":true}`, leave: true},
		{q: voicelink.Question{Leaving: true}, text: `{"leave":true,"agent":true}`, leave: true, agent: true},
		{q: voicelink.Question{Leaving: true}, text: `{"leave":false,"agent":true}`},
		{q: voicelink.Question{Leaving: true}, text: `Goodbye!`, refused: true},
	} {
		got, err := parseVoiceAnswer(c.q, c.text)
		if (err != nil) != c.refused || got.Choice != c.choice || got.Agent != c.agent || got.Leave != c.leave || !slices.Equal(got.Items, c.items) {
			t.Errorf("%s = %+v, %v", c.text, got, err)
		}
	}
}
