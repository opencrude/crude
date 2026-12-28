package viewmodel

import (
	"cmp"
	"encoding/json"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/voicecall"
	"crude/types/control"
	"crude/types/setting"
	"crude/types/voicelink"
)

// voiceInput holds the arguments of every voice command. The catalog's schema
// says which of them a command has.
type voiceInput struct {
	Text        string  `json:"text"`
	AccountID   string  `json:"account_id"`
	Model       string  `json:"model"`
	Voice       string  `json:"voice"`
	Style       string  `json:"style"`
	Speed       float64 `json:"speed"`
	Wait        *bool   `json:"wait"`
	Seconds     int     `json:"seconds"`
	WaitSeconds *int    `json:"wait_seconds"`
	Path        string  `json:"path"`
	Transcribe  *bool   `json:"transcribe"`
	Vocabulary  string  `json:"vocabulary"`
	CallID      string  `json:"call_id"`
	From        int     `json:"from"`
	Activity    string  `json:"activity"`
	Engine      string  `json:"engine"`
	Turns       string  `json:"turns"`
	Opening     string  `json:"opening"`
}

func (in voiceInput) route() setting.VoiceRoute {
	return setting.VoiceRoute{AccountID: in.AccountID, Model: in.Model, Voice: in.Voice, Style: in.Style, Speed: in.Speed}
}

// handleVoiceControl runs a voice command of an agent. The router checked the
// shell and the session. A command that changes a call names it, so it needs
// no window revision. Never expose the draft, account objects or carrier
// information; words are returned only to the agent whose job heard them.
func (m *App) handleVoiceControl(msg shellport.ControlRequestMsg) tea.Cmd {
	r := msg.Envelope.Request
	fail := func(code control.FaultCode, text string) tea.Cmd { return m.failShellControl(msg, code, text) }
	reply := func(value any) tea.Cmd {
		raw, _ := json.Marshal(value)
		return m.replyShellControl(msg, control.Result{State: control.Applied, Output: raw})
	}
	id := cmp.Or(r.Target.ResourceID, r.Caller.AgentID)
	node, owner := m.ws.AgentMgr().Node(id), m.ws.SessionForAgent(id)
	if node == nil || node.State == nil || owner == nil {
		return fail(control.Unavailable, "Open the agent in this window first.")
	}
	if owner.SessionID != r.Target.SessionID {
		return fail(control.Denied, "Use an agent of your own session as the target.")
	}
	var in voiceInput
	if err := decodeShellInput(r.Input, &in); err != nil {
		return fail(control.Invalid, err.Error())
	}
	seconds := func(standard, most int) (time.Duration, bool) {
		n := cmp.Or(in.Seconds, standard)
		return time.Duration(n) * time.Second, n >= 1 && n <= most
	}
	if v := &m.voice; v.call != nil && v.activity == voicelink.ActivityConverse && m.askerName(id) != "" && strings.TrimSpace(in.Text) != "" &&
		(r.CommandID == "voice.say" || r.CommandID == "voice.ask") {
		m.passOn(id, in.Text)
		return reply(map[string]any{"call_id": m.voiceTarget(), "in_conversation": true,
			"next_step": "The person talks with another agent now. That voice tells them at the next pause. An answer arrives as a message from that agent."})
	}
	switch r.CommandID {
	case "voice.inspect":
		return reply(m.inspectVoice(id))
	case "voice.say":
		if strings.TrimSpace(in.Text) == "" {
			return fail(control.Invalid, "Give the text to say.")
		}
		if m.voiceConversation(id) {
			return m.sayInConversation(msg, in.Text)
		}
		return m.runVoiceJob(msg, &voiceJob{agentID: id, kind: voiceSay, text: in.Text, route: in.route()}, in)
	case "voice.ask":
		if m.voiceConversation(id) {
			if strings.TrimSpace(in.Text) == "" {
				return fail(control.Invalid, "The person is in a conversation with you. Their words arrive as messages.")
			}
			return m.sayInConversation(msg, in.Text)
		}
		limit, ok := seconds(60, 300)
		if !ok {
			return fail(control.Invalid, "seconds must be 1 to 300.")
		}
		return m.runVoiceJob(msg, &voiceJob{agentID: id, kind: voiceAsk, text: strings.TrimSpace(in.Text), route: in.route(), limit: limit,
			start: voicelink.Start{Transcribe: true, PauseMS: voiceAskPause, Prompt: in.Vocabulary}}, in)
	case "voice.listen", "voice.record":
		if m.voiceConversation(id) {
			return fail(control.Unavailable, "The person is in a conversation with you. Their words arrive as messages.")
		}
		limit, ok := seconds(60, voiceLongestSound)
		if !ok {
			return fail(control.Invalid, "seconds must be 1 to 1800. Record a longer time in parts.")
		}
		job := &voiceJob{agentID: id, kind: voiceListen, limit: limit, start: voicelink.Start{Transcribe: true, Path: in.Path, Prompt: in.Vocabulary}}
		if r.CommandID == "voice.record" {
			job.kind, job.start.Transcribe = voiceRecord, in.Transcribe != nil && *in.Transcribe
		}
		return m.runVoiceJob(msg, job, in)
	case "voice.play":
		return m.runVoiceJob(msg, &voiceJob{agentID: id, kind: voicePlay, start: voicelink.Start{Path: in.Path}}, in)
	case "voice.heard":
		job := m.voice.jobByID(in.CallID)
		if job == nil || job.agentID != id {
			return fail(control.Stale, "Crude does not know this call. Only the last calls of this agent are kept.")
		}
		wait := time.Duration(0)
		if in.WaitSeconds != nil {
			wait = time.Duration(*in.WaitSeconds) * time.Second
		}
		return m.waitForVoiceJob(job, msg, in.From, true, wait)
	case "voice.start":
		return m.startAgentConversation(msg, id, in)
	}
	job := m.voice.job
	if own := job != nil && job.id == in.CallID && job.agentID == id; !own && (m.voice.activity == "" || m.voice.agentID != id || in.CallID != m.voiceTarget()) {
		if done := m.voice.jobByID(in.CallID); done != nil && done.agentID == id && r.CommandID == "voice.stop" {
			return m.waitForVoiceJob(done, msg, 0, false, voiceLongestWait) // it stops already
		}
		return fail(control.Stale, "This voice activity ended. Use voice.inspect.")
	}
	talking := m.voice.call != nil && m.voice.activity == voicelink.ActivityConverse
	switch r.CommandID {
	case "voice.stop":
		m.stopVoice()
		m.forceFrame()
		if job != nil {
			return m.waitForVoiceJob(job, msg, 0, false, voiceLongestWait)
		}
	case "voice.end_turn":
		if !talking || !m.voice.manual {
			return fail(control.Unavailable, "Start a push-to-talk conversation first.")
		}
		m.voice.post((*voicecall.Call).EndTurn)
	case "voice.interrupt":
		if !talking {
			return fail(control.Unavailable, "Start a conversation first.")
		}
		interrupt := (*voicecall.Call).Hush
		if m.voice.manual {
			interrupt = (*voicecall.Call).TakeTurn // the person's turn starts now
		}
		m.voice.post(interrupt)
	case "voice.turns":
		if !talking {
			return fail(control.Unavailable, "Start a conversation first.")
		}
		var change tea.Cmd
		if manual := in.Turns == setting.VoiceTurnsPushToTalk; manual != m.voice.manual {
			change = m.switchVoiceTurns()
		}
		m.forceFrame()
		return tea.Batch(change, reply(map[string]string{"call_id": m.voiceTarget(), "turns": in.Turns}))
	default:
		return fail(control.Invalid, "Unknown voice command.")
	}
	m.forceFrame()
	return reply(map[string]string{"call_id": in.CallID})
}

// runVoiceJob starts a job and answers when it ends, or at once when the agent
// does not wait.
func (m *App) runVoiceJob(msg shellport.ControlRequestMsg, job *voiceJob, in voiceInput) tea.Cmd {
	if code, text := m.voiceRefusal(job.kind); text != "" {
		return m.failShellControl(msg, code, text)
	}
	start := m.addVoiceJob(job)
	wait := voiceLongestWait
	if in.WaitSeconds != nil {
		wait = time.Duration(*in.WaitSeconds) * time.Second
	}
	if in.Wait != nil && !*in.Wait {
		wait = 0
	}
	m.forceFrame()
	return tea.Batch(start, m.waitForVoiceJob(job, msg, 0, false, wait))
}

// sayInConversation speaks up in the open conversation. The person answers
// there, and the answer reaches the agent as their next message.
func (m *App) sayInConversation(msg shellport.ControlRequestMsg, text string) tea.Cmd {
	if m.voice.call == nil {
		return m.failShellControl(msg, control.Unavailable, "The conversation still opens. Try again in a moment.")
	}
	m.speakUp(text)
	raw, _ := json.Marshal(map[string]any{"call_id": m.voiceTarget(), "in_conversation": true, "next_step": "The person hears it in the open conversation. An answer arrives as their next message."})
	return m.replyShellControl(msg, control.Result{State: control.Applied, Output: raw})
}

func (m *App) speakUp(text string) {
	if m.voice.status.Ready.Engine == voicelink.EngineRealtime {
		// An opening or question does not yet have a chat row. Do not mark
		// it as playback of an existing answer.
		m.voice.post(func(c *voicecall.Call) { c.Speak(text) })
		return
	}
	m.voice.post(func(c *voicecall.Call) { c.Speak(text); c.Replied("", "") })
}

// startAgentConversation opens a conversation, or dictation into the prompt,
// for the person. The agent can say the first words. The answer comes when the
// call is open, so the agent knows that it works.
func (m *App) startAgentConversation(msg shellport.ControlRequestMsg, id string, in voiceInput) tea.Cmd {
	fail := func(code control.FaultCode, text string) tea.Cmd { return m.failShellControl(msg, code, text) }
	activity := cmp.Or(in.Activity, voicelink.ActivityConverse)
	switch {
	case activity != voicelink.ActivityConverse && activity != voicelink.ActivityTranscribe:
		return fail(control.Invalid, "Use converse or transcribe.")
	case activity == voicelink.ActivityTranscribe && (in.Engine != "" || in.Turns != "" || in.Opening != ""):
		return fail(control.Invalid, "Use engine, turns and opening only for converse.")
	case in.Engine != "" && in.Engine != setting.VoiceEngineRealtime && in.Engine != setting.VoiceEngineRelay,
		in.Turns != "" && in.Turns != setting.VoiceTurnsHandsFree && in.Turns != setting.VoiceTurnsPushToTalk:
		return fail(control.Invalid, "Choose a listed engine and turn mode.")
	}
	if m.activeAgentTabID() != id {
		return fail(control.Stale, "The person looks at another tab. Use agent.select for this agent first, or voice.say to speak now.")
	}
	if m.voiceConversation(id) {
		return fail(control.Unavailable, "The conversation is open already. Use voice.say to speak in it.")
	}
	if code, text := m.voiceRefusal(voiceListen); text != "" {
		return fail(code, text)
	}
	manual := in.Turns == setting.VoiceTurnsPushToTalk || in.Turns == "" && m.ws.LoadAppSettings().Voice.PushToTalk()
	start := voicelink.Start{Engine: in.Engine, PushToTalk: manual && activity == voicelink.ActivityConverse}
	if activity == voicelink.ActivityTranscribe {
		m.setFocusInput()
	}
	open := m.openVoice(activity, id, start)
	if open == nil {
		return fail(control.Unavailable, "This window cannot use voice now.")
	}
	m.voice.opening, m.voice.starter = strings.TrimSpace(in.Opening), &msg
	return open
}

// voiceOpened answers the agent that started a call, and says its first words.
func (m *App) voiceOpened() tea.Cmd {
	v := &m.voice
	if v.opening != "" {
		m.speakUp(v.opening)
		v.opening = ""
	}
	if v.starter == nil {
		return nil
	}
	msg := *v.starter
	v.starter = nil
	turns := setting.VoiceTurnsHandsFree
	if v.manual {
		turns = setting.VoiceTurnsPushToTalk
	}
	raw, _ := json.Marshal(map[string]any{"call_id": m.voiceTarget(), "active": true, "activity": v.activity, "engine": v.status.Ready.Engine, "account": v.status.Ready.Account, "turns": turns,
		"next_step": "The person talks with you now. Their words arrive as messages, and your replies are spoken."})
	return m.replyShellControl(msg, control.Result{State: control.Applied, Output: raw})
}

func (m *App) inspectVoice(id string) map[string]any {
	v := &m.voice
	cfg := m.ws.LoadAppSettings().Voice
	_, devices := m.voiceDevices()
	out := map[string]any{"agent_id": id, "selected": id == m.activeAgentTabID(), "active": v.activity != "", "device_available": devices,
		"agents_may_speak": cfg.AgentsSpeak(), "agents_may_listen": cfg.AgentsListen(), "settings": cfg, "services": m.voiceServices()}
	if v.activity == "" {
		return out
	}
	out["activity"], out["state"], out["ready"] = v.activity, v.status.State, v.status.Ready
	if v.agentID != id {
		out["used_by"] = "another agent"
		return out
	}
	out["call_id"], out["manual"] = m.voiceTarget(), v.manual
	if v.job != nil {
		out["call_id"], out["job"], out["waiting_jobs"] = v.job.id, v.job.kind, len(v.queue)
	}
	return out
}
