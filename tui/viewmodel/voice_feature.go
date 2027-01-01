package viewmodel

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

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
	// told and toldTurn are the last message of the agent that needs no more
	// speech. The agent says each one after it during the call.
	told     string
	answered bool // the agent said something since the last spoken prompt
	toldTurn uint64
	toldText int // how much of told they heard
	// growing is the message that still gets text, and older one that began
	// before the agent had the person's last words.
	growing, older string
	// asked is the request on the screen that the voice told the person about
	// at askedAt.
	// unread is what they said since, while its meaning is not known, and
	// readings counts how often Crude asked for that meaning.
	asked    string
	askedAt  time.Time
	unread   voiceWords
	readings uint64
	check    *voiceCheck // of the last words
	stopping *voiceCheck // its words wait until the run they stopped has ended
	missed   *voiceCheck // its words wait until the chat has them and the answer
	stopped  uint64      // the last turn that the person stopped, by voice or on the screen
	declined string      // the last words that the live model had to answer itself
	notes    []string    // from other agents, for the agent with the next words
	goodbye  voiceGoodbye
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
	work := prompt.VoiceWork{Active: view.Active}
	switch view.Status.Phase {
	case statuscenter.AgentTool:
		// The other phases only say how a request to the model goes.
		work.Doing = view.Status.Detail
	case statuscenter.AgentApproval:
		work.Waits = "their yes or no to your request for approval"
	case statuscenter.AgentQuestion:
		work.Waits = "their answer to your question"
	case statuscenter.AgentNeedsAttention:
		work.Waits = "a decision on the screen after a problem"
	}
	if plan := view.Plan; plan != nil {
		work.Plan = prompt.VoicePlan(plan.Steps)
		if len(plan.Current) > 0 {
			work.Step = plan.Current[0].Text
		} else if plan.Next != nil {
			work.Step = plan.Next.Text
		}
	}
	first := v.workAt.IsZero()
	turned := work.Active != v.work.Active || work.Waits != v.work.Waits || work.Plan != v.work.Plan
	if !first && (work == v.work || !turned && now.Sub(v.workAt) < voiceWorkEvery) {
		return
	}
	state := work.Since(v.work)
	v.work, v.workAt = work, now
	v.post(func(c *voicecall.Call) { c.Progress(state) })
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
		unread: v.unread, readings: v.readings, stopping: v.stopping, missed: v.missed, jobs: v.jobs, queue: v.queue, lastJob: v.lastJob, replies: v.replies, resume: v.resume, resumeAgent: v.resumeAgent}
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
	if node := m.ws.AgentMgr().Node(agentID); activity == voicelink.ActivityConverse && node != nil && node.State != nil && node.State.Messages != nil {
		// The work can run already, for example after a call that ended. They
		// hear what the agent writes from now on. The chat has the rest.
		generation, running := node.State.TurnIdentity.Generation, uint64(math.MaxUint64)
		if node.IsActive() {
			running = generation
		}
		v.follow(node.State.Messages, generation, running)
	}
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
		m.Feedback.NotifyInfo("Open a chat first. Talk with Agent speaks to the agent of the active tab.")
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
	// The final caption often comes after the first words of the answer, and
	// only adds a full stop.
	spoke := onlyWords(msg.status.Heard) != onlyWords(m.voice.status.Heard)
	answers := false // the live model begins to answer, so the person's turn is over
	if msg.status.Said != m.voice.status.Said {
		answers = !m.voice.replied
		m.voice.replied, m.voice.worded = true, time.Now()
	} else if spoke {
		m.voice.replied, m.voice.worded = false, time.Now()
	}
	opened := m.voice.status.Ready.Account == "" && msg.status.Ready.Account != ""
	words := msg.status.Heard != m.voice.status.Heard
	if m.voice.status.State == voicelink.StateReconnecting && msg.status.State != voicelink.StateReconnecting {
		m.voice.work, m.voice.workAt, m.voice.workSeen = prompt.VoiceWork{}, time.Time{}, time.Time{} // a new connection knows nothing
	}
	m.voice.status = msg.status
	var answer tea.Cmd
	if spoke {
		m.voice.goodbye.heardAt = time.Now()
	}
	if words {
		answer = m.checkSentence()
	}
	if answers {
		// The service can keep the final caption until the next turn. A stop
		// must not wait for that.
		answer = tea.Batch(answer, m.checkHeard(false))
	}
	if opened {
		m.tellVoiceWork(time.Now())
		m.resumeVoiceReply()
		m.sayAgentPrompt("")
		answer = tea.Batch(answer, m.voiceOpened())
	}
	if msg.status.Ended {
		agentID, reading, leaving := m.voice.agentID, m.voice.reading, m.voice.goodbye.leaving
		answer = tea.Batch(answer, m.goodbyeWork())
		m.stopVoice()
		if leaving {
			m.Feedback.NotifyInfo("The call ended because you said goodbye.")
		} else if msg.status.Err != nil {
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
	if g := m.voice.goodbye; g.leaving && !g.work {
		if id := msg.spoken.CallID; id != "" {
			m.voice.post(func(c *voicecall.Call) { c.Declined(id) })
		}
		return nil
	}
	if msg.spoken.Aside && msg.spoken.CallID == "" {
		return m.applyVoiceAside(msg.spoken, text)
	}
	// The core retires the previous voice return address on a new turn.
	m.voice.handoff = msg.spoken.CallID
	m.voice.saidBefore = m.voice.status.Said
	check, answer := m.checkSpeech(msg.spoken, text)
	if check.sent {
		if id := m.voice.handoff; !m.voice.waiting {
			// The agent has done these words already. The request must not wait.
			m.voice.post(func(c *voicecall.Call) { c.Replied(id, "") })
		}
		return answer // the agent has these words
	}
	check.input = m.spokenInput(msg.spoken, text)
	if check.missed {
		check.missed, m.voice.missed = false, nil
		check.input.ContextParts = append(check.input.ContextParts, prompt.VoiceAnswersToo)
	}
	return tea.Batch(answer, m.readNeedlessWork(check), m.sendCheckedSpeech(check))
}

// voiceShort is the length up to which words can need no agent. The first
// request of a call often starts with a greeting, and must not wait.
const voiceShort = 120

// voiceNeedlessTime bounds the wait for that answer. The person hears the live
// model meanwhile, and without an answer the agent gets the words.
const voiceNeedlessTime = 4 * time.Second

// voiceNeedlessMsg tells if the agent has nothing to do with the words.
type voiceNeedlessMsg struct {
	check    *voiceCheck
	needless bool
}

// readNeedlessWork asks a small model if the words need the agent at all. The
// live model hands over one in ten jokes, sums and goodbyes. When it hands the
// same words over again, the agent gets them.
func (m *App) readNeedlessWork(c *voiceCheck) tea.Cmd {
	host, ok := m.ws.(shellport.VoiceHost)
	if !ok || c.request != "" || c.stopped || m.voice.status.Ready.Engine != voicelink.EngineRealtime || c.said == m.voice.declined || utf8.RuneCountInString(c.said) > voiceShort {
		return nil
	}
	c.call, c.doubt = m.voice.handoff, true
	q := m.missedQuestion(c)
	q.Missed, q.Handed = false, true
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, voiceNeedlessTime)
		defer cancel()
		answer, err := host.ReadVoiceAnswer(ctx, q)
		return voiceNeedlessMsg{check: c, needless: err == nil && !answer.Agent}
	})
}

func (m *App) applyNeedlessWork(msg voiceNeedlessMsg) tea.Cmd {
	msg.check.doubt, msg.check.needless = false, msg.needless
	return m.sendCheckedSpeech(msg.check)
}

// spokenInput is what the agent gets of spoken words.
func (m *App) spokenInput(spoken voicecall.Spoken, text string) *provider.UserInput {
	input := &provider.UserInput{Text: text, Origin: provider.OriginHuman, ContextParts: []string{prompt.VoiceInputNote}}
	if len(spoken.History) != 0 {
		var dialogue prompt.VoiceDialogue
		for _, line := range spoken.History {
			dialogue.Add(line.Assistant, line.Text)
		}
		input.ContextParts = append(input.ContextParts, dialogue.String())
	}
	if spoken.Voice != "" {
		input.ReferenceIDs = []string{spoken.Voice}
		input.ContextParts = append(input.ContextParts, prompt.VoiceHeardNote)
	}
	input.ContextParts = append(input.ContextParts, m.voice.notes...)
	m.voice.notes = nil
	return input
}

// applyVoiceAside checks words that the live model answers by itself. The chat
// gets them, but they can hold a stop, the answer to a request or work.
func (m *App) applyVoiceAside(spoken voicecall.Spoken, text string) tea.Cmd {
	check, cmd := m.checkSpeech(spoken, text)
	check.aside = true
	return tea.Batch(cmd, m.readMissedWork(check))
}

// voiceSaveTime bounds the wait for the end of an answer, so that the chat has
// it before the work that it needs.
const voiceSaveTime = 20 * time.Second

// voiceMissedMsg is what a reading of words that the live model answered
// found. Without an answer it ends the wait for the chat.
type voiceMissedMsg struct {
	check  *voiceCheck
	answer voicelink.Answer
}

// readMissedWork asks a small model if the words need the agent. The live model
// likes to explain what usually causes a problem, and sometimes it promises to
// look without a hand-off. The person must not have to ask twice.
func (m *App) readMissedWork(c *voiceCheck) tea.Cmd {
	host, ok := m.ws.(shellport.VoiceHost)
	if !ok || c.request != "" {
		return nil // the answer to a request has its own reading
	}
	q := m.missedQuestion(c)
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, voiceStopTime)
		defer cancel()
		answer, err := host.ReadVoiceAnswer(ctx, q)
		if err != nil || !answer.Agent {
			return nil
		}
		return voiceMissedMsg{check: c, answer: answer}
	})
}

// missedQuestion asks if the words of c need the agent.
func (m *App) missedQuestion(c *voiceCheck) voicelink.Question {
	q := voicelink.Question{Missed: true, Heard: m.voice.status.Said, Said: c.said, Before: m.voice.heardBefore(c, c.said), Details: m.requestDetails(agentPromptRequest{agentID: c.agent})}
	if m.voice.work.Active {
		q.Work = m.voice.work.Now()
	}
	return q
}

// applyMissedWork gives the words to the agent, and the voice says so. Words
// that the live model handed over meanwhile, or that stopped the work, stay as
// they are.
func (m *App) applyMissedWork(msg voiceMissedMsg) tea.Cmd {
	c := msg.check
	if !msg.answer.Agent {
		c.saved = true
		return m.sendCheckedSpeech(c)
	}
	if c.sent || c.stopped || c.input != nil {
		return nil
	}
	newest := m.voice.check
	c.later = newest != nil && newest != c && newest.agent == c.agent && (newest.sent || newest.input != nil)
	input := provider.RuntimeInput(provider.OriginRuntimeContext, prompt.VoiceMissed(c.said, c.later))
	input.DisplayText = "The agent looks into this now." // the words are in the chat already
	c.input, c.missed = &input, true
	if !c.later {
		c.reply = msg.answer.Reply
	}
	if !m.chatHas(c) && m.voice.call != nil {
		// The voice still answers. Its call hands the words over now, and the
		// note above is only for an answer that ends at the same moment.
		m.voice.post(func(call *voicecall.Call) { call.HandOver(c.said, c.reply) })
	}
	return tea.Batch(m.sendCheckedSpeech(c), tea.Tick(voiceSaveTime, func(time.Time) tea.Msg { return voiceMissedMsg{check: c} }))
}

// chatHas reports if the chat shows the words of c. A live exchange gets there
// when its answer ends.
func (m *App) chatHas(c *voiceCheck) bool {
	node := m.ws.AgentMgr().Node(c.agent)
	if node == nil || node.State == nil {
		return true
	}
	words := c.said[strings.LastIndexByte(c.said, '\n')+1:]
	return slices.ContainsFunc(node.State.Messages.RecentDialogue(6), func(row conversation.Message) bool {
		return row.Role == conversation.RoleUser && strings.Contains(row.Content, words)
	})
}

// voiceStopTime bounds the wait of spoken words for the check below. The agent
// takes them only between two of its steps, so this short time costs nothing.
const voiceStopTime = 8 * time.Second

// voicePause is the silence after which words stand alone, although the speech
// service still waits for more: "hold on a second", and then nothing.
const voicePause = 1500 * time.Millisecond

// voiceCheck finds out if words stop the work of a running agent. A step of
// the agent can take a minute and edit files, and a person who says stop means
// now. It starts with their first finished sentence, while they still speak.
type voiceCheck struct {
	said     string
	whole    bool   // said is all they said
	heard    string // the caption at that time
	target   stopTarget
	agent    string
	request  string              // the block that they can answer
	context  []string            // what the agent must know about the words
	input    *provider.UserInput // for the agent, nil while the live model answers
	reading  int                 // answers of the model that are still open
	stopped  bool
	silent   bool               // the live model said nothing to the words
	paused   bool               // said was read after a pause, not only at the end of a sentence
	first    string             // the words that stopped the work
	more     bool               // they spoke on after first
	goesOn   bool               // all the words together want the work to go on
	unread   bool               // no answer told if they do, so the agent decides
	sent     bool               // the agent has the words
	aside    bool               // the live model answered the words, so the chat has them already
	missed   bool               // the live model answered them, but they need the agent
	call     string             // the hand-off that asked if they need the agent
	doubt    bool               // that answer is still open
	needless bool               // they do not
	reply    string             // tells the person that the agent looks into them
	saved    bool               // the chat has them, or the wait for it is over
	later    bool               // the agent got newer words before these
	last     *voiceCheck        // of the words before these
	asked    voicelink.Question // the newest question to the small model
	merged   bool               // the check of the next words decides about these too
}

// voiceStopMsg is what a reading of the words found.
type voiceStopMsg struct {
	check  *voiceCheck
	said   string
	whole  bool
	stop   bool
	unread bool // no answer came
}

// checkSentence looks for a stop in the finished sentences of a person who
// still speaks.
func (m *App) checkSentence() tea.Cmd { return m.checkHeard(true) }

// checkPause looks for a stop in words after which the person is silent.
func (m *App) checkPause(now time.Time) tea.Cmd {
	if v := &m.voice; v.call == nil || v.replied || v.worded.IsZero() || now.Sub(v.worded) < voicePause {
		return nil
	}
	return m.checkHeard(false)
}

func (m *App) checkHeard(open bool) tea.Cmd {
	c, said := m.voice.check, m.voice.status.Heard
	if m.voice.status.HeardDone || m.voice.activity != voicelink.ActivityConverse {
		return nil
	}
	if c != nil && c.whole {
		// The agent has the first words of a long turn already.
		said = strings.TrimPrefix(said, c.heard)
	}
	if said = strings.TrimSpace(said); open {
		said = finishedSentences(said)
	}
	if onlyWords(said) == "" || c != nil && !c.whole && strings.HasPrefix(said, c.said) && (c.reading > 0 || c.stopped || said == c.said && (open || c.paused)) {
		return nil
	}
	if open && c != nil && !c.whole && strings.HasPrefix(c.said, said) {
		return nil // a pause had these words read already, with more after them
	}
	if node := m.ws.AgentMgr().Node(m.voice.agentID); node == nil || !node.IsActive() {
		return nil
	}
	if c == nil || c.whole || !strings.HasPrefix(said, c.said) {
		c = m.newVoiceCheck()
	}
	c.said, c.paused = said, !open
	q := voicelink.Question{Open: open}
	if state := m.voicePrompt(); state != nil {
		q.Text = state.request.spoken(m.askerName(state.request.agentID))
	}
	return m.readVoiceStop(c, q)
}

// heardBefore is what the person said just before said, one turn on each line. The
// words "yes, this is him" tell that "no, not today, thank you" is for the
// phone.
func (v *voiceFeature) heardBefore(c *voiceCheck, said string) string {
	turns := strings.Split(v.status.Earlier, "\n")
	if last := c.last; last != nil {
		turns = append(turns, cmp.Or(last.asked.Said, last.said)) // the start of a long turn
	}
	var before []string
	for _, turn := range turns {
		if words := onlyWords(turn); !strings.Contains(onlyWords(said), words) && !strings.Contains(onlyWords(strings.Join(before, "")), words) {
			before = append(before, turn)
		}
	}
	return strings.Join(before, "\n")
}

// onlyWords returns the letters and numbers of text, to compare two captions
// of the same words.
func onlyWords(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, text)
}

// newVoiceCheck begins the check of the next words on the call.
func (m *App) newVoiceCheck() *voiceCheck {
	c := &voiceCheck{agent: m.voice.agentID}
	if last := m.voice.check; last != nil && last.agent == c.agent {
		last.last = nil
		c.last = last
	}
	m.voice.check = c
	return c
}

// finishedSentences returns text up to the end of its last finished sentence.
func finishedSentences(text string) string {
	end := 0
	for i, r := range text {
		next := i + utf8.RuneLen(r)
		wide := strings.ContainsRune("。！？", r)
		if wide || strings.ContainsRune(".!?…؟।", r) && (next >= len(text) || unicode.IsSpace(rune(text[next]))) {
			end = next
		}
	}
	return strings.TrimSpace(text[:end])
}

// checkSpeech looks for a stop and for the answer to the open request in all
// that the person said. The live model can begin to answer the words and then
// hand them over: they are not checked twice.
func (m *App) checkSpeech(spoken voicecall.Spoken, said string) (*voiceCheck, tea.Cmd) {
	state, c := m.voicePrompt(), m.voice.check
	switch {
	case c == nil || c.agent != m.voice.agentID:
		c = nil
	case c.whole && spoken.CallID != "" && spoken.Aside && c.said == said:
		if state != nil && state.request.blockID == c.request {
			return c, m.readVoiceAnswer(state, said, false) // now an unclear answer needs a word
		}
		return c, nil
	case c.whole || !strings.Contains(said, c.said):
		c = nil
	}
	if c == nil {
		c = m.newVoiceCheck()
	}
	c.said, c.whole, c.heard, c.silent = said, true, m.voice.status.Heard, !spoken.Aside
	var answer tea.Cmd
	var q voicelink.Question
	// Words that waited for a new connection can be older than the request.
	if state != nil && state.request.blockID == m.voice.asked && spoken.Ago <= time.Since(m.voice.askedAt) {
		// Their words can hold more than the answer, or no answer at all, so
		// the agent gets them too. A no to the request is not a stop.
		asker := m.askerName(state.request.agentID)
		c.request, c.context = state.request.blockID, []string{prompt.VoiceDuringRequest(asker)}
		q.Text, answer = state.request.spoken(asker), m.readVoiceAnswer(state, said, spoken.Aside && spoken.CallID == "")
	}
	c.more = c.spokeOn()
	if node := m.ws.AgentMgr().Node(c.agent); !c.more && (c.stopped || node == nil || !node.IsActive()) {
		return c, answer
	}
	return c, tea.Batch(answer, m.readVoiceStop(c, q))
}

// spokeOn reports more words after those that stopped the work.
func (c *voiceCheck) spokeOn() bool {
	if !c.stopped || c.first == "" {
		return false
	}
	_, rest, _ := strings.Cut(c.said, c.first)
	return strings.ContainsFunc(rest, unicode.IsLetter)
}

// readVoiceStop asks a small model if the words of c stop the work.
func (m *App) readVoiceStop(c *voiceCheck, q voicelink.Question) tea.Cmd {
	host, ok := m.ws.(shellport.VoiceHost)
	if !ok {
		return nil
	}
	c.reading++
	c.target = m.currentStopTarget(c.agent)
	q.Heard, q.Said, q.Work = m.voice.status.Said, c.said, m.voice.work.Now()
	if last := c.last; last != nil && c.whole && last.reading > 0 {
		// "No changes." can sound like a stop until the next words come.
		last.merged = true
		q.Said = last.asked.Said + "\n" + c.said
	}
	q.Before = m.voice.heardBefore(c, q.Said)
	c.asked = q
	whole := c.whole
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, voiceStopTime)
		defer cancel()
		answer, err := host.ReadVoiceAnswer(ctx, q)
		return voiceStopMsg{check: c, said: q.Said, whole: whole, stop: err == nil && answer.Stop, unread: err != nil}
	})
}

// applyVoiceStop stops the work if the words mean that, and sends them if they
// are for the agent.
func (m *App) applyVoiceStop(msg voiceStopMsg) tea.Cmd {
	c := msg.check
	c.reading--
	// Their answer to a request can come first, and the turn goes on after it.
	target := m.currentStopTarget(c.agent)
	late := !msg.whole && c.whole && c.reading == 0 // all the words are read already
	if msg.stop && !late && !c.stopped && !c.merged && target.workspace == c.target.workspace && target.turn == c.target.turn {
		c.stopped, c.first = m.stopAgentRun(target), msg.said
		c.more = c.whole && c.spokeOn()
		if c.stopped && c.missed {
			c.input = nil // the stop is all that they want
		}
		if c.stopped && c.last != nil && c.last.input != nil {
			c.last.stopped = true // a request that still waits here must not start new work
		}
	}
	if msg.whole && !msg.stop && c.more {
		c.goesOn, c.unread = true, msg.unread
		if c.aside && c.input == nil && !c.sent {
			input := provider.RuntimeInput(provider.OriginRuntimeContext, prompt.VoiceSaid(c.said))
			input.DisplayText = "The work goes on." // the words are in the chat already
			if c.unread {
				input.DisplayText = "The agent reads these words."
			}
			c.input = &input
		}
	}
	switch {
	case c.whole:
		return m.sendCheckedSpeech(c)
	case msg.unread && c.said == msg.said:
		// The network is away, and the speech service can be silent too. The
		// words can be a stop, so the next pause reads them again.
		c.said, m.voice.worded = "", time.Now()
		return nil
	}
	return m.checkSentence()
}

// sendHeldSpeech sends the words that stopped a run, once it has ended, and
// the words that the live model answered alone, once the chat has them.
func (m *App) sendHeldSpeech() tea.Cmd {
	var stopping, missed tea.Cmd
	if c := m.voice.stopping; c != nil {
		stopping = m.sendCheckedSpeech(c)
	}
	if c := m.voice.missed; c != nil {
		missed = m.sendCheckedSpeech(c)
	}
	return tea.Batch(stopping, missed)
}

// sendCheckedSpeech gives the words to the agent when they are checked. Words
// that stopped a run start a new turn when it has ended.
func (m *App) sendCheckedSpeech(c *voiceCheck) tea.Cmd {
	if c.input == nil || c.doubt || c.reading > 0 && (!c.stopped || c.more) {
		return nil
	}
	if c.needless && !c.stopped && m.voice.call != nil && m.voice.handoff == c.call {
		c.needless, c.input = false, nil
		m.voice.handoff, m.voice.declined = "", c.said
		m.voice.post(func(call *voicecall.Call) { call.Declined(c.call) })
		return nil
	}
	if m.voice.missed == c {
		m.voice.missed = nil
	}
	if c.missed && !c.saved && !m.chatHas(c) {
		m.voice.missed = c
		return nil
	}
	m.voice.stopping = nil
	input := *c.input
	if c.stopped {
		if c.silent && !c.goesOn && !m.voice.replied {
			// The agent needs some seconds to say what is half done.
			c.silent = false
			m.voice.post(func(c *voicecall.Call) { c.Remark("I stopped.") })
		}
		node := m.ws.AgentMgr().Node(c.agent)
		if node == nil || c.target.workspace != m.workspaces.switchGen.Load() {
			return nil // the agent of these words is gone
		}
		if node.State != nil && (node.IsActive() || node.State.Cancelling) {
			m.voice.stopping = c
			return nil
		}
		note := prompt.VoiceStopped
		if c.unread {
			note = prompt.VoiceStopUnread
		} else if c.goesOn {
			note = prompt.VoiceGoesOn
		}
		input.ContextParts = append(input.ContextParts, note)
	}
	c.input, c.sent = nil, true
	if c.missed && (!c.later || !m.voice.waiting) {
		m.voice.handoff = "" // the live model waits for no answer
	}
	if text := c.reply; c.missed && text != "" && m.voice.call != nil && !m.voice.spokeOn(c) {
		m.voice.post(func(c *voicecall.Call) { c.Remark(text) })
	}
	input.ContextParts = append(input.ContextParts, c.context...)
	if m.voice.call != nil && m.voice.agentID == c.agent {
		return m.sendSpeech(input)
	}
	return m.admitInput(c.agent, input, 0) // the call ended meanwhile
}

// spokeOn reports that the person says more than the words of c.
func (v *voiceFeature) spokeOn(c *voiceCheck) bool {
	now := onlyWords(v.status.Heard)
	return now != "" && !strings.Contains(onlyWords(c.said), now)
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
	aside   bool // answered by the live model, so no answer is no reason to ask again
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
func (m *App) readVoiceAnswer(state *agentPromptState, said string, aside bool) tea.Cmd {
	host, ok := m.ws.(shellport.VoiceHost)
	if !ok {
		return nil
	}
	v, blockID := &m.voice, state.request.blockID
	if v.unread.blockID != blockID {
		v.unread = voiceWords{blockID: blockID}
	}
	if n := len(v.unread.said); n == 0 || v.unread.said[n-1] != said {
		v.unread.said = append(v.unread.said, said)
	}
	v.readings++
	reading := v.readings
	q := voicelink.Question{Text: state.request.spoken(m.askerName(state.request.agentID)), Heard: v.status.Said, Said: strings.Join(v.unread.said, "\n"), Details: m.requestDetails(state.request)}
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
		return voiceAnswerMsg{blockID: blockID, reading: reading, answer: answer, aside: aside, err: err}
	})
}

// The voice reads out the start of a long command. The small model gets more of
// it, for a person who asks which files it changes.
const spokenTarget, detailTarget = 300, 1500

// requestDetails is what the person can ask about a request: why the agent
// makes it, from its latest talk and its plan.
func (m *App) requestDetails(r agentPromptRequest) string {
	const most = 2500 + detailTarget
	node := m.ws.AgentMgr().Node(r.agentID)
	if node == nil || node.State == nil {
		return ""
	}
	var b strings.Builder
	for _, message := range node.State.Messages.RecentDialogue(8) {
		who := "Person: "
		if message.Role == conversation.RoleAssistant {
			who = "Agent: "
		}
		fmt.Fprintln(&b, who+strings.TrimSpace(message.Content))
	}
	if plan := m.ws.AgentActivity(r.agentID).Plan; plan != nil {
		fmt.Fprintln(&b, "Plan:"+prompt.VoicePlan(plan.Steps))
	}
	command := ""
	if len(r.target) > spokenTarget {
		command = "All of the request: " + ansi.Truncate(r.target, detailTarget, "…")
	}
	for _, line := range []string{command, r.reason, r.risk} {
		if line != "" {
			fmt.Fprintln(&b, line)
		}
	}
	text := []rune(b.String())
	return string(text[max(0, len(text)-most):])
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
	case state.request.open:
		// The agent does not wait. It got the words and replies itself.
	case msg.aside:
		// The live model answered them, for example a remark. Do not ask again.
	case msg.answer.Reply != "":
		m.voice.notes = append(m.voice.notes, prompt.VoiceAnswered(msg.answer.Reply))
		text := msg.answer.Reply + " I still need your answer."
		m.voice.post(func(c *voicecall.Call) { c.Remark(text) })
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
	v.post(func(c *voicecall.Call) { c.Report(text, false) })
}

// passOn lets the voice on the call tell the person what another agent says.
func (m *App) passOn(id, text string) {
	name := m.askerName(id)
	m.voice.notes = append(m.voice.notes, prompt.VoicePassedOn(name, id, text))
	m.voice.post(func(c *voicecall.Call) { c.Report(name+" asks me to tell you: "+text, false) })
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
		b.WriteString(has)
		b.WriteString(" a question for you.")
		for _, item := range items {
			b.WriteString(" ")
			b.WriteString(item.Question)
			if len(item.Options) > 0 {
				b.WriteString(" The options are: ")
				b.WriteString(strings.Join(item.Options, "; "))
				b.WriteString(".")
			}
		}
		return b.String()
	}
	text := needs + " your approval. " + r.question
	if r.target != "" && !strings.Contains(r.question, r.target) {
		text += " " + ansi.Truncate(r.target, spokenTarget, "…")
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
	if m.voice.status.Ready.Engine == voicelink.EngineRelay {
		m.voice.follow(node.State.Messages, m.voice.before, math.MaxUint64) // written before the person spoke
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
		m.leaveCall()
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
	if m.voice.status.Ready.Engine == voicelink.EngineRealtime && m.voice.sent == 0 || !m.voice.waiting {
		running := generation
		if done {
			running = math.MaxUint64
		}
		text := m.voice.unspoken(node.State.Messages, running)
		if m.voice.waiting && !answers && m.voice.growing != "" {
			m.voice.older = m.voice.growing
		}
		switch {
		case ended:
			if text == "" && !m.voice.answered && m.voice.stopped != m.voice.turn {
				text = "I have no reply to read. Check the chat."
			}
			m.voice.waiting = false
			m.voice.autoAgent, m.voice.autoTurn = agentID, m.voice.turn
			id := m.voice.handoff
			m.voice.post(func(c *voicecall.Call) { c.Replied(id, text) })
		case text != "":
			m.voice.answered = true
			earlier := m.voice.waiting && !answers || m.voice.told == m.voice.older
			m.voice.post(func(c *voicecall.Call) { c.Report(text, earlier) })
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

// follow takes the messages of the agent up to now as known to the person.
func (v *voiceFeature) follow(messages *transcript.Conversation, generation, running uint64) {
	v.told, v.toldText, v.toldTurn, v.older = "", 0, generation, ""
	v.unspoken(messages, running)
}

// unspoken takes the agent's messages that the person did not hear. Text of
// the running turn that can still grow waits. Cut text is never spoken.
func (v *voiceFeature) unspoken(messages *transcript.Conversation, running uint64) string {
	var words []string
	v.growing = ""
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
			v.growing = r.ID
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
		voicelink.StateLeaving:      "Ending the call",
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
