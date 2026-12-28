package viewmodel

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"

	"crude/agent/prompt"
	"crude/agent/provider"
	"crude/core/shellport"
	"crude/internal/audiodevice"
	"crude/tui/rendering"
	"crude/tui/screens/panelchrome"
	"crude/tui/screens/shellfooter"
	"crude/tui/ui"
	"crude/tui/voicecall"
	"crude/types/control"
	"crude/types/conversation"
	"crude/types/setting"
	"crude/types/statuscenter"
	"crude/types/voicelink"
	"crude/workspace"
)

// voiceFeature is the shell state of the one voice activity that can run:
// a spoken conversation with an agent, dictation into the composer, or
// reading text aloud. The core runs the voice services; voicecall moves
// the audio.
type voiceFeature struct {
	// seq names the activity; messages of an older one are stale.
	seq      uint64
	cancel   context.CancelFunc
	commands *voiceCommands
	manual   bool
	start    voicelink.Start // what opened the call, to open it again
	level    float64         // smoothed sound level, 0 to 1
	phase    float64         // position of the wave
	noise    float64         // level of the room without speech, in dBFS
	loud     float64         // level of recent speech, in dBFS
	sampled  time.Time
	replied  bool      // the last words are the agent's
	worded   time.Time // when the last words arrived
	// reading is the reply that is read aloud, or was read last. It stays
	// until the person stops: each later reply is then read too.
	reading    string
	saidBefore string // the last words before the current reply
	// job is the work of an agent that this call does. jobs are the last ones,
	// also those that still save, and queue the speech that waits.
	job                 *voiceJob
	jobs, queue         []*voiceJob
	lastJob             uint64
	replies             []tea.Cmd // for the agents, until the next voiceJobsMsg
	resume, resumeAgent string    // reading aloud that goes on after a job
	// starter is the agent's request that opened this conversation, and
	// opening the first words that the agent says in it.
	starter    *shellport.ControlRequestMsg
	opening    string
	draftEpoch uint64
	promptID   string
	prefix     string
	submission uint64
	handoff    string
	pending    bool
	autoAgent  string
	autoTurn   uint64
	call       *voicecall.Call
	activity   string
	agentID    string
	status     voicecall.Status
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

// running reports whether the person can stop something: a call, or the
// reading that waits for the next reply.
func (v *voiceFeature) running() bool { return v.activity != "" || v.reading != "" }

// idle is the state without a call. It keeps what outlives one.
func (v *voiceFeature) idle() voiceFeature {
	return voiceFeature{seq: v.seq, submission: v.submission, autoAgent: v.autoAgent, autoTurn: v.autoTurn,
		jobs: v.jobs, queue: v.queue, lastJob: v.lastJob, replies: v.replies, resume: v.resume, resumeAgent: v.resumeAgent}
}

type voiceSpokeMsg struct {
	seq    uint64
	spoken voicecall.Spoken
}

const voiceFooterAction = "voice.stop"
const voiceTurnAction = "voice.end_turn"

func (m *App) voiceTarget() string { return strconv.FormatUint(m.voice.seq, 10) }

// voiceCommands keeps control and streamed reply text ordered without
// running transport, device or synchronous event delivery on Update.
type voiceCommands struct {
	mu      sync.Mutex
	pending []func(*voicecall.Call)
	wake    chan struct{}
}

func (v *voiceFeature) post(fn func(*voicecall.Call)) {
	q := v.commands
	if q == nil {
		return
	}
	q.mu.Lock()
	q.pending = append(q.pending, fn)
	q.mu.Unlock()
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

func (q *voiceCommands) run(ctx context.Context, call *voicecall.Call) {
	for {
		select {
		case <-ctx.Done():
			call.Cancel()
			<-call.Done()
			return
		case <-call.Done():
			return
		case <-q.wake:
			q.mu.Lock()
			batch := q.pending
			q.pending = nil
			q.mu.Unlock()
			for _, send := range batch {
				if ctx.Err() != nil {
					break
				}
				send(call)
			}
		}
	}
}

// startVoice opens a voice activity. Only one runs: a new one ends the old.
func (m *App) startVoice(activity, agentID string, route voicelink.Start) tea.Cmd {
	route.PushToTalk = m.ws.LoadAppSettings().Voice.PushToTalk() && activity == voicelink.ActivityConverse
	return m.openVoice(activity, agentID, route)
}

func (m *App) openVoice(activity, agentID string, start voicelink.Start) tea.Cmd {
	host, ok := m.ws.(shellport.VoiceHost)
	if !ok || m.eventBus == nil {
		m.Feedback.NotifyError("Voice is not available in this window.")
		return nil
	}
	devices, ok := m.voiceDevices()
	if !ok {
		m.Feedback.NotifyError("No sound device is connected. Check the audio settings on this device.")
		return nil
	}
	m.stopVoice()
	start.Activity, start.AgentID = activity, agentID
	if activity == voicelink.ActivityConverse && start.Engine != setting.VoiceEngineRelay {
		start.History = m.voiceHistory(agentID)
	}
	bus := m.eventBus
	seq := m.voice.seq + 1
	parent, cancel := context.WithCancel(context.Background())
	commands := &voiceCommands{wake: make(chan struct{}, 1)}
	v := m.voice.idle()
	v.seq, v.activity, v.agentID, v.commands, v.cancel, v.start, v.manual, v.draftEpoch = seq, activity, agentID, commands, cancel, start, start.PushToTalk, m.composer.input.DraftEpoch()
	m.voice = v
	m.forceFrame()
	return m.clientIOCommand(parent, func(ctx context.Context) tea.Msg {
		defer cancel()
		var call *voicecall.Call
		ready := make(chan struct{})
		options := voicecall.Options{Start: start, Devices: devices,
			Spoke: func(spoken voicecall.Spoken) {
				<-ready
				bus.SendContext(ctx, voiceSpokeMsg{seq: seq, spoken: spoken})
			},
			Update: func(s voicecall.Status) {
				<-ready
				bus.SendContext(ctx, voiceStatusMsg{seq: seq, call: call, status: s})
			},
		}
		c, err := voicecall.Start(ctx, host, options)
		call = c
		close(ready)
		if err != nil {
			return voiceStatusMsg{seq: seq, status: voicecall.Status{Activity: activity, Ended: true, Err: err}}
		}
		commands.run(ctx, c)
		return nil
	})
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
	var lines []voicelink.Line
	for _, message := range node.State.Messages.RecentDialogue(8) {
		lines = append(lines, voicelink.Line{Assistant: message.Role == conversation.RoleAssistant, Text: message.Content})
	}
	return lines
}

// stopVoice ends the running activity.
func (m *App) stopVoice() {
	if m.voice.starter != nil {
		m.voice.replies = append(m.voice.replies, m.failShellControl(*m.voice.starter, control.Unavailable, "The conversation did not open. The person stopped it, or the voice service refused. Use voice.inspect."))
		m.voice.starter = nil
		m.wakeVoiceJobs()
	}
	if m.stopVoiceJob() {
		m.voice = m.voice.idle()
		return
	}
	if m.voice.cancel != nil {
		m.voice.cancel()
	} else if m.voice.call != nil {
		m.voice.call.Cancel()
	}
	m.voice = m.voice.idle()
}

// toggleVoiceTalk is Talk with Agent: it starts a conversation with the
// active agent; while one runs it ends the person's turn (push to talk) or
// the conversation.
func (m *App) toggleVoiceTalk() tea.Cmd {
	if m.voice.activity == voicelink.ActivityConverse && m.activeAgentTabID() == m.voice.agentID {
		if m.voice.call != nil && m.voice.manual {
			// The same as the composer's button: send the turn or take it.
			action := voiceTalkAction
			if m.voice.status.Turn {
				action = voiceTurnAction
			}
			return m.pressVoice(action)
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
	id := m.activeAgentTabID()
	if id == "" {
		m.Feedback.NotifyInfo("Open an agent chat to dictate a message.")
		return nil
	}
	m.setFocusInput()
	return m.startVoice(voicelink.ActivityTranscribe, id, voicelink.Start{})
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
	m.voice.post(func(c *voicecall.Call) { c.Speak(text); c.EndTurn() })
	return cmd
}

// toggleReadMessage reads one reply of the shown agent, or stops it.
// It goes on with the replies after it until the person stops it.
func (m *App) toggleReadMessage(agentID, id string) tea.Cmd {
	node := m.ws.AgentMgr().Node(agentID)
	if id != "" && m.voice.reading == id {
		m.stopVoice()
		m.forceFrame()
		return nil
	}
	if node == nil || id == "" || agentID != m.activeAgentTabID() || !m.chat.speechAvailable {
		return nil
	}
	if m.voice.activity != "" && m.voice.activity != voicelink.ActivitySpeak {
		m.Feedback.NotifyInfo("End the conversation first. Then select Read aloud again.")
		return nil
	}
	reply, ok := m.chatCanonicalMessage(node.State, id)
	if !ok || reply.Role != conversation.RoleAssistant {
		return nil
	}
	return m.readReply(id, reply.Content)
}

func (m *App) readReply(id, text string) tea.Cmd {
	cmd := m.readAloud(text)
	if cmd != nil {
		m.voice.reading = id
	}
	return cmd
}

// readNextReply goes on after the reply that was read last. With no next
// reply it waits for one until the person stops it or leaves the agent.
func (m *App) readNextReply(agentID, last string) tea.Cmd {
	node, renderer := m.ws.AgentMgr().Node(agentID), m.activeMsgList()
	if node == nil || node.State == nil || renderer == nil || agentID != m.activeAgentTabID() {
		m.stopVoice()
		return nil
	}
	id, text := renderer.ReplyAfter(last)
	if !node.IsActive() {
		// This turn is read here, not again as a finished reply.
		m.voice.autoAgent, m.voice.autoTurn = agentID, node.State.TurnIdentity.Generation
	}
	// The agent can work on for a long time after a message. Only text that
	// still arrives must wait.
	if id != "" && (!node.IsActive() || node.State.Messages.TextComplete(id)) {
		return m.readReply(id, text)
	}
	m.voice.reading, m.voice.agentID = last, agentID
	return nil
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

func (m *App) applyVoiceStatus(msg voiceStatusMsg) tea.Cmd {
	if job := m.voice.jobAt(msg.seq); job != nil {
		return m.voiceJobStatus(job, msg)
	}
	if msg.seq != m.voice.seq || m.voice.activity == "" {
		if msg.call != nil && !msg.status.Ended {
			msg.call.Cancel() // the person stopped or replaced it while it opened
		}
		return nil
	}
	if m.voice.call == nil {
		m.voice.call = msg.call
	}
	if msg.status.Notice != "" && msg.status.Notice != m.voice.status.Notice {
		m.Feedback.NotifyError(msg.status.Notice)
	}
	if msg.status.Said != m.voice.status.Said {
		m.voice.replied, m.voice.worded = true, time.Now()
	} else if msg.status.Heard != m.voice.status.Heard {
		m.voice.replied, m.voice.worded = false, time.Now()
	}
	opened := m.voice.status.Ready.Account == "" && msg.status.Ready.Account != ""
	m.voice.status = msg.status
	var answer tea.Cmd
	if opened {
		m.resumeVoiceReply()
		answer = m.voiceOpened()
	}
	if msg.status.Ended {
		agentID, reading := m.voice.agentID, m.voice.reading
		m.stopVoice()
		if msg.status.Err != nil {
			m.Feedback.NotifyFailure("Voice stopped", msg.status.Err)
		} else if reading != "" {
			return m.readNextReply(agentID, reading)
		}
	}
	return answer
}

// applyVoiceSpoke takes what the person said: dictation goes into the
// composer; in a conversation it goes to the agent as their prompt.
func (m *App) applyVoiceSpoke(msg voiceSpokeMsg) tea.Cmd {
	if job := m.voice.jobAt(msg.seq); job != nil {
		m.voiceJobHeard(job, msg.spoken.Text)
		return nil
	}
	if msg.seq != m.voice.seq || m.voice.call == nil {
		return nil
	}
	if m.voice.agentID != "" && m.voice.agentID != m.activeAgentTabID() {
		m.stopVoice()
		return nil
	}
	text := strings.TrimSpace(msg.spoken.Text)
	if text == "" {
		return nil
	}
	if m.voice.activity == voicelink.ActivityTranscribe {
		if m.voice.agentID != "" && m.composer.input.DraftEpoch() != m.voice.draftEpoch {
			m.stopVoice()
			return nil
		}
		runes := []rune(m.composer.input.Value())
		at := min(len(runes), max(0, m.composer.input.CursorFlat()))
		if at < len(runes) && !unicode.IsSpace(runes[at]) && !unicode.IsPunct(runes[at]) {
			text += " "
		}
		if at > 0 && !unicode.IsSpace(runes[at-1]) {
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
	// Do not let a delayed worker use a replacement hand-off ID. A new
	// request can steer the same turn while its predecessor still waits.
	if previous := m.voice.handoff; previous != "" && m.voice.waiting {
		m.voice.post(func(c *voicecall.Call) {
			c.Replied(previous, "A newer spoken request arrived. The agent is still working.")
		})
	}
	m.voice.handoff = msg.spoken.CallID
	m.voice.saidBefore = m.voice.status.Said
	m.voice.before = node.State.TurnIdentity.Generation
	m.voice.prefix, _ = node.State.Messages.AssistantText(m.voice.before)
	m.voice.pending = true
	m.voice.promptID = ""
	m.voice.turn, m.voice.sent, m.voice.waiting = 0, 0, true
	m.voice.progress, m.voice.progressAt = "", time.Time{}
	input := provider.UserInput{Text: text, Origin: provider.OriginHuman, ContextParts: []string{prompt.VoiceInputNote}}
	if len(msg.spoken.History) != 0 {
		var dialogue prompt.VoiceDialogue
		for _, line := range msg.spoken.History {
			dialogue.Add(line.Assistant, line.Text)
		}
		input.ContextParts = append(input.ContextParts, dialogue.String())
	}
	if msg.spoken.Voice != "" {
		input.ReferenceIDs = []string{msg.spoken.Voice}
		input.ContextParts = append(input.ContextParts, prompt.VoiceHeardNote)
	}
	cmd := m.submitPreparedInput(m.voice.agentID, input, 0)
	if cmd == nil {
		m.voiceSubmissionFailed()
		return nil
	}
	m.voice.submission++
	submission := m.voice.submission
	return func() tea.Msg {
		admission := cmd().(inputAdmissionMsg)
		admission.voiceSubmission = submission
		return admission
	}
}

func (m *App) voiceSubmissionFailed() {
	m.voice.waiting, m.voice.pending = false, false
	id := m.voice.handoff
	m.voice.post(func(c *voicecall.Call) { c.Replied(id, "The message did not reach the agent. Check the chat.") })
}

// Admissions and replica publications travel independently. Only the exact
// accepted prompt can select a reply, even if the answer arrived first. The
// person can switch how they take turns in between, so the submission and not
// the call identifies the prompt.
func (m *App) voiceAdmission(msg inputAdmissionMsg) {
	if msg.voiceSubmission == 0 || !m.voice.pending || msg.voiceSubmission != m.voice.submission || m.voice.agentID != msg.agentID {
		return
	}
	v := &m.voice
	switch msg.result.Status {
	case workspace.InputAdmissionAccepted, workspace.InputAdmissionSteered, workspace.InputAdmissionQueued:
		if id := v.handoff; id != "" {
			v.post(func(c *voicecall.Call) { c.Admitted(id) })
		}
		v.promptID = msg.result.Receipt.InputID
		v.turn = msg.result.Receipt.TurnGeneration
		if msg.result.Status == workspace.InputAdmissionQueued {
			v.turn = 0
		}
		if msg.result.Status == workspace.InputAdmissionSteered && v.turn == 0 {
			v.turn = v.before
		}
		v.pending = false
		if n := m.ws.AgentMgr().Node(msg.agentID); n != nil {
			m.followVoiceReply(msg.agentID, !n.IsActive() && (n.IsCompleted() || m.ws.AgentActivity(msg.agentID).Status.Phase == statuscenter.AgentCompleted))
		}
	default:
		m.voiceSubmissionFailed()
	}
}

// followVoiceReply streams only the new part of the addressed reply. It
// handles both local events and connected shells' installed snapshots.
func (m *App) followVoiceReply(agentID string, done bool) tea.Cmd {
	if agentID == "" {
		return nil
	}
	node := m.ws.AgentMgr().Node(agentID)
	if node == nil || node.State == nil || node.State.Messages == nil {
		return nil
	}
	generation := node.State.TurnIdentity.Generation
	if m.voice.activity == "" {
		if m.voice.reading != "" {
			if agentID != m.voice.agentID {
				return nil
			}
			return m.readNextReply(agentID, m.voice.reading)
		}
		if done && generation != 0 && agentID == m.activeAgentTabID() && (m.voice.autoAgent != agentID || m.voice.autoTurn != generation) && m.ws.LoadAppSettings().Voice.ReadsReplies() {
			_, last := node.State.Messages.AssistantText(generation)
			if last != "" {
				m.voice.autoAgent, m.voice.autoTurn = agentID, generation
				return m.readAloud(last)
			}
		}
		return nil
	}
	if m.voice.call == nil || !m.voice.waiting || m.voice.pending || agentID != m.voice.agentID {
		return nil
	}
	if m.voice.promptID != "" {
		row, ok := node.State.Messages.Message(m.voice.promptID)
		if !ok || row.PendingSteering {
			return nil
		}
		if row.LifecyclePhase == conversation.InputCancelled {
			m.voiceSubmissionFailed()
			return nil
		}
		if m.voice.turn == 0 {
			m.voice.turn = row.TurnGeneration
			if m.voice.turn == 0 && node.State.Messages.LastPromptID() == m.voice.promptID && generation > m.voice.before {
				m.voice.turn = generation
			}
		}
	}
	if m.voice.turn == 0 || generation < m.voice.turn {
		return nil
	}
	all, last := node.State.Messages.AssistantText(m.voice.turn)
	if m.voice.turn == m.voice.before && m.voice.prefix != "" {
		all = strings.TrimPrefix(all, m.voice.prefix)
		if !strings.HasSuffix(all, last) {
			last = all
		}
	}
	if m.voice.status.Ready.Engine == voicelink.EngineRelay && len(all) > m.voice.sent {
		part := all[m.voice.sent:]
		m.voice.post(func(c *voicecall.Call) { c.Speak(part) })
		m.voice.sent = len(all)
	}
	if !done && generation == m.voice.turn {
		status := node.State.Status
		if m.voice.status.Ready.Engine == voicelink.EngineRealtime && status != "" && status != m.voice.progress && time.Since(m.voice.progressAt) >= voiceProgressEvery {
			m.voice.progress, m.voice.progressAt = status, time.Now()
			m.voice.post(func(c *voicecall.Call) { c.Progress(status) })
		}
		return nil
	}
	m.voice.waiting = false
	m.voice.autoAgent, m.voice.autoTurn = agentID, m.voice.turn
	if last == "" {
		last = "The agent finished without a reply."
	}
	if m.voice.status.Ready.Engine == voicelink.EngineRealtime && m.voice.sent > 0 && m.voice.sent < len(all) {
		last = all[m.voice.sent:] // an earlier call said the start
	}
	id := m.voice.handoff
	m.voice.post(func(c *voicecall.Call) { c.Replied(id, last) })
	return nil
}

// voiceFooterSegment shows the running activity in the footer; a click
// stops it.
func (m *App) voiceFooterSegment() (shellfooter.Segment, bool) {
	if !m.voice.running() {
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
	case m.voice.job != nil:
		label = m.voice.job.label(s.State)
	case m.voice.activity == "":
		label = "Read aloud waits for the next reply"
	case m.voice.activity == voicelink.ActivitySpeak:
		label = "Reading aloud"
	case label == "":
		label = "Starting voice"
	}
	if s.Heard != "" && (s.State == voicelink.StateHearing || s.State == voicelink.StateTranscribing) {
		label += ": " + rendering.TruncateStart(s.Heard, 48)
	} else if s.Said != "" && s.State == voicelink.StateSpeaking {
		label += ": " + rendering.TruncateStart(s.Said, 48)
	}
	icon := ""
	if panelchrome.NerdFont(m.Theme) {
		icon = "\uf130"
		if m.voice.activity == voicelink.ActivitySpeak || m.voice.activity == voicelink.ActivityPlay || m.voice.activity == "" {
			icon = "\uf028"
		}
	}
	if n := m.ws.AgentMgr().Node(m.voice.agentID); n != nil && m.voice.agentID != "" {
		label = m.agentName(n) + " · " + label
	}
	label = rendering.TruncateLine(label, max(0, min(48, m.usableWidth()/2-12)))
	if label != "" {
		label = "Stop · " + label
	} else {
		label = "Stop voice"
	}
	return shellfooter.Segment{Text: label, Icon: icon, Compact: "Stop", Detail: "Stop voice", TargetID: m.voiceTarget(), Role: ui.ColorAccent,
		Pill: true, FillRole: ui.ColorAccent, Active: true, Action: voiceFooterAction, Priority: 0}, true
}
