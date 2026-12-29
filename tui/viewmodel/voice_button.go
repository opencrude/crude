package viewmodel

import (
	"fmt"
	"math"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/voice"
	"crude/internal/audio"
	"crude/tui/screens/shellfooter"
	"crude/tui/screens/shellinput"
	"crude/tui/ui"
	"crude/tui/voicecall"
	"crude/types/setting"
	"crude/types/statuscenter"
	"crude/types/voicelink"
)

// voice_button.go puts a spoken conversation on the composer's one button.
// Without a draft the button starts the conversation, sends the person's
// turn, takes the turn back or ends the conversation. A draft always turns it
// into Send again. The empty field shows who speaks.

const (
	voiceTalkAction  = shellinput.ActionTalk
	voiceTurnsAction = shellinput.ActionTurns
	// voiceFrame spaces the steps of the wave.
	voiceFrame = 50 * time.Millisecond
	// voiceWordsGlow is how long new words stay bright.
	voiceWordsGlow = 1200 * time.Millisecond
)

func isVoiceButton(action string) bool {
	return action == voiceTalkAction || action == voiceTurnAction || action == voiceFooterAction
}

func (m *App) voiceConversation(agentID string) bool {
	return agentID != "" && m.voice.activity == voicelink.ActivityConverse && m.voice.agentID == agentID
}

// takesTurns reports a call that is open and does not end now. Only then the
// person can send a turn or change how turns work.
func (v *voiceFeature) takesTurns() bool {
	return v.call != nil && v.status.Ready.Account != "" && !v.goodbye.leaving
}

// voicePrimary is the composer's button for an empty draft of agent id.
func (m *App) voicePrimary(id string) (shellfooter.Segment, bool) {
	s := shellfooter.Segment{FillRole: ui.ColorAccent, Pill: true, Primary: true, Attention: true, Priority: -1, TargetID: m.voiceTarget()}
	switch {
	case len(m.composer.input.SnapshotReferenceIDs()) > 0:
		return s, false // the attached files wait for a message
	case m.voiceConversation(id) && m.voice.manual && m.voice.takesTurns() && (m.voice.status.Open || !m.voice.status.Turn):
		s.Text, s.Action = "Talk", voiceTalkAction
		if m.voice.status.Turn {
			s.Text, s.Action = "Send", voiceTurnAction
		}
	case m.voiceConversation(id), m.voice.activity == voicelink.ActivityTranscribe:
		s.Text, s.Action, s.FillRole = "End", voiceFooterAction, ui.ColorError
	default:
		if _, sound := m.voiceDevices(); !sound || !m.chat.talkAvailable {
			return s, false
		}
		s.Text, s.Action, s.TargetID = "Talk", voiceTalkAction, fmt.Sprintf("%d:%q", m.workspaces.switchGen.Load(), id)
	}
	return s, true
}

// pressVoice runs the button. The caller checked its target.
func (m *App) pressVoice(action string) tea.Cmd {
	switch {
	case action == voiceFooterAction:
		m.stopVoice()
	case !m.voiceConversation(m.activeAgentTabID()):
		return m.toggleVoiceTalk()
	case action == voiceTurnAction:
		m.voice.post((*voicecall.Call).EndTurn)
	case action == voiceTalkAction:
		m.voice.post((*voicecall.Call).TakeTurn)
	}
	m.forceFrame()
	return nil
}

// voiceEnter lets Enter on an empty draft send the spoken turn or take the
// next one, as the button does. It never starts or ends a conversation.
func (m *App) voiceEnter(msg tea.KeyPressMsg) (tea.Cmd, bool) {
	id := m.activeAgentTabID()
	if msg.Code != tea.KeyEnter || msg.Mod != 0 || m.composer.input.HasDraftText() || !m.voiceConversation(id) || !m.voice.manual {
		return nil, false
	}
	s, ok := m.voicePrimary(id)
	if !ok || s.Action == voiceFooterAction {
		return nil, false
	}
	return m.pressVoice(s.Action), true
}

// voiceControls are the footer's controls beside Stop voice that the composer
// does not show: how turns work, or the turn itself where the composer's
// button is busy with a draft.
func (m *App) voiceControls(shown shellinput.VoiceControls) []shellfooter.Segment {
	if m.voice.activity != voicelink.ActivityConverse || !m.voice.takesTurns() {
		return nil
	}
	s := shellfooter.Segment{TargetID: m.voiceTarget(), Pill: true, FillRole: ui.ColorDiffHunk, Active: true}
	busy := !shown.Primary && (m.composer.input.HasDraftText() || m.compactShell() && !m.phoneChrome())
	switch {
	case m.voice.manual && busy && m.voice.status.Turn:
		// The button beside the draft sends the draft, so this one looks different.
		s.Text, s.Action, s.Icon = "End turn", voiceTurnAction, "\uf00c"
	case m.voice.manual && busy:
		s.Text, s.Action, s.Icon = "Talk", voiceTalkAction, "\uf130"
	case shown.Turns:
		return nil
	case m.voice.manual:
		s.Text, s.Action, s.Icon, s.Detail = "Use hands-free", voiceTurnsAction, "\uf0ec", "Switch to hands-free"
	default:
		s.Text, s.Action, s.Icon, s.Detail = "Use push to talk", voiceTurnsAction, "\uf0ec", "Switch to push to talk"
	}
	return []shellfooter.Segment{s}
}

// voicePanelControls are the controls of the conversation that the composer
// shows. The footer has the others.
func (m *App) voicePanelControls() shellinput.VoiceControls {
	if m.phoneChrome() || m.panes.layout == nil || !m.voiceConversation(m.activeAgentTabID()) {
		return shellinput.VoiceControls{}
	}
	g := m.panes.layout.groups[m.Win.ActiveGroup()]
	if g == nil || g.view == nil || g.view.input == nil || g.input.Empty() {
		return shellinput.VoiceControls{}
	}
	return g.view.input.VoicePanel()
}

// switchVoiceTurns changes between hands-free and push to talk in the middle
// of a conversation and remembers the choice. The two can need different
// services, so the call opens again. A reply that the agent still writes
// follows the person into the new call.
func (m *App) switchVoiceTurns() tea.Cmd {
	old := m.voice
	if old.activity != voicelink.ActivityConverse {
		return nil
	}
	start := old.start
	start.PushToTalk = !old.manual
	open := m.openVoice(old.activity, old.agentID, start)
	if m.voice.seq == old.seq {
		return open
	}
	m.voice.toldTurn, m.voice.told, m.voice.toldText, m.voice.answered = old.toldTurn, old.told, old.toldText, old.answered
	speaking := old.status.Ready.Engine == voicelink.EngineRelay && old.status.State == voicelink.StateSpeaking && old.turn != 0
	if old.waiting || speaking {
		v := &m.voice
		v.waiting, v.pending, v.promptID, v.before, v.turn, v.prefix = true, old.pending, old.promptID, old.before, old.turn, old.prefix
		v.sent = m.voiceHeard(old)
	}
	before := m.ws.AppDefaults()
	after := setting.CloneApp(before)
	after.Voice.Turns, m.voice.status.State = setting.VoiceTurnsHandsFree, ""
	label := "Hands-free is on. Speak at any time."
	if start.PushToTalk {
		after.Voice.Turns = setting.VoiceTurnsPushToTalk
		label = "Push to talk is on. Speak, then select Send."
	}
	return tea.Batch(open, m.saveSettingsShortcut(setting.ScopeApplication, setting.Edits(before, after), label, nil, 0))
}

// voiceHeard is how much of the reply the person heard in call old. The
// sentence that was cut off is said again.
func (m *App) voiceHeard(old voiceFeature) int {
	if old.sent == 0 || old.status.Said == old.saidBefore {
		return 0
	}
	node := m.ws.AgentMgr().Node(old.agentID)
	if old.status.State != voicelink.StateSpeaking || node == nil || node.State == nil {
		return old.sent
	}
	all, _ := node.State.Messages.AssistantText(old.turn)
	if old.turn == old.before {
		all = strings.TrimPrefix(all, old.prefix)
	}
	if at := voice.SpokenFrom(all[:min(len(all), old.sent)], old.status.Said); at >= 0 {
		return at
	}
	return old.sent
}

// resumeVoiceReply speaks a reply that finished while the call opened.
func (m *App) resumeVoiceReply() {
	id := m.voice.agentID
	if n := m.ws.AgentMgr().Node(id); n != nil && !m.voice.pending {
		m.followVoiceReply(id, !n.IsActive() && (n.IsCompleted() || m.ws.AgentActivity(id).Status.Phase == statuscenter.AgentCompleted))
	}
}

// sampleVoiceLevels moves the wave by one step at most every voiceFrame. The
// microphones of two computers differ by 30 dB, so the wave measures speech
// against the room and the loudest recent speech.
func (m *App) sampleVoiceLevels(now time.Time) {
	v := &m.voice
	if v.activity != voicelink.ActivityConverse || now.Sub(v.sampled) < voiceFrame {
		return
	}
	v.sampled = now
	microphone, speech := audio.Silence, audio.Silence
	if v.call != nil {
		microphone, speech = v.call.Levels()
	}
	level := 0.0
	switch {
	case speech > -50:
		level = (speech + 50) / 32
	case v.status.Turn && microphone > audio.Silence:
		if v.noise == 0 {
			v.noise, v.loud = microphone, microphone+18
		}
		v.noise = min(microphone, v.noise+0.05)
		v.loud = max(microphone, v.loud-0.05, v.noise+18)
		level = (microphone - v.noise - 5) / (v.loud - v.noise - 5)
	case v.waiting, v.call == nil:
		level = 0.22
	}
	level = min(1, max(0, level))
	if level > v.level {
		v.level += (level - v.level) * 0.6
	} else {
		v.level += (level - v.level) * 0.22
	}
	v.phase = math.Mod(v.phase+0.12+0.22*v.level, 200*math.Pi)
}

// voiceLine is what the empty composer of agent id shows in a conversation.
func (m *App) voiceLine(id string) shellinput.VoiceLine {
	if !m.voiceConversation(id) {
		return shellinput.VoiceLine{}
	}
	v := &m.voice
	name := "The agent"
	if n := m.ws.AgentMgr().Node(id); n != nil {
		name = m.agentName(n)
	}
	line := shellinput.VoiceLine{Active: true, Level: v.level, Phase: v.phase, Target: m.voiceTarget(), Speaker: "You", Words: v.status.Heard}
	line.Live = time.Since(v.worded) < voiceWordsGlow
	if v.replied {
		line.Speaker, line.Theirs, line.Words = name, true, voicelink.Tidy(v.status.Said)
	}
	if v.takesTurns() {
		line.Switch = "Use push to talk"
		if v.manual {
			line.Switch = "Use hands-free"
		}
	}
	switch {
	case v.call == nil || v.status.Ready.Account == "":
		line.State, line.Wait = "Connecting…", true
		if v.status.Open {
			line.Hint = "You can speak now."
		}
	case !v.status.Open:
		line.State, line.Hint, line.Words, line.Wait = "Opening the microphone…", "Allow it if asked.", "", true
	case v.goodbye.leaving:
		line.State, line.Wait = "Ending the call…", true
	case v.status.State == voicelink.StateReconnecting:
		line.State, line.Hint, line.Words, line.Wait = "Connection lost. Connecting again…", "Wait before you speak.", "", true
	case v.status.State == voicelink.StateSpeaking:
		line.State, line.Reply = name+" is speaking", true
		if line.Hint = "Speak to interrupt."; v.manual {
			line.Hint = "Select Talk to interrupt."
		}
	case v.status.State == voicelink.StateTranscribing:
		line.State, line.Wait = "Sending what you said…", true
	case v.manual && v.status.Turn:
		line.State, line.Hint = "Your turn", "Speak, then select Send."
		if line.Theirs { // the reply is above; the person needs the next step
			line.Theirs, line.Speaker, line.Words = false, "You", ""
		}
		if v.status.Missed {
			line.Hint, line.Words = "No words heard. Speak again, then select Send.", ""
		}
	case v.waiting || v.status.State == voicelink.StateThinking:
		line.State, line.Wait = name+" is working…", true
	case v.manual:
		// The reply is written, and its voice is on the way.
		line.State, line.Wait = name+" is about to speak…", true
	default:
		line.State, line.Hint = "Listening", "Speak at any time."
	}
	return line
}
