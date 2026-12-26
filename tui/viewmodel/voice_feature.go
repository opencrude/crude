package viewmodel

import (
	"context"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/prompt"
	"crude/agent/provider"
	"crude/core/shellport"
	"crude/internal/audiodevice"
	"crude/tui/screens/shellfooter"
	"crude/tui/ui"
	"crude/tui/voicecall"
	"crude/types/conversation"
	"crude/types/voicelink"
)

// voiceFeature is the shell state of the one voice activity that can run:
// a spoken conversation with an agent, dictation into the composer, or
// reading text aloud. The core runs the voice services; voicecall moves
// the audio.
type voiceFeature struct {
	// seq names the activity; messages of an older one are stale.
	seq      uint64
	call     *voicecall.Call
	activity string
	agentID  string
	status   voicecall.Status
	// before is the agent's turn generation when the person last spoke to
	// it; turn is the generation of the turn that answers, once it starts.
	before, turn uint64
	// sent is how much of that turn's reply went to the call.
	sent int
	// waiting is true from a spoken prompt until the agent's reply ends.
	waiting bool
	// progress and progressAt are the last agent status told to a live
	// speech model, which hears a new one at most every voiceProgressEvery.
	progress   string
	progressAt time.Time
}

// voiceProgressEvery spaces the agent statuses a live speech model hears,
// so it can answer "how is it going" without being flooded.
const voiceProgressEvery = 15 * time.Second

// voiceStatusMsg and voiceSpokeMsg come from the call's goroutine.
type voiceStatusMsg struct {
	seq    uint64
	call   *voicecall.Call
	status voicecall.Status
}

type voiceSpokeMsg struct {
	seq  uint64
	text string
}

const voiceFooterAction = "voice.stop"

// startVoice opens a voice activity. Only one runs: a new one ends the old.
func (m *App) startVoice(activity, agentID string, route voicelink.Start) tea.Cmd {
	host, ok := m.ws.(shellport.VoiceHost)
	if !ok || m.eventBus == nil {
		m.Feedback.NotifyError("Voice is not available in this window.")
		return nil
	}
	devices, ok := m.voiceDevices()
	if !ok {
		m.Feedback.NotifyError("This device gives Crude no microphone or speakers.")
		return nil
	}
	m.stopVoice()
	settings := m.ws.LoadAppSettings().Voice
	start := route
	start.Activity, start.AgentID = activity, agentID
	start.PushToTalk = settings.PushToTalk() && activity == voicelink.ActivityConverse
	if activity == voicelink.ActivityConverse {
		start.History = m.voiceHistory(agentID)
	}
	bus := m.eventBus
	seq := m.voice.seq + 1
	var call *voicecall.Call
	ready := make(chan struct{})
	options := voicecall.Options{
		Start:   start,
		Devices: devices,
		Spoke: func(text string) {
			bus.Send(voiceSpokeMsg{seq: seq, text: text})
		},
		Update: func(s voicecall.Status) {
			<-ready
			bus.Send(voiceStatusMsg{seq: seq, call: call, status: s})
		},
	}
	m.voice = voiceFeature{seq: seq, activity: activity, agentID: agentID, status: voicecall.Status{Activity: activity, State: voicelink.StateThinking}}
	return func() tea.Msg {
		c, err := voicecall.Start(context.Background(), host, options)
		call = c
		close(ready)
		if err != nil {
			return voiceStatusMsg{seq: seq, status: voicecall.Status{Activity: activity, Ended: true, Err: err}}
		}
		return voiceStatusMsg{seq: seq, call: c, status: voicecall.Status{Activity: activity, State: voicelink.StateThinking}}
	}
}

// voiceDevices is the viewer's microphone and speakers in a browser shell,
// and nil (this computer's) on a console. ok is false for a viewer that has
// none.
func (m *App) voiceDevices() (audiodevice.Opener, bool) {
	if hosted := m.viewer.hosted; hosted != nil {
		return hosted.Sound, hosted.Sound != nil
	}
	return nil, true
}

// voiceHistory is the recent text of the agent's conversation, so a live
// speech model knows what was said.
func (m *App) voiceHistory(agentID string) []voicelink.Line {
	node := m.ws.AgentMgr().Node(agentID)
	if node == nil || node.State == nil || node.State.Messages == nil {
		return nil
	}
	messages := node.State.Messages.Messages()
	var lines []voicelink.Line
	for i := len(messages) - 1; i >= 0 && len(lines) < 8; i-- {
		message := messages[i]
		if message.Content == "" || message.ToolName != "" {
			continue
		}
		switch message.Role {
		case conversation.RoleUser, conversation.RoleAssistant:
			lines = append(lines, voicelink.Line{Assistant: message.Role == conversation.RoleAssistant, Text: message.Content})
		}
	}
	for i, j := 0, len(lines)-1; i < j; i, j = i+1, j-1 {
		lines[i], lines[j] = lines[j], lines[i]
	}
	return lines
}

// stopVoice ends the running activity.
func (m *App) stopVoice() {
	if m.voice.call != nil {
		m.voice.call.Stop()
	}
	m.voice = voiceFeature{seq: m.voice.seq}
}

// toggleVoiceTalk is Talk with Agent: it starts a conversation with the
// active agent; while one runs it ends the person's turn (push to talk) or
// the conversation.
func (m *App) toggleVoiceTalk() tea.Cmd {
	if m.voice.activity == voicelink.ActivityConverse {
		if m.voice.call != nil && m.ws.LoadAppSettings().Voice.PushToTalk() {
			m.voice.call.EndTurn()
			return nil
		}
		m.stopVoice()
		return nil
	}
	agentID := m.activeAgentTabID()
	if agentID == "" {
		m.Feedback.NotifyInfo("Open an agent first. Talk with Agent speaks to the agent of the active tab.")
		return nil
	}
	return m.startVoice(voicelink.ActivityConverse, agentID, voicelink.Start{})
}

// toggleVoiceDictation is Dictate: speech becomes text in the composer.
func (m *App) toggleVoiceDictation() tea.Cmd {
	if m.voice.activity == voicelink.ActivityTranscribe {
		m.stopVoice()
		return nil
	}
	return m.startVoice(voicelink.ActivityTranscribe, m.activeAgentTabID(), voicelink.Start{})
}

// readAloud reads text aloud with Settings > Voice > Speech.
func (m *App) readAloud(text string) tea.Cmd {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	cmd := m.startVoice(voicelink.ActivitySpeak, m.activeAgentTabID(), voicelink.Start{})
	if cmd == nil {
		return nil
	}
	return func() tea.Msg {
		msg := cmd()
		if started, ok := msg.(voiceStatusMsg); ok && started.call != nil {
			started.call.Speak(text)
			started.call.EndTurn()
		}
		return msg
	}
}

// toggleReadReply is Read Reply Aloud.
func (m *App) toggleReadReply() tea.Cmd {
	if m.voice.activity == voicelink.ActivitySpeak {
		m.stopVoice()
		return nil
	}
	renderer := m.activeMsgList()
	if renderer == nil || renderer.LastAssistantText() == "" {
		m.Feedback.NotifyInfo("There is no reply to read here.")
		return nil
	}
	return m.readAloud(renderer.LastAssistantText())
}

func (m *App) applyVoiceStatus(msg voiceStatusMsg) {
	if msg.seq != m.voice.seq || m.voice.activity == "" {
		if msg.call != nil && !msg.status.Ended {
			msg.call.Stop() // the person stopped or replaced it while it opened
		}
		return
	}
	if m.voice.call == nil {
		m.voice.call = msg.call
	}
	if msg.status.Notice != "" && msg.status.Notice != m.voice.status.Notice {
		m.Feedback.NotifyError(msg.status.Notice)
	}
	m.voice.status = msg.status
	if msg.status.Ended {
		m.voice = voiceFeature{seq: m.voice.seq}
		if msg.status.Err != nil {
			m.Feedback.NotifyFailure("Voice stopped", msg.status.Err)
		}
	}
}

// applyVoiceSpoke takes what the person said: dictation goes into the
// composer; in a conversation it goes to the agent as their prompt.
func (m *App) applyVoiceSpoke(msg voiceSpokeMsg) tea.Cmd {
	if msg.seq != m.voice.seq || m.voice.call == nil {
		return nil
	}
	text := strings.TrimSpace(msg.text)
	if text == "" {
		return nil
	}
	if m.voice.activity == voicelink.ActivityTranscribe {
		if value := m.composer.input.Value(); value != "" && !strings.HasSuffix(value, " ") && !strings.HasSuffix(value, "\n") {
			text = " " + text
		}
		m.composer.input.InsertText(text)
		m.persistComposerDraftIfChanged()
		return nil
	}
	node := m.ws.AgentMgr().Node(m.voice.agentID)
	if node == nil || node.State == nil {
		m.Feedback.NotifyError("The agent of this conversation is gone.")
		m.stopVoice()
		return nil
	}
	m.voice.before = node.State.TurnIdentity.Generation
	m.voice.turn, m.voice.sent, m.voice.waiting = 0, 0, true
	input := provider.UserInput{Text: text, Origin: provider.OriginHuman, ContextParts: []string{prompt.VoiceInputNote}}
	return m.submitPreparedInput(m.voice.agentID, input, 0)
}

// followVoiceReply streams the agent's reply to the call as it changes, and
// reads finished replies aloud when Settings > Voice says so.
func (m *App) followVoiceReply(agentID string, done bool) tea.Cmd {
	if m.voice.call == nil || !m.voice.waiting || agentID != m.voice.agentID {
		if done && m.voice.call == nil && m.ws.LoadAppSettings().Voice.ReadsReplies() && agentID == m.activeAgentTabID() {
			if renderer := m.activeMsgList(); renderer != nil {
				return m.readAloud(renderer.LastAssistantText())
			}
		}
		return nil
	}
	node := m.ws.AgentMgr().Node(agentID)
	if node == nil || node.State == nil || node.State.Messages == nil {
		return nil
	}
	if m.voice.turn == 0 {
		if generation := node.State.TurnIdentity.Generation; generation > m.voice.before {
			m.voice.turn = generation
		} else if !done {
			return nil
		}
	}
	all, last := node.State.Messages.AssistantText(m.voice.turn)
	call := m.voice.call
	if m.voice.status.Ready.Engine == voicelink.EngineRelay && len(all) > m.voice.sent {
		call.Speak(all[m.voice.sent:])
		m.voice.sent = len(all)
	}
	if !done {
		status := node.State.Status
		if m.voice.status.Ready.Engine == voicelink.EngineRealtime && status != "" && status != m.voice.progress && time.Since(m.voice.progressAt) >= voiceProgressEvery {
			m.voice.progress, m.voice.progressAt = status, time.Now()
			call.Progress(status)
		}
		return nil
	}
	m.voice.waiting = false
	if last == "" {
		last = "The agent finished without a reply."
	}
	call.Replied(last)
	return nil
}

// voiceFooterSegment shows the running activity in the footer; a click
// stops it.
func (m *App) voiceFooterSegment() (shellfooter.Segment, bool) {
	if m.voice.activity == "" {
		return shellfooter.Segment{}, false
	}
	s := m.voice.status
	label := map[string]string{
		voicelink.StateListening:    "Listening",
		voicelink.StateHearing:      "Hearing you",
		voicelink.StateTranscribing: "Writing down",
		voicelink.StateThinking:     "Working",
		voicelink.StateSpeaking:     "Speaking",
	}[s.State]
	switch {
	case m.voice.activity == voicelink.ActivitySpeak:
		label = "Reading aloud"
	case label == "":
		label = "Starting voice"
	}
	if s.Heard != "" && (s.State == voicelink.StateHearing || s.State == voicelink.StateTranscribing) {
		label += ": " + lastWords(s.Heard, 48)
	} else if s.Said != "" && s.State == voicelink.StateSpeaking {
		label += ": " + lastWords(s.Said, 48)
	}
	return shellfooter.Segment{Text: label, Icon: "\uf130", Compact: "Voice", Detail: "Stop voice", Role: ui.ColorAccent,
		Pill: true, FillRole: ui.ColorAccent, Active: true, Action: voiceFooterAction, Priority: 0}, true
}

// lastWords keeps the end of text that fits in width characters.
func lastWords(text string, width int) string {
	text = strings.Join(strings.Fields(text), " ")
	runes := []rune(text)
	if len(runes) <= width {
		return text
	}
	return "…" + string(runes[len(runes)-width+1:])
}
