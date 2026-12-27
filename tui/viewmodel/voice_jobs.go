package viewmodel

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/voice"
	"crude/core/shellport"
	"crude/tui/voicecall"
	"crude/types/control"
	"crude/types/setting"
	"crude/types/voicelink"
)

// voice_jobs.go runs the voice work that an agent starts by itself: it says
// something, asks and waits for the spoken answer, listens, records, or plays
// a file. A job uses the same call, devices and stop control as the person's
// own voice activities, so the person always sees it and can stop it. The
// permission mode decided before a job arrives here.

type voiceJobKind string

const (
	voiceSay    voiceJobKind = "say"
	voiceAsk    voiceJobKind = "ask"
	voiceListen voiceJobKind = "listen"
	voiceRecord voiceJobKind = "record"
	voicePlay   voiceJobKind = "play"
)

// The ends of a job, as the agent reads them.
const (
	voiceFinished = "finished"
	voiceAnswered = "answered"
	voiceNoAnswer = "no_answer"
	voiceStopped  = "stopped" // by the person, or by another use of voice
	voiceFailed   = "failed"
)

const (
	voiceKeptJobs     = 8
	voiceQueuedJobs   = 8
	voiceLongestWait  = 300 * time.Second
	voiceLongestSound = 1800 // seconds of one recording
	voiceAskPause     = 1200 // milliseconds of silence that end an answer
	voiceAskGrace     = 60 * time.Second
)

type voiceJob struct {
	id      string
	agentID string
	kind    voiceJobKind
	text    string
	route   setting.VoiceRoute // of the speech
	start   voicelink.Start    // of the microphone or the file
	limit   time.Duration      // how long the microphone stays open

	turn    uint64 // the turn of the agent that this window knew when the job came
	worked  bool   // this window has seen the agent at work since then
	seq     uint64 // the call of the current step
	spoken  bool
	began   time.Time // when the microphone opened
	grace   time.Duration
	timeUp  bool
	heard   []string
	saved   *voicelink.Saved
	outcome string // empty while it runs
	fault   string
	waiters []*voiceWaiter
}

// voiceWaiter is a request that waits for a job: for its end, or for the next
// words after those that the agent has.
type voiceWaiter struct {
	request shellport.ControlRequestMsg
	from    int
	news    bool
}

// voiceJobsMsg delivers the replies of jobs that ended and starts the next.
type voiceJobsMsg struct{}

// voiceJobTickMsg ends a wait, or the time of a microphone.
type voiceJobTickMsg struct {
	job    *voiceJob
	waiter *voiceWaiter
	seq    uint64
}

func (j *voiceJob) microphone() bool {
	return j.kind == voiceListen || j.kind == voiceRecord || j.kind == voiceAsk
}

// speaking reports whether the job is at a step that needs no microphone.
func (j *voiceJob) speaking() bool {
	return j.kind == voiceSay || j.kind == voicePlay || j.kind == voiceAsk && !j.spoken && j.text != ""
}

func (v *voiceFeature) jobAt(seq uint64) *voiceJob {
	for _, job := range v.jobs {
		if job.seq == seq {
			return job
		}
	}
	return nil
}

func (v *voiceFeature) jobByID(id string) *voiceJob {
	for _, job := range v.jobs {
		if job.id == id {
			return job
		}
	}
	return nil
}

// addVoiceJob starts a job, or puts speech behind the speech of another agent.
func (m *App) addVoiceJob(job *voiceJob) tea.Cmd {
	v := &m.voice
	v.lastJob++
	job.id = fmt.Sprintf("voice-%d", v.lastJob)
	if node := m.ws.AgentMgr().Node(job.agentID); node != nil && node.State != nil {
		job.turn, job.worked = node.State.TurnIdentity.Generation, node.IsActive()
	}
	v.jobs = append(v.jobs, job)
	for i := 0; len(v.jobs) > voiceKeptJobs+voiceQueuedJobs && i < len(v.jobs); {
		if v.jobs[i].outcome != "" {
			v.jobs = append(v.jobs[:i:i], v.jobs[i+1:]...)
			continue
		}
		i++
	}
	if v.activity != "" {
		v.queue = append(v.queue, job)
		return nil
	}
	return m.openVoiceJob(job)
}

func (m *App) openVoiceJob(job *voiceJob) tea.Cmd {
	activity, start := voicelink.ActivityListen, job.start
	switch {
	case job.kind == voicePlay:
		activity = voicelink.ActivityPlay
	case job.speaking():
		activity, start = voicelink.ActivitySpeak, voicelink.Start{Route: job.route}
	}
	reading, reader := m.voice.reading, m.voice.agentID
	cmd := m.openVoice(activity, job.agentID, start)
	if cmd == nil {
		job.outcome, job.fault = voiceFailed, "This window cannot use voice now."
		m.settleVoiceJob(job)
		return nil
	}
	m.voice.job, job.seq = job, m.voice.seq
	if reading != "" {
		m.voice.resume, m.voice.resumeAgent = reading, reader
	}
	if activity == voicelink.ActivitySpeak {
		text := job.text
		m.voice.post(func(c *voicecall.Call) { c.Speak(text); c.EndTurn() })
	}
	return cmd
}

// voiceJobStatus follows the call of a job. A recording goes on here after
// the person stopped it, until its file is saved.
func (m *App) voiceJobStatus(job *voiceJob, msg voiceStatusMsg) tea.Cmd {
	current := m.voice.job == job
	if current {
		if m.voice.call == nil {
			m.voice.call = msg.call
		}
		m.voice.status = msg.status
	}
	if job.outcome != "" {
		if msg.call != nil && !msg.status.Ended {
			msg.call.Cancel() // it was stopped while it opened
		}
		return nil
	}
	if msg.status.Saved != nil {
		job.saved = msg.status.Saved
	}
	if !msg.status.Ended {
		if current && msg.status.Open && job.began.IsZero() {
			job.began = time.Now()
			return m.voiceJobTimer(job, nil, job.limit)
		}
		return nil
	}
	if current {
		m.voice.job = nil
		m.stopVoice()
	}
	switch {
	case msg.status.Err != nil && len(job.heard) == 0 && job.saved == nil:
		job.outcome, job.fault = voiceFailed, readerSentence(msg.status.Err)
	case job.kind == voiceAsk && !job.spoken && job.text != "":
		job.spoken = true
		if current {
			return m.openVoiceJob(job)
		}
		job.outcome = voiceStopped
	case job.kind == voiceAsk:
		job.outcome = voiceNoAnswer
	default:
		job.spoken = job.kind == voiceSay
		job.outcome = voiceFinished
		if job.microphone() && !job.timeUp {
			job.outcome = voiceStopped
		}
	}
	m.settleVoiceJob(job)
	return nil
}

// voiceJobHeard takes a finished sentence of the person or the room.
func (m *App) voiceJobHeard(job *voiceJob, text string) {
	if text = strings.TrimSpace(text); text == "" || job.outcome != "" {
		return
	}
	job.heard = append(job.heard, text)
	if job.kind == voiceAsk {
		job.outcome = voiceAnswered
		if m.voice.job == job {
			m.voice.job = nil
			m.stopVoice()
		}
		m.settleVoiceJob(job)
		return
	}
	waiting := job.waiters[:0]
	for _, w := range job.waiters {
		if w.news {
			m.voice.replies = append(m.voice.replies, m.voiceJobReply(job, w))
			m.wakeVoiceJobs()
			continue
		}
		waiting = append(waiting, w)
	}
	job.waiters = waiting
}

// settleVoiceJob answers everyone who waits for a job that ended.
func (m *App) settleVoiceJob(job *voiceJob) {
	for _, w := range job.waiters {
		m.voice.replies = append(m.voice.replies, m.voiceJobReply(job, w))
	}
	job.waiters = nil
	m.wakeVoiceJobs()
}

// wakeVoiceJobs comes back to Update for the replies and the next job. Stop
// runs in places that cannot return a command.
func (m *App) wakeVoiceJobs() {
	if bus := m.eventBus; bus != nil {
		go bus.SendContext(context.Background(), voiceJobsMsg{})
	}
}

func (m *App) applyVoiceJobs() tea.Cmd {
	v := &m.voice
	commands := v.replies
	v.replies = nil
	if v.activity == "" {
		if len(v.queue) > 0 {
			next := v.queue[0]
			v.queue = v.queue[1:]
			commands = append(commands, m.openVoiceJob(next))
		} else if v.resume != "" {
			last, agent := v.resume, v.resumeAgent
			v.resume, v.resumeAgent = "", ""
			if agent == m.activeAgentTabID() && v.reading == "" {
				commands = append(commands, m.readNextReply(agent, last))
			}
		}
	}
	return tea.Batch(commands...)
}

// stopVoiceJob ends the job of the call that stops. A recording keeps its
// call until the core wrote the words and the file: only the microphone
// closes now. It reports whether the call must stay.
func (m *App) stopVoiceJob() bool {
	v := &m.voice
	job := v.job
	if job == nil {
		return false
	}
	v.job = nil
	for _, waiting := range v.queue {
		waiting.outcome = voiceStopped
		m.settleVoiceJob(waiting)
	}
	v.queue = nil
	if v.activity == voicelink.ActivityListen && v.call != nil && job.kind != voiceAsk {
		v.post((*voicecall.Call).Finish)
		return true
	}
	if job.outcome = voiceStopped; job.timeUp {
		job.outcome = voiceNoAnswer
	}
	m.settleVoiceJob(job)
	return false
}

// endOrphanedVoiceJob closes the microphone of an agent that works no more:
// nobody waits for the words. The agent's request can arrive before the news
// that its turn began. An agent that looks idle in the turn this window knew
// then has not finished: its next turn, or its work, comes first.
func (m *App) endOrphanedVoiceJob() {
	job := m.voice.job
	if job == nil || !job.microphone() {
		return
	}
	node := m.ws.AgentMgr().Node(job.agentID)
	switch {
	case node != nil && node.IsActive():
		job.worked = true
	case node == nil || node.State == nil || job.worked || node.State.TurnIdentity.Generation > job.turn:
		m.stopVoice()
	}
}

func (m *App) voiceJobTimer(job *voiceJob, waiter *voiceWaiter, after time.Duration) tea.Cmd {
	seq := job.seq
	return tea.Tick(after, func(time.Time) tea.Msg { return voiceJobTickMsg{job: job, waiter: waiter, seq: seq} })
}

func (m *App) voiceJobTick(msg voiceJobTickMsg) tea.Cmd {
	job := msg.job
	if msg.waiter != nil {
		for i, w := range job.waiters {
			if w == msg.waiter {
				job.waiters = append(job.waiters[:i:i], job.waiters[i+1:]...)
				return m.voiceJobReply(job, w)
			}
		}
		return nil
	}
	if m.voice.job != job || job.seq != msg.seq {
		return nil
	}
	state := m.voice.status.State
	if talking := state == voicelink.StateHearing || state == voicelink.StateTranscribing; job.kind == voiceAsk && talking && job.grace < voiceAskGrace {
		job.grace += time.Second // let the person finish the answer
		return m.voiceJobTimer(job, nil, time.Second)
	}
	job.timeUp = true
	m.stopVoice()
	m.forceFrame()
	return nil
}

// waitForVoiceJob answers a request when the job ends, has news, or after
// wait. A job that ended is answered now.
func (m *App) waitForVoiceJob(job *voiceJob, request shellport.ControlRequestMsg, from int, news bool, wait time.Duration) tea.Cmd {
	w := &voiceWaiter{request: request, from: from, news: news}
	if job.outcome != "" || wait <= 0 || news && len(job.heard) > from {
		return m.voiceJobReply(job, w)
	}
	job.waiters = append(job.waiters, w)
	return m.voiceJobTimer(job, w, min(wait, voiceLongestWait))
}

// voiceJobReply says what a job did, in words that need no other source.
func (m *App) voiceJobReply(job *voiceJob, w *voiceWaiter) tea.Cmd {
	if job.outcome == voiceFailed {
		return m.failShellControl(w.request, control.Unavailable, job.fault)
	}
	out := map[string]any{"call_id": job.id, "active": job.outcome == ""}
	if job.outcome != "" {
		out["outcome"] = job.outcome
	}
	switch job.kind {
	case voiceSay:
		out["said"] = job.spoken
	case voiceAsk:
		out["asked"] = job.spoken || job.text == ""
		if len(job.heard) > 0 {
			out["answer"] = strings.Join(job.heard, " ")
		}
	case voiceListen, voiceRecord:
		if job.start.Transcribe {
			from := min(max(0, w.from), len(job.heard))
			out["heard"], out["next"] = append([]string{}, job.heard[from:]...), len(job.heard)
		}
		if job.saved != nil {
			out["saved"] = job.saved
		}
	}
	var next string
	switch {
	case job.outcome == voiceStopped:
		next = "The person stopped it, or used voice for something else. Do not start it again without a reason."
	case job.outcome == voiceNoAnswer:
		next = "The person did not answer aloud. Continue, or ask in the chat."
	case job.outcome == "" && job.microphone():
		next = "The microphone is open. Use voice.heard with call_id and next as from for more words, or voice.stop to end it."
	case job.saved != nil && job.saved.Peak < -70:
		next = "The recording has no sound. The microphone can be off or muted."
	}
	if next != "" {
		out["next_step"] = next
	}
	raw, _ := json.Marshal(out)
	return m.replyShellControl(w.request, control.Result{State: control.Applied, Output: raw})
}

// label is the job in the stop control.
func (j *voiceJob) label(state string) string {
	switch {
	case j.kind == voicePlay:
		return "Playing " + filepath.Base(j.start.Path)
	case j.kind == voiceSay:
		return "Speaking"
	case j.speaking():
		return "Asking you"
	case j.began.IsZero():
		return "Opening the microphone"
	case j.kind == voiceAsk && state == voicelink.StateTranscribing:
		return "Writing down"
	case j.kind == voiceAsk:
		return "Waits for your answer"
	}
	open := time.Since(j.began).Truncate(time.Second)
	name := "Listening"
	if j.start.Path != "" {
		name = "Recording"
	}
	return fmt.Sprintf("%s %d:%02d", name, int(open.Minutes()), int(open.Seconds())%60)
}

// voiceRefusal says why an agent cannot use voice now, or is empty.
func (m *App) voiceRefusal(kind voiceJobKind) (control.FaultCode, string) {
	allowed := m.ws.LoadAppSettings().Voice
	microphone := (&voiceJob{kind: kind}).microphone()
	switch {
	case !allowed.AgentsSpeak():
		return control.Denied, "The person turned off voice for agents in Settings > Voice. Use the chat."
	case microphone && !allowed.AgentsListen():
		return control.Denied, "The person lets agents speak but not listen. Change it only in Settings > Voice."
	}
	if _, sound := m.voiceDevices(); !sound {
		return control.Unavailable, "This window has no sound device. Use the chat, or generate_speech for a file."
	}
	v := &m.voice
	switch {
	case v.activity == "":
		return "", ""
	case !microphone && v.job != nil && !v.job.microphone():
		if len(v.queue) >= voiceQueuedJobs {
			return control.Unavailable, "Too much speech waits already. Let the person listen first."
		}
		return "", "" // it speaks after the other
	case v.job != nil:
		return control.Unavailable, "An agent uses the microphone now. Wait until voice.inspect shows no job."
	case v.activity == voicelink.ActivityConverse:
		return control.Unavailable, "The person is in a conversation with another agent. Use the chat."
	}
	return control.Unavailable, "The person uses voice now. Try again when voice.inspect shows no activity."
}

// voiceServices lists what an agent can choose for speech, live conversation
// and listening, with the voices of each account.
func (m *App) voiceServices() map[voice.Kind][]map[string]any {
	const most = 60
	services := map[voice.Kind][]map[string]any{}
	accounts, now := m.ws.AllAccounts(), time.Now()
	for _, kind := range voice.Kinds {
		for _, c := range voice.Offering(kind, accounts, now) {
			entry := map[string]any{"account_id": c.AccountID, "label": c.Account, "model": c.Model}
			if kind != voice.Transcription {
				entry["voice"], entry["speed"] = c.Voice, c.Service.SpeedFor(c.Model)
				var voices []string
				for _, v := range c.Service.VoicesFor(c.Model) {
					voices = append(voices, v.ID)
				}
				if len(voices) > most {
					entry["more_voices"] = len(voices) - most
					voices = voices[:most]
				}
				entry["voices"] = voices
				switch c.Service.StyleFor(c.Model) {
				case "":
				case "choice":
					entry["styles"] = c.Service.Styles
				default:
					entry["styles"] = "any words, such as calm and slow"
				}
			}
			if c.Service.Probe {
				entry["probe"] = true
			}
			services[kind] = append(services[kind], entry)
		}
	}
	return services
}
