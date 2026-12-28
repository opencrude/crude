package viewmodel

import (
	"cmp"
	"context"
	"encoding/json"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/agent/prompt"
	"crude/agent/provider"
	"crude/core/shellport"
	"crude/internal/audiodevice"
	"crude/tui/rendering"
	"crude/tui/screens/confirmation"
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
	"crude/workspace/transcript"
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
	// follows is true from the first spoken prompt to the end of the call. The
	// agent then says each of its messages, told and toldTurn being the last.
	follows  bool
	told     string
	answered bool // the agent said something since the last spoken prompt
	toldTurn uint64
	toldText int // how much of told they heard
	// asked is the request on the screen that the voice told the person about
	// at askedAt.
	// unread is what they said since, while its meaning is not known, and
	// readings counts how often Crude asked for that meaning.
	asked    string
	askedAt  time.Time
	unread   voiceWords
	readings uint64
	stopping *voiceStopMsg // words that wait until the run they stopped has ended
	notes    []string      // from other agents, for the agent with the next words
	// work is the state of the agent's work that the live speech model knows,
	// told at workAt and checked at workSeen.
	work             prompt.VoiceWork
	workAt, workSeen time.Time
}

// A live speech model hears each start, stop and wait of the work at once,
// and other changes at most every voiceWorkEvery. It must never guess when
// the person asks what the agent does.
const (
	voiceWorkCheck = time.Second
	voiceWorkEvery = 6 * time.Second
)

// tellVoiceWork gives the live speech model the true state of the work.
func (m *App) tellVoiceWork(now time.Time) {
	v := &m.voice
	if v.activity != voicelink.ActivityConverse || v.call == nil || v.status.Ready.Engine != voicelink.EngineRealtime || now.Sub(v.workSeen) < voiceWorkCheck {
		return
	}
	v.workSeen = now
	view := m.ws.AgentActivity(v.agentID)
	work := prompt.VoiceWork{Active: view.Active, Doing: view.Status.Detail}
	switch view.Status.Phase {
	case statuscenter.AgentApproval:
		work.Waits = "their yes or no to your request for approval"
	case statuscenter.AgentQuestion:
		work.Waits = "their answer to your question"
	case statuscenter.AgentNeedsAttention:
		work.Waits = "a decision on the screen after a problem"
	}
	if plan := view.Plan; plan != nil {
		work.Done, work.Skipped, work.Cancelled, work.Total = plan.Completed, plan.Skipped, plan.Cancelled, plan.Total
		if len(plan.Current) > 0 {
			work.Step = plan.Current[0].Text
		} else if plan.Next != nil {
			work.Step = plan.Next.Text
		}
	}
	first := v.workAt.IsZero()
	turned := work.Active != v.work.Active || work.Waits != v.work.Waits
	if !first && (work == v.work || !turned && now.Sub(v.workAt) < voiceWorkEvery) {
		return
	}
	v.work, v.workAt = work, now
	v.post(func(c *voicecall.Call) { c.Progress(work.String()) })
}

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
		unread: v.unread, readings: v.readings, stopping: v.stopping, jobs: v.jobs, queue: v.queue, lastJob: v.lastJob, replies: v.replies, resume: v.resume, resumeAgent: v.resumeAgent}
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
		m.tellVoiceWork(time.Now())
		m.resumeVoiceReply()
		m.sayAgentPrompt("")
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
	// The core retires the previous voice return address on a new turn.
	m.voice.handoff = msg.spoken.CallID
	m.voice.saidBefore = m.voice.status.Said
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
	input.ContextParts = append(input.ContextParts, m.voice.notes...)
	m.voice.notes = nil
	var answer tea.Cmd
	var request string
	// Words that waited for a new connection can be older than the request.
	if state := m.voicePrompt(); state != nil && state.request.blockID == m.voice.asked && msg.spoken.Ago <= time.Since(m.voice.askedAt) {
		// Their words can hold more than the answer, or no answer at all, so
		// the agent gets them too.
		asker := m.askerName(state.request.agentID)
		input.ContextParts = append(input.ContextParts, prompt.VoiceDuringRequest(asker))
		request, answer = state.request.spoken(asker), m.readVoiceAnswer(state, text)
	}
	if node.IsActive() {
		return tea.Batch(answer, m.readVoiceStop(input, text, request))
	}
	return tea.Batch(m.sendSpeech(input), answer)
}

// voiceStopTime bounds the wait of spoken words for the check below. The agent
// takes them only between two of its steps, so this short time costs nothing.
const voiceStopTime = 8 * time.Second

// voiceStopMsg is spoken input for a working agent, and if it stops the work.
type voiceStopMsg struct {
	target stopTarget
	agent  string
	input  provider.UserInput
	stop   bool
}

// readVoiceStop finds out if the words stop the work. A step of the agent can
// take a minute and edit files, and a person who says stop means now. request
// is what waits for their answer: a no to it is not a stop.
func (m *App) readVoiceStop(input provider.UserInput, said, request string) tea.Cmd {
	host, ok := m.ws.(shellport.VoiceHost)
	if !ok {
		return m.sendSpeech(input)
	}
	msg := voiceStopMsg{target: m.currentStopTarget(m.voice.agentID), agent: m.voice.agentID, input: input}
	q := voicelink.Question{Text: request, Work: cmp.Or(m.voice.work.Doing, "Work"), Heard: m.voice.status.Said, Said: said}
	if m.voice.work.Step != "" {
		q.Work += ". Open step: " + m.voice.work.Step
	}
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, voiceStopTime)
		defer cancel()
		answer, err := host.ReadVoiceAnswer(ctx, q)
		msg.stop = err == nil && answer.Stop
		return msg
	})
}

// applyVoiceStop sends the words. If they stop the work, it does that first,
// and the words start a new turn when the run has ended.
func (m *App) applyVoiceStop(msg voiceStopMsg) tea.Cmd {
	// Their answer to a request can come first, and the turn goes on after it.
	target := m.currentStopTarget(msg.agent)
	if msg.stop && target.workspace == msg.target.workspace && target.turn == msg.target.turn && m.stopAgentRun(target) {
		msg.input.ContextParts = append(msg.input.ContextParts, prompt.VoiceStopped)
		m.voice.stopping = &msg
		return nil
	}
	return m.sendCheckedSpeech(msg)
}

// speechAfterStop sends the words that stopped a run, once it has ended.
func (m *App) speechAfterStop() tea.Cmd {
	msg := m.voice.stopping
	if msg == nil {
		return nil
	}
	node := m.ws.AgentMgr().Node(msg.agent)
	if node != nil && node.State != nil && (node.IsActive() || node.State.Cancelling) {
		return nil
	}
	m.voice.stopping = nil
	if node == nil || msg.target.workspace != m.workspaces.switchGen.Load() {
		return nil // the agent of these words is gone
	}
	return m.sendCheckedSpeech(*msg)
}

func (m *App) sendCheckedSpeech(msg voiceStopMsg) tea.Cmd {
	if m.voice.call != nil && m.voice.agentID == msg.agent {
		return m.sendSpeech(msg.input)
	}
	return m.admitInput(msg.agent, msg.input, 0) // the call ended meanwhile
}

// voiceWords are the words that can answer the request blockID.
type voiceWords struct {
	blockID string
	said    []string
}

// voiceAnswerMsg is what the person's words mean for the request blockID.
type voiceAnswerMsg struct {
	blockID string
	reading uint64
	answer  voicelink.Answer
	err     error
}

// voicePrompt is the open request that the person on the call can answer: of
// the agent they talk with, or else of another agent.
func (m *App) voicePrompt() (state *agentPromptState) {
	for _, candidate := range m.agents.prompts {
		if m.askerName(candidate.request.agentID) == "" {
			return candidate
		}
		if state == nil {
			state = candidate
		}
	}
	return state
}

// askerName is the name of an agent that is not on the call, or empty.
func (m *App) askerName(id string) string {
	if id == m.voice.agentID || m.ws.SessionForAgent(id) == m.ws.SessionForAgent(m.voice.agentID) {
		return ""
	}
	if node := m.ws.AgentMgr().Node(id); node != nil && node.Label != "" {
		return node.Label
	}
	return "Another agent"
}

// readVoiceAnswer finds out if said answers the request. A person can correct
// themselves faster than the first answer is read, so a later reading takes all
// the words that are not read yet, and only the last one counts.
func (m *App) readVoiceAnswer(state *agentPromptState, said string) tea.Cmd {
	host, ok := m.ws.(shellport.VoiceHost)
	if !ok {
		return nil
	}
	v, blockID := &m.voice, state.request.blockID
	if v.unread.blockID != blockID {
		v.unread = voiceWords{blockID: blockID}
	}
	v.unread.said = append(v.unread.said, said)
	v.readings++
	reading := v.readings
	q := voicelink.Question{Text: state.request.spoken(m.askerName(state.request.agentID)), Heard: v.status.Said, Said: strings.Join(v.unread.said, "\n")}
	if state.question != nil {
		q.Items = state.question.Spoken()
	} else {
		for _, c := range state.confirmation.Details().Choices() {
			if c.ID != confirmation.ChoiceAutoReview {
				q.Choices = append(q.Choices, voicelink.Choice{ID: c.ID, Means: c.Label})
			}
		}
	}
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		answer, err := host.ReadVoiceAnswer(ctx, q)
		return voiceAnswerMsg{blockID: blockID, reading: reading, answer: answer, err: err}
	})
}

// applyVoiceAnswer answers the request as the screen does, also when the call
// ended meanwhile.
func (m *App) applyVoiceAnswer(msg voiceAnswerMsg) {
	if msg.reading != m.voice.readings {
		return // they said more since
	}
	m.voice.unread = voiceWords{}
	i := slices.IndexFunc(m.agents.prompts, func(s *agentPromptState) bool { return s.request.blockID == msg.blockID })
	if i < 0 {
		return // answered on the screen meanwhile
	}
	state := m.agents.prompts[i]
	switch {
	case msg.answer.Choice != "":
		m.resolvePromptConfirmation(state.confirmation, msg.answer.Choice)
	case len(msg.answer.Items) != 0:
		m.resolveAgentQuestion(state.question, state.question.SpokenResult(msg.answer.Items), false)
	case m.askerName(state.request.agentID) != "":
		// They went on with their own agent. The request stays on the screen.
	case msg.err != nil:
		m.sayAgentPrompt("I could not understand your answer. ")
	default:
		m.sayAgentPrompt("I heard you and I will get to it after your answer. ")
	}
}

// sayAgentPrompt asks the person on a call for the answer that the agent waits
// for: once by itself, and again after words that do not answer it.
func (m *App) sayAgentPrompt(first string) {
	v := &m.voice
	if v.call == nil || v.activity != voicelink.ActivityConverse || v.status.Ready.Engine == "" {
		return
	}
	state := m.voicePrompt()
	if state == nil || first == "" && v.asked == state.request.blockID {
		return
	}
	if v.asked != state.request.blockID {
		v.asked, v.askedAt = state.request.blockID, time.Now()
	}
	text := first + state.request.spoken(m.askerName(state.request.agentID))
	v.post(func(c *voicecall.Call) { c.Report(text) })
}

// passOn lets the voice on the call tell the person what another agent says.
func (m *App) passOn(id, text string) {
	name := m.askerName(id)
	m.voice.notes = append(m.voice.notes, prompt.VoicePassedOn(name, id, text))
	m.voice.post(func(c *voicecall.Call) { c.Report(name + " asks me to tell you: " + text) })
}

// spoken is the request as the voice asks it, for the agent called name or
// for the agent of the voice itself.
func (r agentPromptRequest) spoken(name string) string {
	needs, has := "I need", "I have"
	if name != "" {
		needs, has = name+" needs", name+" has"
	}
	if r.kind == agentPromptQuestions {
		var items []voicelink.Item
		_ = json.Unmarshal([]byte(r.questionsJSON), &items)
		var b strings.Builder
		b.WriteString(has + " a question for you.")
		for _, item := range items {
			b.WriteString(" " + item.Question)
			if len(item.Options) > 0 {
				b.WriteString(" The options are: " + strings.Join(item.Options, "; ") + ".")
			}
		}
		return b.String()
	}
	text := needs + " your approval. " + r.question
	if r.target != "" && !strings.Contains(r.question, r.target) {
		text += " " + ansi.Truncate(r.target, 300, "…")
	}
	return text
}

// sendSpeech submits what the person said as their prompt.
func (m *App) sendSpeech(input provider.UserInput) tea.Cmd {
	node := m.ws.AgentMgr().Node(m.voice.agentID)
	m.voice.before = node.State.TurnIdentity.Generation
	m.voice.prefix, _ = node.State.Messages.AssistantText(m.voice.before)
	m.voice.pending = true
	m.voice.promptID = ""
	m.voice.turn, m.voice.sent, m.voice.waiting = 0, 0, true
	if !m.voice.follows || m.voice.status.Ready.Engine == voicelink.EngineRelay {
		m.voice.follows, m.voice.toldTurn = true, m.voice.before
		m.voice.unspoken(node.State.Messages, math.MaxUint64) // written before the person spoke
	}
	m.voice.answered = false
	cmd := m.admitInput(m.voice.agentID, input, 0)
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
	m.voice.post(func(c *voicecall.Call) {
		c.Replied(id, "I could not confirm delivery. Check the chat before you try again.")
	})
}

// Admissions and replica publications travel independently. Only the exact
// accepted prompt can select a reply, even if the answer arrived first. The
// person can switch how they take turns in between, so the submission and not
// the call identifies the prompt.
func (m *App) voiceAdmission(msg inputAdmissionMsg) {
	if msg.voiceSubmission == 0 {
		m.tellTypedPrompt(msg)
	}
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

// tellTypedPrompt lets the live speech model know what the person typed during
// the call. The work state goes after it, because a new connection gets the
// last note again.
func (m *App) tellTypedPrompt(msg inputAdmissionMsg) {
	v := &m.voice
	if v.call == nil || v.activity != voicelink.ActivityConverse || v.status.Ready.Engine != voicelink.EngineRealtime || v.agentID != msg.agentID ||
		msg.result.Status == workspace.InputAdmissionRejected || msg.input.EffectiveOrigin() != provider.OriginHuman || strings.TrimSpace(msg.input.Text) == "" {
		return
	}
	text := msg.input.Text
	v.post(func(c *voicecall.Call) { c.Typed(text) })
	v.workAt, v.workSeen = time.Time{}, time.Time{}
	m.tellVoiceWork(time.Now())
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
	// Send transitions before speaking about them, even on a connected
	// shell with no animation ticks. Do not query full activity per token.
	if agentID == m.voice.agentID && m.voice.call != nil && (done || node.IsActive() != m.voice.work.Active || node.State.PendingBlockID != "" || node.State.Recovery.ID != "") {
		m.voice.workSeen = time.Time{}
		m.tellVoiceWork(time.Now())
	}
	if m.voice.call == nil || agentID != m.voice.agentID || m.voice.stopping != nil {
		return nil // the end of a stopped run is no answer
	}
	answers := m.voiceAnswers(node.State.Messages, generation)
	ended := answers && (done || generation != m.voice.turn)
	// A live speech model takes whole messages, so the person hears each one
	// while the work goes on. A relay speaks an answer as it streams.
	if m.voice.follows && (m.voice.status.Ready.Engine == voicelink.EngineRealtime && m.voice.sent == 0 || !m.voice.waiting) {
		running := generation
		if done {
			running = math.MaxUint64
		}
		text := m.voice.unspoken(node.State.Messages, running)
		switch {
		case ended:
			if text == "" && !m.voice.answered {
				text = "I have no reply to read. Check the chat."
			}
			m.voice.waiting = false
			m.voice.autoAgent, m.voice.autoTurn = agentID, m.voice.turn
			id := m.voice.handoff
			m.voice.post(func(c *voicecall.Call) { c.Replied(id, text) })
		case text != "":
			m.voice.answered = true
			m.voice.post(func(c *voicecall.Call) { c.Report(text) })
		}
		return nil
	}
	if !answers {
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
	if !ended {
		return nil
	}
	m.voice.waiting = false
	m.voice.unspoken(node.State.Messages, math.MaxUint64) // this answer covers them
	m.voice.autoAgent, m.voice.autoTurn = agentID, m.voice.turn
	if last == "" {
		last = "I have no reply to read. Check the chat."
	}
	if m.voice.status.Ready.Engine == voicelink.EngineRealtime && m.voice.sent > 0 && m.voice.sent < len(all) {
		last = all[m.voice.sent:] // an earlier call said the start
	}
	id := m.voice.handoff
	m.voice.post(func(c *voicecall.Call) { c.Replied(id, last) })
	return nil
}

// voiceAnswers reports whether the agent works on the last spoken prompt, and
// finds the turn that answers it.
func (m *App) voiceAnswers(messages *transcript.Conversation, generation uint64) bool {
	v := &m.voice
	if !v.waiting || v.pending {
		return false
	}
	if v.promptID != "" {
		row, ok := messages.Message(v.promptID)
		if !ok || row.PendingSteering {
			return false
		}
		if row.LifecyclePhase == conversation.InputCancelled {
			m.voiceSubmissionFailed()
			return false
		}
		if v.turn == 0 {
			v.turn = row.TurnGeneration
			if v.turn == 0 && messages.LastPromptID() == v.promptID && generation > v.before {
				v.turn = generation
			}
		}
	}
	return v.turn != 0 && generation >= v.turn
}

// unspoken takes the agent's messages that the person did not hear. Text of
// the running turn that can still grow waits. Cut text is never spoken.
func (v *voiceFeature) unspoken(messages *transcript.Conversation, running uint64) string {
	var words []string
	// The model can go on in a message whose text had ended.
	if more, whole := messages.MoreOfReply(v.told, v.toldText); strings.TrimSpace(more) != "" {
		if !whole && v.toldTurn >= running {
			return ""
		}
		v.toldText += len(more)
		words = append(words, strings.TrimSpace(more))
	}
	for _, r := range messages.RepliesAfter(v.toldTurn, v.told) {
		if over := r.Turn < running; !over && !r.Whole {
			break
		}
		v.told, v.toldTurn, v.toldText = r.ID, r.Turn, len(r.Text)
		if !r.Incomplete {
			words = append(words, r.Text)
		}
	}
	return strings.Join(words, "\n\n")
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
		voicelink.StateReconnecting: "Connection lost, connecting again",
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
