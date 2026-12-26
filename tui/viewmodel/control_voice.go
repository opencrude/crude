package viewmodel

import (
	"encoding/json"
	"reflect"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/voice"
	"crude/core/shellport"
	"crude/tui/ui"
	"crude/tui/voicecall"
	"crude/types/control"
	"crude/types/setting"
	"crude/types/voicelink"
)

const voiceRequestOverlay ui.OverlayID = "voice-request"

// The product router has validated this shell, session and agent. Never
// expose draft text, transcripts, account objects or carrier information.
func (m *App) handleVoiceControl(msg shellport.ControlRequestMsg) tea.Cmd {
	r := msg.Envelope.Request
	id := r.Target.ResourceID
	fail := func(code control.FaultCode, text string) tea.Cmd { return m.failShellControl(msg, code, text) }
	reply := func(value any) tea.Cmd {
		raw, _ := json.Marshal(value)
		return m.replyShellControl(msg, control.Result{State: control.Applied, Output: raw})
	}
	node := m.ws.AgentMgr().Node(id)
	if node == nil || node.State == nil {
		return fail(control.Unavailable, "Open the agent in this window first.")
	}
	active := m.voice.activity != "" && m.voice.agentID == id
	switch r.CommandID {
	case "voice.inspect":
		if err := decodeShellInput(r.Input, &struct{}{}); err != nil {
			return fail(control.Invalid, err.Error())
		}
		_, devices := m.voiceDevices()
		snapshot := m.inspectShell()
		out := map[string]any{"agent_id": id, "selected": id == m.activeAgentTabID(), "active": active, "device_available": devices, "revision": snapshot.Revision, "open_epoch": snapshot.OpenEpoch, "settings": m.ws.LoadAppSettings().Voice}
		if active {
			out["call_id"], out["activity"], out["state"], out["ready"], out["manual"] = m.voiceTarget(), m.voice.activity, m.voice.status.State, m.voice.status.Ready, m.voice.manual
		}
		services := map[voice.Kind][]map[string]any{}
		accounts := m.ws.AllAccounts()
		for _, kind := range voice.Kinds {
			for _, c := range voice.Offering(kind, accounts, time.Now()) {
				services[kind] = append(services[kind], map[string]any{"account_id": c.AccountID, "label": c.Account, "model": c.Model, "voice": c.Voice, "speed": c.Service.SpeedFor(c.Model), "probe": c.Service.Probe})
			}
		}
		out["services"] = services
		return reply(out)
	case "voice.start":
		var in struct {
			Activity string `json:"activity"`
			Engine   string `json:"engine"`
			Turns    string `json:"turns"`
			Text     string `json:"text"`
		}
		if err := decodeShellInput(r.Input, &in); err != nil {
			return fail(control.Invalid, err.Error())
		}
		if m.activeAgentTabID() != id {
			return fail(control.Stale, "Use agent.select for this agent first.")
		}
		if m.voice.activity != "" {
			return fail(control.Unavailable, "Voice is already active. Stop that call first.")
		}
		if _, ok := m.voiceDevices(); !ok {
			return fail(control.Unavailable, "Connect a sound device to this window first.")
		}
		if in.Activity != voicelink.ActivityConverse && (in.Engine != "" || in.Turns != "") || in.Activity != voicelink.ActivitySpeak && in.Text != "" {
			return fail(control.Invalid, "Use engine and turns for converse, or text for speak.")
		}
		if in.Engine != "" && in.Engine != setting.VoiceEngineRealtime && in.Engine != setting.VoiceEngineRelay || in.Turns != "" && in.Turns != setting.VoiceTurnsHandsFree && in.Turns != setting.VoiceTurnsPushToTalk {
			return fail(control.Invalid, "Choose a listed engine and turn mode.")
		}
		cfg := m.ws.LoadAppSettings().Voice
		manual := in.Turns == setting.VoiceTurnsPushToTalk || in.Turns == "" && cfg.PushToTalk()
		name := m.agentName(node)
		question, detail := "", ""
		switch in.Activity {
		case voicelink.ActivityConverse:
			question = "Talk with " + name + "?"
			detail = "The voice service receives microphone audio and recent chat. Spoken requests go to this agent."
			if in.Engine == setting.VoiceEngineRelay || in.Engine == "" && cfg.Engine == setting.VoiceEngineRelay {
				detail = "The listening service transcribes your speech. This agent receives the text. The speech service reads replies."
			}
		case voicelink.ActivityTranscribe:
			question = "Dictate a message for " + name + "?"
			detail = "The listening service receives microphone audio. Review the text before you send it."
		case voicelink.ActivitySpeak:
			if in.Text == "" && m.activeMsgList() != nil {
				in.Text = m.activeMsgList().LastAssistantText()
			}
			if strings.TrimSpace(in.Text) == "" {
				return fail(control.Unavailable, "Supply text or open a chat with a reply.")
			}
			question = "Read aloud for " + name + "?"
			detail = "The speech service receives this text: " + in.Text
		default:
			return fail(control.Invalid, "Use converse, transcribe or speak.")
		}
		seq, gen, epoch := m.voice.seq, m.workspaces.switchGen.Load(), m.composer.input.DraftEpoch()
		frame := ui.BuildConfirmFrame(m.Theme, ui.ConfirmFrameSpec{Title: "Start voice", Question: question, Detail: detail, DetailMaxLines: 4, Width: min(64, m.width-4), FocusedIndex: 1, Buttons: []ui.ConfirmButtonSpec{{Label: "Start", ActionID: ui.ConfirmActionYes}, {Label: "Cancel", ActionID: ui.ConfirmActionCancel}}})
		m.openOneShotConfirm(voiceRequestOverlay, frame, func(index int) tea.Cmd {
			if index != 0 {
				return nil
			}
			if m.voice.seq != seq || m.workspaces.switchGen.Load() != gen || m.activeAgentTabID() != id || m.ws.AgentMgr().Node(id) != node || !reflect.DeepEqual(cfg, m.ws.LoadAppSettings().Voice) || in.Activity == voicelink.ActivityTranscribe && epoch != m.composer.input.DraftEpoch() {
				m.Feedback.NotifyInfo("The chat or voice settings changed. Start voice again.")
				return nil
			}
			if in.Activity == voicelink.ActivitySpeak {
				return m.readAloud(in.Text)
			}
			if in.Activity == voicelink.ActivityTranscribe {
				return m.toggleVoiceDictation()
			}
			return m.openVoice(in.Activity, id, voicelink.Start{Engine: in.Engine, PushToTalk: manual})
		})
		return reply(map[string]bool{"confirmation_requested": true})
	default:
		var in struct {
			ID string `json:"call_id"`
		}
		if err := decodeShellInput(r.Input, &in); err != nil {
			return fail(control.Invalid, err.Error())
		}
		if !active || in.ID != m.voiceTarget() {
			return fail(control.Stale, "The voice activity changed. Use voice.inspect.")
		}
		switch r.CommandID {
		case "voice.stop":
			m.stopVoice()
		case "voice.end_turn":
			if m.voice.call == nil || !m.voice.manual {
				return fail(control.Unavailable, "Start a push-to-talk conversation first.")
			}
			m.voice.post((*voicecall.Call).EndTurn)
		case "voice.interrupt":
			if m.voice.call == nil || m.voice.activity != voicelink.ActivityConverse {
				return fail(control.Unavailable, "Start a conversation first.")
			}
			m.voice.post((*voicecall.Call).Hush)
		default:
			return fail(control.Invalid, "Unknown voice command.")
		}
		m.forceFrame()
		return reply(map[string]string{"call_id": in.ID})
	}
}
