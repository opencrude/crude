package viewmodel

import (
	"context"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/voicecall"
	"crude/types/voicelink"
)

// voiceGoodbye ends a call when the person says so. A live speech model only
// says goodbye back, and a person had to say it four times.
type voiceGoodbye struct {
	heardAt time.Time // when their caption changed last
	asked   string    // the words that were read last
	leaving bool      // the call ends now
	left    bool      // the call knows it
	work    bool      // the goodbye also holds work for the agent
	said    string    // the goodbye
}

const (
	// goodbyePause is how long a caption stays the same before it is read. It
	// can be short: more words make the answer void.
	goodbyePause = 250 * time.Millisecond
	// goodbyeTime bounds one reading. A later end of the call surprises.
	goodbyeTime = 6 * time.Second
	// goodbyeWorkTime is how long a call waits until the agent has the work.
	goodbyeWorkTime = time.Second
	// goodbyeLoud is the level of the wave while a person speaks.
	goodbyeLoud = 0.35
	// goodbyeWords is how much of a long turn can be its goodbye, in runes.
	goodbyeWords = 300
)

// voiceGoodbyeMsg tells if words end the call seq.
type voiceGoodbyeMsg struct {
	seq    uint64
	words  string
	said   string
	answer voicelink.Answer
}

// checkGoodbye asks a small model if the last words end the call.
func (m *App) checkGoodbye(now time.Time) tea.Cmd {
	v := &m.voice
	g := &v.goodbye
	if v.call == nil || v.activity != voicelink.ActivityConverse || g.leaving || g.heardAt.IsZero() || now.Sub(g.heardAt) < goodbyePause {
		return nil
	}
	said := lastRunes(v.status.Heard, goodbyeWords)
	words := onlyWords(said)
	host, ok := m.ws.(shellport.VoiceHost)
	if !ok || words == "" || words == g.asked {
		return nil
	}
	g.asked = words
	q := voicelink.Question{Leaving: true, Said: said, Before: v.status.Earlier, Heard: v.status.Said}
	if v.work.Active {
		q.Work = v.work.Now()
	} else if node := m.ws.AgentMgr().Node(v.agentID); node != nil && node.IsActive() {
		q.Work = "Work"
	}
	seq := v.seq
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, goodbyeTime)
		defer cancel()
		answer, err := host.ReadVoiceAnswer(ctx, q)
		if err != nil || !answer.Leave {
			return nil
		}
		return voiceGoodbyeMsg{seq: seq, words: words, said: said, answer: answer}
	})
}

// applyGoodbye ends the call, if the person said nothing more.
func (m *App) applyGoodbye(msg voiceGoodbyeMsg) tea.Cmd {
	v := &m.voice
	if msg.seq != v.seq || v.call == nil || v.goodbye.leaving {
		return nil
	}
	// The caption can be empty again, for the next words. Then only the
	// microphone tells if they come.
	if now := onlyWords(lastRunes(v.status.Heard, goodbyeWords)); now != msg.words && (now != "" || v.level > goodbyeLoud) {
		return nil
	}
	v.goodbye.leaving, v.goodbye.work, v.goodbye.said = true, msg.answer.Agent, msg.said
	c := m.goodbyeCheck()
	if c == nil || c.input == nil || c.sent {
		m.leaveCall()
		return nil
	}
	if !msg.answer.Agent {
		m.takeBackGoodbye(c)
		m.leaveCall()
		return nil
	}
	// The agent gets the work first, so that the chat shows it before the
	// goodbye of the voice.
	c.doubt = false
	seq := v.seq
	return tea.Batch(m.sendCheckedSpeech(c), tea.Tick(goodbyeWorkTime, func(time.Time) tea.Msg { return voiceLeaveMsg{seq} }))
}

// voiceLeaveMsg ends the call seq, also when the agent did not take the work.
type voiceLeaveMsg struct{ seq uint64 }

// leaveCall ends the call after the goodbye of the voice.
func (m *App) leaveCall() {
	if g := &m.voice.goodbye; g.leaving && !g.left {
		g.left = true
		answered := m.voice.replied
		m.voice.post(func(c *voicecall.Call) { c.Leave(answered) })
	}
}

// goodbyeCheck is the check of the words that said goodbye, or nil.
func (m *App) goodbyeCheck() *voiceCheck {
	if c := m.voice.check; c != nil && strings.Contains(onlyWords(c.said), m.voice.goodbye.asked) {
		return c
	}
	return nil
}

// goodbyeWork gives the agent the work that was in the goodbye, when the call
// ended before the speech model handed it over.
func (m *App) goodbyeWork() tea.Cmd {
	if g := &m.voice.goodbye; !g.leaving || !g.work {
		return nil
	}
	c := m.goodbyeCheck()
	if c == nil {
		c = m.newVoiceCheck()
		c.said, c.whole = m.voice.goodbye.said, true
	}
	return m.applyMissedWork(voiceMissedMsg{check: c, answer: voicelink.Answer{Agent: true}})
}

// takeBackGoodbye keeps a goodbye from the agent, which would start to work on
// it. The chat still gets the words.
func (m *App) takeBackGoodbye(c *voiceCheck) {
	c.input, c.doubt, c.needless = nil, false, false
	if id := m.voice.handoff; id != "" {
		m.voice.handoff = ""
		m.voice.post(func(call *voicecall.Call) { call.Declined(id) })
	}
}

// lastRunes returns the end of text from the start of a word.
func lastRunes(text string, most int) string {
	runes := []rune(text)
	if len(runes) <= most {
		return text
	}
	_, rest, found := strings.Cut(string(runes[len(runes)-most:]), " ")
	if !found {
		return string(runes[len(runes)-most:])
	}
	return rest
}
