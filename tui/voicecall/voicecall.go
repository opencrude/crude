// Package voicecall runs one voice activity for the shell: it opens the
// core's voice stream and the sound devices, moves audio between them, and
// reports what the person and the speech model say. It knows no widgets;
// the view model shows its Status and hands it the agent's replies.
package voicecall

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"crude/internal/audio"
	"crude/internal/audiodevice"
	"crude/types/voicelink"
)

// Host opens voice streams (shellport.VoiceHost).
type Host interface {
	OpenVoice(ctx context.Context, start voicelink.Start) (voicelink.Link, error)
}

// Options configure a call.
type Options struct {
	Start voicelink.Start
	// Devices opens the sound devices: the viewer's in a browser shell. Nil
	// uses this computer's.
	Devices audiodevice.Opener
	// Spoke receives each finished thing the person said that is for the
	// agent or the composer: dictation, a listening job or a completed
	// spoken request from the conversation owner.
	Spoke func(Spoken)
	// Update receives every change of Status. Both callbacks run off the
	// caller's goroutine and must not block.
	Update func(Status)
}

// Spoken is one finished thing the person said.
type Spoken struct {
	Text    string
	History []voicelink.Line
	// CallID correlates the agent reply to one live spoken turn.
	CallID string
	// Voice is the recording for an agent that can hear, or empty.
	Voice string
	// Ago is the age of words that waited for a new connection.
	Ago time.Duration
	// Aside means that the live model answers them by itself. With a CallID
	// they came as an aside before.
	Aside bool
}

// Status is what the person sees of a call.
type Status struct {
	Activity string
	Ready    voicelink.Ready
	State    string
	// Heard is the person's words of the current turn; Said the speech
	// model's words of its current reply. HeardDone means that no more words
	// come for Heard.
	Heard     string
	HeardDone bool
	// Earlier is what the person said in the turns just before Heard, one
	// turn on each line.
	Earlier string
	Said    string
	Notice  string
	// Turn is true while the microphone sends what the person says. With push
	// to talk it is false from End turn until the reply ends.
	Turn bool
	// Open is true from the first sound of the microphone. A browser asks the
	// person first, so an opened call does not hear yet.
	Open bool
	// Missed means that the person's last turn had no words, so there is no
	// reply to wait for.
	Missed bool
	// Saved is the file of a recording.
	Saved *voicelink.Saved
	// Ended reports the end of the call, with Err when it failed.
	Ended bool
	Err   error
}

// Call is a running voice activity.
type Call struct {
	options Options
	link    voicelink.Link // the receive loop replaces it under mu
	page    audiodevice.Conversation
	cancel  context.CancelFunc
	ctx     context.Context
	done    chan struct{}

	mu         sync.Mutex
	status     Status
	device     *audiodevice.Duplex
	mic        []int16
	listenFrom int64 // first device sample of the current push-to-talk turn
	cleaned    int64 // next sample from the device's echo filter
	sendAt     int64 // absolute capture boundary when Send overtakes the filter

	meter atomic.Pointer[audiodevice.Duplex] // device, for Levels

	// out holds the messages for the core in their order. Only one goroutine
	// sends, so a turn never ends before its last sound.
	out    []voicelink.Up
	queued int // audio messages in out
	wake   chan struct{}
	ready  bool // the core runs the activity; before that, out waits

	early audio.Detector // finds the first word before Ready
	begun bool           // it did

	muted   bool      // the person interrupted this reply: drop the rest of it
	stale   time.Time // when a live model last sent sound of an interrupted reply
	stopped bool
	peak    float64 // loudest sound of the person's turn
	speech  audio.Detector
	spoke   bool   // the person's turn has speech
	length  int    // samples of the person's turn
	turn    uint64 // counts turn changes, so a late reply opens no old one
	heard   string // the captions of status.Heard as they came
	// saidDone marks a finished reply: its words stay shown until the next
	// one starts.
	saidDone bool
	// replying is true from the first sound of a live reply to its end. A
	// hand-off in the middle of it does not start a new count of the sound.
	replying bool
	// loud is when the last sound of speech that arrived has played, and left
	// when the person said goodbye.
	loud, left time.Time
}

// Start opens the stream and the sound devices. A person who starts to talk
// can speak at once. Other activities open the devices when the core says what
// runs them.
func Start(ctx context.Context, host Host, options Options) (*Call, error) {
	ctx, cancel := context.WithCancel(ctx)
	link, err := host.OpenVoice(ctx, options.Start)
	if err != nil {
		cancel()
		return nil, err
	}
	c := &Call{ctx: ctx, done: make(chan struct{}), options: options, link: link, cancel: cancel, wake: make(chan struct{}, 1), status: Status{Activity: options.Start.Activity}}
	context.AfterFunc(ctx, c.Stop)
	go c.transmit()
	go c.receive()
	if a := options.Start.Activity; a == voicelink.ActivityConverse || a == voicelink.ActivityTranscribe {
		go c.openEarly()
	}
	return c, nil
}

// post queues a message for the core. It runs under c.mu.
func (c *Call) post(m voicelink.Up) {
	if c.stopped || c.ctx.Err() != nil {
		return
	}
	if len(m.Audio) > 0 {
		if c.queued++; c.queued > maxQueued {
			go c.end(errors.New("the connection is too slow for voice. Check the network, then start again"))
			return
		}
	}
	c.out = append(c.out, m)
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// transmit sends the queued messages in order.
func (c *Call) transmit() {
	for {
		c.mu.Lock()
		var batch []voicelink.Up
		if c.ready {
			batch, c.out = c.out, nil
		}
		c.mu.Unlock()
		for _, m := range batch {
			if c.ctx.Err() != nil {
				return
			}
			// Both carriers use the call's one delivery queue. A send error
			// means it could not retain the message, not a transient failure.
			c.mu.Lock()
			link := c.link
			c.mu.Unlock()
			if err := link.Send(m); err != nil {
				c.end(err)
				return
			}
			if len(m.Audio) > 0 {
				c.mu.Lock()
				c.queued--
				c.mu.Unlock()
			}
		}
		if len(batch) > 0 {
			continue
		}
		select {
		case <-c.ctx.Done():
			return
		case <-c.wake:
		}
	}
}

// receive handles the core's messages until the stream ends.
func (c *Call) receive() {
	for {
		m, err := c.link.Recv()
		if err != nil {
			if lost, ok := c.dropped(c.link); ok && m.Fault == "" {
				if err = c.rejoin(lost); err == nil {
					continue
				}
			}
			if errors.Is(err, io.EOF) {
				err = nil
			}
			c.end(err)
			return
		}
		if c.ctx.Err() != nil {
			return
		}
		if err := c.handle(m); err != nil {
			c.end(err)
			return
		}
		if m.Spoken && c.playsOnly() {
			// The core finished synthesis. The device may still hold the tail.
			c.mu.Lock()
			device := c.device
			c.mu.Unlock()
			if device != nil {
				for device.Pending() > 0 {
					select {
					case <-c.ctx.Done():
						return
					case <-time.After(20 * time.Millisecond):
					}
				}
				select {
				case <-c.ctx.Done():
					return
				case <-time.After(40 * time.Millisecond):
				}
			}
			c.end(nil)
			return
		}
	}
}

func (c *Call) handle(m voicelink.Down) error {
	c.mu.Lock()
	if c.stopped || c.ctx.Err() != nil {
		c.mu.Unlock()
		return context.Canceled
	}
	previous := c.status
	if m.Ready != nil {
		c.status.Ready = *m.Ready
		if err := c.openDevices(m.Ready.Speaks); err != nil {
			c.mu.Unlock()
			return err
		}
		if !c.ready {
			c.release()
			if c.page != nil {
				go c.watchDelivery(c.page)
			}
		}
	}
	device := c.device
	// The local detector can hear a cough before the service hears any
	// words. Hold sound without sending a cancellation until confirmed.
	if device != nil && !m.Interrupted && c.status.Ready.Engine == voicelink.EngineRealtime && !c.manual() && len(m.Audio) == 0 {
		switch m.State {
		case voicelink.StateHearing:
			device.Hold(true)
		case voicelink.StateSpeaking, voicelink.StateListening:
			device.Hold(false)
		}
	}
	speaking := len(m.Audio) > 0 && m.State == voicelink.StateSpeaking
	drop := c.muted
	if !c.stale.IsZero() {
		// The rest of an interrupted reply can still be on its way, also after
		// a stall. With push to talk only the person's turn or an agent's
		// report starts new speech; hands-free, a gap shows a new reply.
		switch now := time.Now(); {
		case !speaking:
			drop = true
		case c.manual() || now.Sub(c.stale) < staleGap:
			c.stale, drop = now, true
		default:
			c.stale = time.Time{}
		}
	}
	if speaking && drop {
		m.State = ""
	}
	if len(m.Audio) > 0 && device != nil && !drop {
		if c.manual() && c.status.Turn && speaking {
			// An unsolicited reply pauses but does not commit the person's
			// turn. Keep any partial frame and the matching speech state.
			c.setTurn(false)
		}
		if speaking && !c.replying && c.status.Ready.Engine == voicelink.EngineRealtime {
			device.BeginReply()
			c.replying = true
		}
		device.Play(audio.Samples(m.Audio))
		if speaking {
			c.loud = time.Now().Add(device.Pending())
		}
	}
	if m.Interrupted && device != nil {
		pending := device.Pending()
		played := device.Stop()
		if c.status.Ready.Engine == voicelink.EngineRealtime && (played > 0 || pending > 0) {
			c.post(voicelink.Up{Cancel: true, PlayedMS: played.Milliseconds()})
		}
		if c.status.Ready.Engine == voicelink.EngineRelay {
			c.muted = true
		}
	}
	if m.State != "" && c.left.IsZero() {
		c.status.State = m.State
	}
	if m.State == voicelink.StateReconnecting {
		c.status.HeardDone, c.saidDone = true, true // the next connection starts new captions
	}
	if m.Notice != "" {
		c.status.Notice = m.Notice
	}
	if m.Saved != nil {
		c.status.Saved = m.Saved
	}
	var spoken Spoken
	if m.Heard != nil {
		if c.status.HeardDone {
			c.status.Earlier = lastTurns(c.status.Earlier, c.status.Heard)
		}
		c.heard, c.status.HeardDone = merge(c.heard, c.status.HeardDone, *m.Heard)
		c.status.Heard = voicelink.Tidy(c.heard) // like the request and the chat
		// A caption is not a request. Only dictation and listen jobs
		// consume it directly; both conversation engines use Down.Call.
		if m.Heard.Final {
			if c.options.Start.Activity != voicelink.ActivityConverse {
				spoken.Text = strings.TrimSpace(c.heard)
			}
			if c.status.Ready.Engine == voicelink.EngineRelay {
				c.muted = false
			}
		}
	}
	if m.Said != nil {
		c.status.Said, c.saidDone = merge(c.status.Said, c.saidDone, *m.Said)
	}
	// The next words are a new reply. Some services end one without its text.
	c.saidDone = c.saidDone || m.Interrupted || m.State == voicelink.StateListening && len(m.Audio) == 0
	if m.Interrupted || m.Said != nil && m.Said.Final || m.State == voicelink.StateListening || m.State == voicelink.StateReconnecting {
		c.replying = false
	}
	if m.Call != nil {
		spoken = Spoken{Text: m.Call.Request, CallID: m.Call.CallID, History: m.Call.History, Voice: m.Call.Voice, Ago: m.Call.Ago, Aside: m.Call.Aside}
	}
	if m.Aside != "" {
		spoken = Spoken{Text: m.Aside, Aside: true, Ago: m.AsideAgo}
	}
	if c.manual() && !c.status.Turn {
		realtime := c.status.Ready.Engine == voicelink.EngineRealtime
		nothing := m.Heard != nil && m.Heard.Final && c.status.Heard == ""
		// A relay reports each spoken reply; a live model goes back to
		// listening. A turn without words or with a problem has no reply.
		c.status.Missed = c.status.Missed || nothing && !realtime
		if m.Spoken || nothing && !realtime || m.State == voicelink.StateListening && (realtime || m.Notice != "") {
			go c.openTurn(c.turn)
		}
	}
	status := c.status
	c.mu.Unlock()
	if spoken.Text != "" && c.options.Spoke != nil {
		c.options.Spoke(spoken)
	}
	// Do not wake the shell for each PCM frame.
	if previous != status {
		c.update(status)
	}
	return nil
}

// lastTurns adds a finished turn to the few before it.
func lastTurns(earlier, turn string) string {
	if turn = strings.Join(strings.Fields(turn), " "); turn == "" {
		return earlier
	}
	lines := append(strings.Split(earlier, "\n"), turn)
	return strings.TrimSpace(strings.Join(lines[max(0, len(lines)-3):], "\n"))
}

// merge applies a transcript piece to what came before. A piece after a
// final one starts a new turn. An empty final piece only ends the turn: the live
// service of ChatGPT sends one at times, and the words left the screen.
func merge(before string, done bool, t voicelink.Text) (string, bool) {
	ends := t.Final && t.Text == ""
	if done || t.Replace && !ends {
		before = ""
	}
	if ends {
		return before, true
	}
	return before + t.Text, t.Final
}

// openDevices opens what the activity needs. A conversation whose replies
// are not spoken still listens.
func (c *Call) openDevices(speaks bool) error {
	if c.device != nil {
		return nil
	}
	mode := audiodevice.Both
	switch {
	case c.playsOnly():
		mode = audiodevice.Playback
	case c.options.Start.Activity == voicelink.ActivityTranscribe, c.options.Start.Activity == voicelink.ActivityListen, !speaks:
		mode = audiodevice.Capture
	}
	open := c.options.Devices
	var err error
	if open != nil {
		c.device, err = audiodevice.New(func(mode audiodevice.Mode) (audiodevice.Backend, error) {
			backend, err := open(mode)
			if page, ok := backend.(audiodevice.Conversation); err == nil && ok && c.options.Start.Activity == voicelink.ActivityConverse {
				c.page = page
				page.OnReturn(c.returned)
			}
			return backend, err
		}, mode, c.capture)
	} else {
		c.device, err = audiodevice.Open(mode, c.capture)
	}
	if err != nil {
		return err
	}
	c.meter.Store(c.device)
	if !c.playsOnly() {
		c.peak = audio.Silence
		c.setTurn(true)
		c.cue(yourTurn)
	}
	go func(device *audiodevice.Duplex) {
		select {
		case <-c.ctx.Done():
		case err := <-device.Failed():
			if err != nil {
				c.end(err)
			}
		}
	}(c.device)
	return nil
}

// capture sends the microphone in 20 ms frames.
func (c *Call) capture(samples []int16, first int64, capturedAt time.Time) {
	c.mu.Lock()
	if c.stopped || c.ctx.Err() != nil {
		c.mu.Unlock()
		return
	}
	firstCapture := !c.status.Open
	c.status.Open = true
	c.cleaned = first + int64(len(samples))
	if !c.status.Turn {
		status := c.status
		c.mu.Unlock()
		if firstCapture {
			c.update(status)
		}
		return
	}
	// Only drain the audio that the device had captured at Send. No
	// sleep, no extra recording, no waiting on the input thread.
	finishing := c.sendAt > 0 && c.cleaned >= c.sendAt
	if finishing {
		samples = samples[:max(0, c.sendAt-first)]
	}
	// The cleaner can finish an old period after the microphone reopens.
	// Trim by sample, including blocks split across the filter delay.
	if c.manual() && first < c.listenFrom {
		skip := c.listenFrom - first
		if skip >= int64(len(samples)) {
			c.mu.Unlock()
			return
		}
		samples = samples[skip:]
	}
	before := c.length
	c.peak, c.length = max(c.peak, audio.Level(samples)), c.length+len(samples)
	c.mic = append(c.mic, samples...)
	for len(c.mic) >= audio.FrameSamples {
		frame := c.mic[:audio.FrameSamples:audio.FrameSamples]
		c.mic = c.mic[audio.FrameSamples:]
		if c.manual() && !c.spoke {
			c.spoke, _ = c.speech.Speech(frame, audio.LinkRate)
		}
		var age time.Duration
		if !capturedAt.IsZero() {
			age = max(time.Millisecond, time.Since(capturedAt))
			capturedAt = capturedAt.Add(audio.FrameDuration)
		}
		if !c.ready {
			c.waitsForWords(frame)
		}
		c.post(voicelink.Up{Audio: audio.Bytes(frame), Age: age})
	}
	if len(c.mic) == 0 {
		c.mic = nil
	}
	if finishing {
		c.sendAt = 0
		c.commitLocked("")
		return
	}
	limit := audio.SamplesIn(longestTurn, audio.LinkRate)
	full, spoke := c.manual() && before < limit && c.length >= limit, c.spoke
	status := c.status
	c.mu.Unlock()
	if firstCapture {
		c.update(status)
	}
	switch {
	case full && spoke:
		c.endTurn("Your turn reached 10 minutes, so Crude sent it.")
	case full:
		go c.end(errors.New("nobody spoke for 10 minutes, so Crude turned off the microphone"))
	}
}

func (c *Call) send(message voicelink.Up) {
	c.mu.Lock()
	c.post(message)
	c.mu.Unlock()
}

// Speak adds text to read aloud, a streaming relay reply or a new
// question in a live conversation.
func (c *Call) Speak(text string) {
	c.mu.Lock()
	muted := c.muted
	c.mu.Unlock()
	if text != "" && !muted {
		c.send(voicelink.Up{Text: text})
	}
}

// Admitted confirms that the agent accepted the transcript, not merely that the shell saw it.
func (c *Call) Admitted(id string) { c.send(voicelink.Up{Admitted: id}) }

// Declined returns words that the agent does not need to the live speech model.
func (c *Call) Declined(id string) { c.send(voicelink.Up{Declined: id}) }

// Replied ends the agent's reply. A live speech model gets the whole reply
// as the answer to its request; a relay conversation speaks what is left.
func (c *Call) Replied(callID, reply string) {
	c.mu.Lock()
	c.stale = time.Time{} // the model speaks about this now
	if callID != "" {
		c.post(voicelink.Up{CallID: callID, Output: reply})
		c.mu.Unlock()
		return
	}
	muted, ready, turn := c.muted, c.status.Ready, c.turn
	c.mu.Unlock()
	switch {
	case ready.Engine == voicelink.EngineRealtime:
		// The request came from before this call, so the model has no
		// hand-off to answer. It still says the result.
		if reply != "" {
			c.send(voicelink.Up{Output: reply})
		}
	case !ready.Speaks:
		c.openTurn(turn) // the reply is on the screen
	case !muted:
		c.send(voicelink.Up{Flush: true})
	}
}

// Report speaks a whole message that the agent wrote while its work goes on.
// earlier marks one from before it had the person's last words.
func (c *Call) Report(text string, earlier bool) {
	c.report(voicelink.Up{Interim: text, Earlier: earlier})
}

// Remark says text now, or never if the person speaks on first.
func (c *Call) Remark(text string) { c.report(voicelink.Up{Interim: text, Passing: true}) }

func (c *Call) report(m voicelink.Up) {
	c.mu.Lock()
	c.stale = time.Time{} // the model speaks about this now
	live := c.status.Ready.Engine == voicelink.EngineRealtime
	if live {
		c.post(m)
	}
	c.mu.Unlock()
	if !live {
		c.Speak(m.Interim)
		c.Replied("", "")
	}
}

// HandOver makes a request of words that the live model answers by itself, and
// the voice says that it looks into them. The words come back as Spoken, or not
// at all when the answer has ended meanwhile.
func (c *Call) HandOver(said, reply string) { c.send(voicelink.Up{Agent: said, Interim: reply}) }

// Typed tells a live speech model what the person wrote in the chat.
func (c *Call) Typed(text string) { c.send(voicelink.Up{Typed: text}) }

// Progress tells a live speech model what the agent is doing while it works.
func (c *Call) Progress(status string) {
	if status != "" {
		c.send(voicelink.Up{Tell: status})
	}
}

// EndTurn ends the person's turn now: the push-to-talk key, or the end of a
// dictation. For speak it ends the text.
func (c *Call) EndTurn() { c.endTurn("") }

func (c *Call) endTurn(notice string) {
	if c.options.Start.Activity == voicelink.ActivitySpeak {
		c.send(voicelink.Up{Flush: true})
		return
	}
	c.mu.Lock()
	if c.manual() && !c.ready {
		c.mu.Unlock() // the person can speak, but nobody takes the turn yet
		return
	}
	if c.manual() && c.device != nil && c.status.Turn && notice == "" {
		if c.sendAt != 0 {
			c.mu.Unlock()
			return
		}
		if end, _ := c.device.CaptureBoundary(); end > c.cleaned && end > c.listenFrom {
			c.sendAt = end
			c.mu.Unlock()
			return
		}
	}
	c.commitLocked(notice)
}

// commitLocked releases c.mu before publishing the new state.
func (c *Call) commitLocked(notice string) {
	if c.manual() {
		if !c.status.Turn {
			c.mu.Unlock()
			return
		}
		if c.peak <= audio.SpeechFloor && !c.spoke {
			// Do not commit filter noise. A quick tap keeps listening
			// without reporting a microphone problem.
			if audio.Duration(c.length, audio.LinkRate) >= time.Second/2 {
				c.status.Notice, c.status.Missed = "Crude did not hear speech. Check the microphone, then speak again.", true
			}
			status := c.status
			c.mu.Unlock()
			c.update(status)
			return
		}
	}
	if len(c.mic) > 0 {
		c.post(voicelink.Up{Audio: audio.Bytes(c.mic)})
		c.mic = nil
	}
	c.post(voicelink.Up{Commit: true, Flush: c.options.Start.Activity == voicelink.ActivityTranscribe})
	if c.manual() {
		c.finishTurn()
		c.stale = time.Time{}
		c.status.State, c.status.Notice, c.status.Missed = voicelink.StateTranscribing, notice, false
		c.cue(turnSent)
	}
	status := c.status
	c.mu.Unlock()
	c.update(status)
}

// Finish closes the microphone of listen now. The call ends by itself when the
// core wrote down the last words and saved the file.
func (c *Call) Finish() {
	c.mu.Lock()
	if c.stopped || c.options.Start.Activity != voicelink.ActivityListen || !c.status.Turn {
		c.mu.Unlock()
		c.Stop()
		return
	}
	if len(c.mic) > 0 {
		c.post(voicelink.Up{Audio: audio.Bytes(c.mic)})
	}
	c.post(voicelink.Up{Flush: true})
	c.finishTurn()
	c.status.State = voicelink.StateTranscribing
	device, status := c.device, c.status
	c.mu.Unlock()
	_ = device.Close()
	c.update(status)
	time.AfterFunc(finishLimit, func() { c.end(errors.New("the voice service did not finish")) })
}

// finishLimit bounds the last transcript and the save of a recording.
const finishLimit = 3 * time.Minute

// playsOnly reports whether the activity needs no microphone.
func (c *Call) playsOnly() bool {
	return c.options.Start.Activity == voicelink.ActivitySpeak || c.options.Start.Activity == voicelink.ActivityPlay
}

// TakeTurn stops the reply and opens the microphone (push to talk).
func (c *Call) TakeTurn() {
	c.Hush()
	c.mu.Lock()
	turn := c.turn
	c.mu.Unlock()
	c.openTurn(turn)
}

// Sounds that say whose turn it is, for a person who does not look.
var yourTurn, turnSent = audio.Cue(520, 780), audio.Cue(620, 470)

// maxQueued is how many 20 ms frames may wait for a slow connection.
const maxQueued = 1500

// staleGap without sound ends an interrupted reply.
const staleGap = 700 * time.Millisecond

// longestTurn bounds an open microphone with push to talk: the turn is sent,
// or the conversation ends when nobody spoke.
var longestTurn = 10 * time.Minute

func (c *Call) manual() bool {
	return c.options.Start.PushToTalk && c.options.Start.Activity == voicelink.ActivityConverse
}

// setTurn, finishTurn and cue run under c.mu. Only finishing a turn
// resets its recording. Pausing and resuming it just fence late audio.
func (c *Call) setTurn(open bool) {
	c.turn++
	c.sendAt = 0
	c.status.Turn = open
}

func (c *Call) finishTurn() {
	c.setTurn(false)
	c.peak, c.length, c.mic, c.spoke = audio.Silence, 0, nil, false
	c.speech.Reset()
}

func (c *Call) cue(sound []int16) {
	if c.device != nil && (c.status.Ready.Speaks || !c.ready && c.options.Start.Activity == voicelink.ActivityConverse) {
		c.device.Play(sound)
	}
}

// openTurn gives the person the turn after the reply left the speakers.
// turn is the turn that asked for it; a later change wins.
func (c *Call) openTurn(turn uint64) {
	for {
		c.mu.Lock()
		if c.stopped || c.device == nil || c.turn != turn || c.status.Turn || !c.manual() || !c.left.IsZero() {
			c.mu.Unlock()
			return
		}
		first, quiet := c.device.CaptureBoundary()
		if quiet {
			c.listenFrom = first
			c.setTurn(true)
			c.status.State = voicelink.StateListening
			c.cue(yourTurn)
			status := c.status
			c.mu.Unlock()
			c.update(status)
			return
		}
		c.mu.Unlock()
		select {
		case <-c.ctx.Done():
			return
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// Hush stops the speech now and drops what is queued.
func (c *Call) Hush() {
	c.mu.Lock()
	device := c.device
	if device == nil {
		c.mu.Unlock()
		return
	}
	if c.status.Ready.Engine == voicelink.EngineRelay {
		c.muted = true
	} else {
		c.stale = time.Now()
	}
	if c.status.State == voicelink.StateSpeaking {
		c.status.State = voicelink.StateListening
	}
	c.saidDone, c.replying = true, false
	status := c.status
	c.mu.Unlock()
	played := device.Stop()
	c.send(voicelink.Up{Cancel: true, Hush: true, PlayedMS: played.Milliseconds()})
	c.update(status)
}

// Levels are the levels of the microphone and the speech in dBFS. It never
// waits for a device that is opening.
func (c *Call) Levels() (microphone, speech float64) {
	device := c.meter.Load()
	if device == nil {
		return audio.Silence, audio.Silence
	}
	return device.Levels()
}

// Done closes after the microphone, speakers and stream have closed.
func (c *Call) Done() <-chan struct{} { return c.done }

// Cancel requests shutdown without doing device or network work on the caller.
func (c *Call) Cancel() { c.cancel() }

// Stop ends the call.
func (c *Call) Stop() { c.end(nil) }

func (c *Call) end(err error) {
	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()
		return
	}
	c.stopped = true
	device, link := c.device, c.link
	c.status.Ended, c.status.Err = true, err
	status := c.status
	c.mu.Unlock()
	c.cancel()
	if device != nil {
		_ = device.Close()
	}
	_ = link.Close()
	c.update(status)
	close(c.done)
}

func (c *Call) update(s Status) {
	if c.options.Update != nil {
		c.options.Update(s)
	}
}
