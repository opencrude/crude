package viewmodel

import (
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/internal/providersim"
)

// goodbyeLab also runs the clock of the shell, which reads the last words.
type goodbyeLab struct{ voiceAgentLab }

func (lab *goodbyeLab) until(what string, ok func() bool) {
	lab.t.Helper()
	lab.voiceAgentLab.until(what, func() bool {
		lab.run(tea.Batch(lab.app.checkGoodbye(time.Now()), lab.app.sendHeldSpeech()))
		return ok()
	})
}

// A person said goodbye four times before the call ended. One goodbye must end
// it, the chat keeps the words, and only work in them reaches the agent.
func TestGoodbyeEndsTheCall(t *testing.T) {
	for _, tc := range []struct {
		name, words string
		speak       func(*testing.T, *voiceService, string)
		work        bool // the agent gets the words
	}{
		{"the voice answers it", "Okay, goodbye.", func(t *testing.T, s *voiceService, words string) { s.answers(t, "bye", words, "Bye!") }, false},
		{"the voice hands it over", "Okay, goodbye.", nil, false},
		{"no final caption", "Okay, goodbye.", func(t *testing.T, s *voiceService, words string) { s.hears(t, "bye", words) }, false},
		{"with work that is handed over", "Commit it, and goodbye.", nil, true},
		{"with work that is handed over and an answer", "Commit it, and goodbye.", func(t *testing.T, s *voiceService, words string) {
			s.sends(t, fmt.Sprintf(`{"type":"conversation.item.input_audio_transcription.completed","item_id":"bye","transcript":%q}`, words),
				`{"type":"response.function_call_arguments.done","call_id":"call-bye","name":"ask_agent","arguments":"{}"}`)
			s.ends(t, "Bye!")
		}, true},
		{"with work that the voice answers", "Commit it, and goodbye.", func(t *testing.T, s *voiceService, words string) { s.answers(t, "bye", words, "Will do. Bye!") }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got atomic.Int32
			shell, id, service, say := liveCall(t, t.TempDir(), func(r providersim.Request) providersim.Turn {
				if asksForStop(r) {
					return simulatedAnswer(`{"stop":false}`)
				}
				if strings.Contains(allText(r), tc.words) {
					got.Add(1)
				}
				return simulatedAnswer("I committed it.")
			})
			m := shell.app
			lab := &goodbyeLab{voiceAgentLab{t: t, shell: shell, app: m, id: id}}
			if tc.speak == nil {
				say(tc.words)
			} else {
				tc.speak(t, service, tc.words)
			}
			lab.until("the end of the call", func() bool { return m.voice.activity == "" })
			lab.until("the words in the chat", func() bool { return strings.Contains(chatText(m, id), tc.words) })
			if tc.work {
				lab.until("the work", func() bool { return got.Load() > 0 && !m.ws.AgentMgr().Node(id).IsActive() })
			}
			if n := got.Load(); (n > 0) != tc.work || n > 1 || m.ws.AgentMgr().Node(id).IsActive() {
				t.Errorf("the agent got the goodbye %d times, want work %t", n, tc.work)
			}
			if text := chatText(m, id); strings.Contains(text, "Bye!") && strings.Index(text, "Bye!") < strings.Index(text, tc.words) {
				t.Errorf("the answer stands above the words:\n%s", text)
			}
			if n := strings.Count(chatText(m, id), tc.words); n != 1 {
				t.Errorf("the chat has the words %d times:\n%s", n, chatText(m, id))
			}
		})
	}
}

// "Goodbye" can be the start of a longer sentence. The answer of the small model
// about the first word must not end the call then.
func TestWordsAfterAGoodbyeKeepTheCall(t *testing.T) {
	leaves := providersim.NewGate()
	defer leaves.Release()
	shell, id, service, _ := liveCall(t, t.TempDir(), func(providersim.Request) providersim.Turn { return simulatedAnswer("Yes.") })
	service.leaves.Store(leaves)
	m := shell.app
	lab := &goodbyeLab{voiceAgentLab{t: t, shell: shell, app: m, id: id}}
	service.hears(t, "one", "The goodbye")
	lab.until("the first reading", func() bool { return m.voice.goodbye.asked != "" })
	service.hears(t, "one", " screen shows a wrong name.")
	lab.until("all the words", func() bool { return strings.Contains(m.voice.status.Heard, "wrong name") })
	service.leaves.Store(nil)
	leaves.Release()
	end := time.Now().Add(700 * time.Millisecond)
	lab.until("time to end the call", func() bool { return time.Now().After(end) })
	if m.voice.call == nil || m.voice.goodbye.leaving {
		t.Fatal("half of a sentence ended the call")
	}
}

// The agent works on when the person leaves the call.
func TestGoodbyeKeepsTheWork(t *testing.T) {
	step := providersim.NewGate()
	defer step.Release()
	shell, id, service, say := liveCall(t, t.TempDir(), func(r providersim.Request) providersim.Turn {
		if asksForStop(r) {
			return simulatedAnswer(`{"stop":false}`)
		}
		return simulatedAnswer("The title is right now.").WithGate(step)
	})
	m := shell.app
	lab := &goodbyeLab{voiceAgentLab{t: t, shell: shell, app: m, id: id}}
	say("Fix the title.")
	lab.until("the running work", func() bool { return m.ws.AgentMgr().Node(id).IsActive() && !m.voice.pending })
	service.answers(t, "bye", "I have to go, goodbye.", "Bye!")
	lab.until("the end of the call", func() bool { return m.voice.activity == "" })
	if !m.ws.AgentMgr().Node(id).IsActive() {
		t.Fatal("the goodbye ended the work")
	}
	step.Release()
	lab.until("the result", func() bool { return strings.Contains(chatText(m, id), "The title is right now.") })
}
