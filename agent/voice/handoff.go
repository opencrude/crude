package voice

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"crude/agent/prompt"
	"crude/internal/audio"
	"crude/types/voicelink"
)

// callerAudio retains only near-end speech, not model playback or the time
// spent waiting for work. Only enabled for an audio-capable agent with consent.
// The capture goroutine owns Push; snapshot detaches the samples before I/O.
type callerAudio struct {
	mu       sync.Mutex
	segment  *audio.Segmenter
	samples  []int16
	tooLong  bool
	boundary int // completed speech before an overlapping phrase
}

func (a *callerAudio) save(s audio.Segment) {
	if s.Dropped || !s.Ended || a.tooLong {
		return
	}
	if len(a.samples)+len(s.Audio) > audio.SamplesIn(10*time.Minute, audio.LinkRate) {
		a.tooLong = true
		a.samples = nil
		a.boundary = 0
		return
	}
	a.samples = append(a.samples, s.Audio...)
}

func (a *callerAudio) push(samples []int16) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.segment == nil { // Explicit push-to-talk boundaries include even a very quiet first word.
		a.save(audio.Segment{Ended: true, Audio: samples})
		return
	}
	for frame := range slices.Chunk(samples, audio.FrameSamples) {
		a.save(a.segment.Push(frame))
	}
}

// Leave the open phrase for the following transcript and recording.
func (a *callerAudio) split() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.segment != nil && a.segment.Active() && len(a.samples) != 0 {
		a.boundary = len(a.samples)
	}
}

func (a *callerAudio) take() audio.Clip {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.boundary > 0 {
		end := a.boundary
		clip := audio.Clip{Samples: a.samples[:end:end], Rate: audio.LinkRate}
		a.samples, a.boundary = a.samples[end:], 0
		return clip
	}
	if a.segment != nil {
		a.save(a.segment.End())
	}
	clip := audio.Clip{Samples: a.samples, Rate: audio.LinkRate}
	a.samples, a.tooLong = nil, false
	return clip
}

// A provider may supply a return address before or after the final words.
// A result waiting for the microphone is not the reply already playing.
type spokenReply struct {
	turn, address                      string
	latest                             string // the last request, also after its answer
	result                             string // the last answer to it
	pending                            *voicelink.Up
	speaking, started, audible, report bool
	cut, ended                         bool      // interrupted; the service then ended that reply
	continued                          bool      // more caller words after a discrete reply ended
	unasked                            time.Time // last sign of a reply that nobody asked for or hears
	quiet                              int       // consecutive silent samples after the cut
	endMS                              int       // last output caption on the service clock
	clipped                            bool      // the final would put unheard words back in chat
	deadline                           <-chan time.Time
	interrupted                        string   // interrupted ID-less transcript awaiting its final
	interim                            []string // completed chat messages, not new requests
	passing                            string   // the one of them that new words make useless
	earlier                            bool     // the last of them is from before the person's last words
	playing                            reportProgress
	cutReport                          reportProgress // awaits the device's actual playback position
	recoverText                        string
	repeated                           string    // the last words that the service was asked to say again
	sounded                            bool      // an earlier reply on this call had sound
	midway                             bool      // the last words end in the middle of a sentence
	split                              time.Time // when a reply ended in the middle of a sentence
	splitReport                        bool
}

func (r *spokenReply) addReport(words string) {
	if words != "" && (len(r.interim) == 0 || r.interim[len(r.interim)-1] != words) {
		r.interim = append(r.interim, words)
	}
}

// spokeOn drops the remark that new words of the person make useless.
func (r *spokenReply) spokeOn() {
	if r.passing != "" {
		r.interim = slices.DeleteFunc(r.interim, func(words string) bool { return words == r.passing })
		r.passing = ""
	}
}

func (r *spokenReply) queue(m voicelink.Up) {
	// The run before can end first and answer the latest request, which then
	// still gets its own reply. Only a reply to an older request is stale.
	if m.CallID != "" && (r.latest != m.CallID || r.turn == "" && r.result == m.Output) {
		return
	}
	if r.pending == nil || m.CallID != "" {
		r.pending = &m
	}
}

func (r *spokenReply) waitingForFloor(d *dialogue) bool {
	if r.started || r.deadline != nil || r.pending == nil && len(r.interim) == 0 && r.recoverText == "" {
		return false
	}
	return !d.hasInput() || r.pending != nil && r.pending.CallID == "" && d.ready() || d.unended()
}

// floorWait returns how long the floor must still be free before a report.
// quiet is the time since the person's last sound or word.
func (r *spokenReply) floorWait(d *dialogue, quiet time.Duration) time.Duration {
	pause := reportPause
	if d.unended() {
		pause = onsetWindow
	}
	wait := pause - quiet
	if !r.unasked.IsZero() {
		// The end of that reply must not look like the end of the report.
		wait = max(wait, onsetWindow-time.Since(r.unasked))
	}
	if r.goesOn() {
		wait = max(wait, onsetWindow-time.Since(r.split))
	}
	return wait
}

// goesOn reports that the rest of the last sentence can still come. A live
// service can end its turn between two words and say the rest in a new one.
func (r *spokenReply) goesOn() bool {
	return !r.split.IsZero() && time.Since(r.split) < onsetWindow
}

// midSentence reports words that stop without the end of a sentence.
func midSentence(words string) bool {
	last, _ := utf8.DecodeLastRuneInString(strings.TrimSpace(words))
	return last == ',' || unicode.IsLetter(last) || unicode.IsNumber(last)
}

// A running task can answer several questions before the final report.
// A service with only function outputs receives those answers together.
func (r *spokenReply) next(onlyAnswers bool) *voicelink.Up {
	if rest := r.recoverText; rest != "" {
		if (len(r.interim) == 0 || r.interim[0] != rest) && (r.pending == nil || r.pending.Output != rest) {
			r.interim = append([]string{rest}, r.interim...)
		}
		r.recoverText = ""
	}
	if r.pending != nil {
		return r.pending
	}
	if len(r.interim) > 0 && !onlyAnswers {
		if r.passing != "" && slices.Contains(r.interim, r.passing) {
			return &voicelink.Up{Interim: r.passing} // first and alone, see speak
		}
		return &voicelink.Up{Interim: strings.Join(r.interim, "\n\n")}
	}
	return nil
}

func (r *spokenReply) speak(conv Conversation, m *voicelink.Up) error {
	r.pending = nil
	words := m.Text
	if words == "" {
		if m.Interim != "" {
			words = m.Interim
		} else {
			r.addReport(m.Output)
			words = strings.TrimSpace(strings.Join(r.interim, "\n\n"))
		}
		r.interim = slices.DeleteFunc(r.interim, func(said string) bool { return strings.Contains(words, said) })
		if words == "" {
			id := r.address
			r.turn, r.address = "", ""
			if id == "" {
				return nil
			}
			return conv.Settle(id, prompt.VoiceReported)
		}
		r.playing = reportProgress{text: words}
	}
	text := prompt.VoiceAgentReport(words, m.Interim != "" && r.earlier)
	r.speaking, r.started, r.audible = true, false, false
	// A report is in the chat already. A remark is not, so it gets there like an
	// answer of the live model.
	r.report = m.Text == "" && (m.Interim == "" || m.Interim != r.passing)
	r.deadline = time.After(liveStart)
	if m.CallID != "" {
		r.result = m.Output
		id := r.address
		r.turn, r.address = "", ""
		if id != "" {
			return conv.Answer(id, text)
		}
	}
	return conv.Tell(text)
}

func (r *spokenReply) stop() {
	r.speaking, r.started, r.audible, r.report = false, false, false, false
	r.deadline = nil
	r.playing = reportProgress{}
	r.midway, r.split = false, time.Time{}
}

// afterCut returns a final caption without the words from before an
// interruption, which are saved already. A service without item IDs sends them
// again, alone or with what it said next. It is false when nothing new is left.
func (r *spokenReply) afterCut(e Event) (Event, bool) {
	if e.Kind != EventSaid || !e.Final || !e.Replace || e.ItemID != "" {
		return e, true
	}
	if r.clipped {
		// The replacement can span both sides of the cut. Finish the deltas
		// we actually played, even when the new answer repeats the old words.
		r.clipped, r.interrupted = false, ""
		e.Text, e.Replace = "", false
		return e, r.started
	}
	if r.interrupted == "" {
		return e, true
	}
	rest, repeated := cutSpoken(e.Text, r.interrupted)
	r.interrupted = ""
	if !repeated {
		return e, true
	}
	e.Text = rest
	return e, r.started && rest != ""
}

// A new answer can precede the caller's final. In live calls adjacent
// fragments of one phrase were up to 600 ms apart on the service clock.
// A longer break or decoded silence can separate the next phrase. A
// network delay alone cannot.
func (r *spokenReply) newAnswer(e Event) bool {
	switch e.Kind {
	case EventSaid:
		if e.Final || e.Replace || strings.TrimSpace(e.Text) == "" {
			return false
		}
		if r.quiet >= audio.SamplesIn(joinSpeech, audio.LinkRate) {
			return true
		}
		if r.endMS > 0 && e.startMS > 0 && e.endMS > e.startMS {
			const phraseGapMS = 800
			return e.startMS-r.endMS > phraseGapMS
		}
		// Discrete replies have no continuous track between them. Once
		// another packet crosses the end marker it is not a clean boundary.
		return r.ended && r.continued && r.endMS == 0
	case EventAudio:
		r.ended = false
		if audio.Level(e.Audio) <= audio.AudibleLevel {
			r.quiet = min(r.quiet+len(e.Audio), audio.SamplesIn(joinSpeech, audio.LinkRate))
			return false
		}
		fresh := r.quiet >= audio.SamplesIn(joinSpeech, audio.LinkRate)
		r.quiet = 0
		return fresh
	}
	return false
}

func (r *spokenReply) play(e Event) bool {
	switch e.Kind {
	case EventSpeechStarted:
		r.stop()
	case EventHeard:
		if strings.TrimSpace(e.Text) == "" && (!e.Final || r.goesOn()) {
			return true
		}
		if e.Final {
			r.cut = false
		} else if r.cut && r.ended {
			r.continued = true
		}
		r.speaking = e.Final || !r.cut && r.pending == nil && e.Text != ""
	case EventSaid, EventAudio:
		if r.goesOn() && !e.Final {
			if e.Kind == EventAudio {
				return true // the sound can come before its caption, or end late
			}
			if worded(e.Text) {
				r.speaking, r.report, r.split = true, r.splitReport, time.Time{}
			}
		}
		if !r.speaking {
			if !r.cut && !e.Final && (worded(e.Text) || audio.Level(e.Audio) > audio.AudibleLevel) {
				r.unasked = time.Now()
			}
			return false
		}
		if e.Text != "" {
			r.started = true
			if strings.TrimSpace(e.Text) != "" {
				r.midway = midSentence(e.Text)
			}
		}
		if len(e.Audio) > 0 && audio.Level(e.Audio) > audio.AudibleLevel {
			r.started, r.audible, r.sounded, r.deadline = true, true, true, nil
		}
	case EventReplyDone:
		r.clipped, r.unasked = false, time.Time{}
		if !r.started {
			// Its last packet can still be on the way on another channel.
			r.ended, r.continued = r.cut, false
			return false
		}
		r.cut = false
		report, split := r.report, r.midway
		r.stop()
		if split {
			r.split, r.splitReport = time.Now(), report
		}
	}
	return true
}

// A final item is not necessarily a whole utterance. Allow short adjacent
// items to join. A new onset cancels the boundary; no timer promotes a delta.
const joinSpeech = 300 * time.Millisecond

// A sound can be the start of a correction, or just room noise. Pause
// immediately but keep a bounded piece of playback until the speech service
// confirms the interruption. Never let continuous noise extend the window.
type playbackHold struct {
	until          <-chan time.Time
	events         []Event
	samples, bytes int
	continued      time.Time // last caption that confirms the caller is still talking
	quiet          int
	half           bool // it answers half a sentence that a lost connection cut
}

// The longest observed delay from a local onset to the first live caption
// was about 1.9 seconds. Providers can send audio faster than real time.
const onsetWindow = 2 * time.Second

func (h *playbackHold) keep(e Event) bool {
	// Do not queue seconds of silence while waiting for the caller.
	if !h.continued.IsZero() && e.Kind == EventAudio {
		if audio.Level(e.Audio) > audio.AudibleLevel {
			h.quiet = 0
		} else {
			if h.quiet >= audio.SamplesIn(joinSpeech, audio.LinkRate) {
				return true
			}
			h.quiet += len(e.Audio)
		}
	}
	h.samples += len(e.Audio)
	h.bytes += len(e.Text)
	if h.samples > audio.SamplesIn(playAhead, audio.LinkRate) || h.bytes > maxDialogue || len(h.events) >= 512 {
		return false
	}
	h.events = append(h.events, e)
	return true
}

// runDialogue serializes transcript events, prompt receipts and agent replies.
// A single writer publishes in order without blocking audio. A new connection
// takes its history only after that writer has drained the previous one.
func runDialogue(ctx context.Context, conv Conversation, down Down, control <-chan voicelink.Up, activity <-chan struct{}, capture *callerAudio, options TranscriptionOptions) error {
	d := dialogue{pending: options.pending}
	var reply spokenReply
	var held playbackHold
	var opening earlyAnswer
	var grace, boundary, tail, repair, resume, caption <-chan time.Time
	var committed, due, rechecked, offline bool
	var early string // a request of the model from before the first speech
	var paused, lastOnset, lastWords, offeredAt time.Time
	var workers sync.WaitGroup
	defer workers.Wait()
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	saved := make(chan *voicelink.Call, 1)
	recorded := make(chan error, 1)
	reread := make(chan spokenAside, 1) // words that the service lost, now in the chat
	var newer atomic.Uint64             // captions of the person
	stopReread := func() {}
	persist := options.Record != nil
	finish := func() error {
		if d.offered == "conversation" {
			stopReread()
			d.settle("conversation", <-recorded == nil)
		}
		if reply.started {
			d.finishReply(&reply, true, persist)
		}
		reply.stop()
		return d.disconnect(ctx, options, capture)
	}
	defer func() {
		if !offline {
			if ctx.Err() != nil {
				d.hangUp() // the person left, not the service
			}
			_ = finish()
		}
	}()
	var output func(Event) error
	begin := func() error {
		events := opening.events
		opening = earlyAnswer{}
		for _, e := range events {
			if err := output(e); err != nil {
				return err
			}
		}
		return nil
	}
	output = func(e Event) error {
		if e.Kind == EventReplyDone && reply.started {
			// A bad network can lose all the sound of a reply, but not its words.
			// The person waits for an answer, so ask for it once more.
			if words := d.saying(&reply); reply.sounded && !reply.audible && words != "" && words != reply.repeated {
				reply.repeated, reply.recoverText = words, words
			}
			d.finishReply(&reply, false, persist)
			if d.ready() && d.address() != "" {
				due = true
				boundary = nil
			}
		}
		if reply.cut {
			quiet := options.speech.quietFor()
			if opening.spokenOver(quiet) {
				reply.skip(opening.events)
				opening = earlyAnswer{}
			}
			if reply.newAnswer(e) && d.hasInput() || opening.includes(e) {
				if quiet >= joinSpeech {
					reply.cut, reply.speaking = false, true
				} else if opening.keep(e, quiet) {
					return nil
				} else {
					reply.skip(opening.events)
					opening = earlyAnswer{}
				}
			}
		}
		if !reply.cut && len(opening.events) > 0 {
			if err := begin(); err != nil {
				return err
			}
		}
		if e.Kind == EventSaid && !e.Final {
			reply.endMS = max(reply.endMS, e.endMS)
			if reply.cut && !reply.speaking && e.ItemID == "" && strings.TrimSpace(e.Text) != "" {
				reply.clipped = true
			}
		}
		if e.Kind == EventReplyDone {
			resume = nil // the floor can be free earlier
		}
		e, ok := reply.afterCut(e)
		if !ok || !reply.play(e) {
			return nil
		}
		if e.Kind == EventAudio && !reply.speaking {
			return down(voicelink.Down{Audio: audio.Bytes(e.Audio)}) // no new reply until its words come
		}
		if reply.report {
			reply.playing.observe(e)
		}
		// The coding reply already has a canonical row. Its playback
		// must not become a second answer or another human prompt.
		if e.Kind == EventSaid && (!persist || !reply.report) {
			if persist {
				d.capture(capture)
			}
			if err := d.add(e); err != nil {
				return err
			}
			if n := len(d.turns) - 1; n >= 0 && e.Final && e.Replace && d.turns[n].Assistant && partOf(e.Text, d.turns[n].Text) {
				e.Text = d.turns[n].Text
			}
		}
		return relayEvent(e, down)
	}
	release := func() error {
		events := held.events
		held = playbackHold{}
		if err := down(voicelink.Down{State: voicelink.StateSpeaking}); err != nil {
			return err
		}
		for _, e := range events {
			if err := output(e); err != nil {
				return err
			}
		}
		return nil
	}
	interrupt := func() {
		cut := func() {
			reply.cut, reply.quiet, reply.continued, reply.ended = true, 0, false, false
			reply.skip(held.events)
		}
		if reply.started {
			d.finishReply(&reply, true, persist)
			cut()
			if reply.report {
				reply.cutReport = reply.playing
			}
		} else if reply.report {
			// No audio reached the shell, so it need not send a playback
			// position. Keep the report until the interruption is known.
			reply.recoverText = reply.playing.text
		} else if n := len(held.events); n > 0 && held.events[n-1].Kind != EventReplyDone {
			cut() // an answer to half a sentence, and its rest can still come
		}
		held = playbackHold{}
		reply.stop()
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-activity:
			if offline {
				continue
			}
			lastOnset = time.Now()
			if reply.started && held.until == nil {
				held.until = time.After(onsetWindow)
				if err := down(voicelink.Down{State: voicelink.StateHearing}); err != nil {
					return err
				}
			}
		case <-opening.until:
			quiet := options.speech.quietFor()
			switch {
			case reply.cut && opening.spokenOver(quiet):
				reply.skip(opening.events)
				opening = earlyAnswer{}
			case reply.cut && quiet < joinSpeech:
				opening.wait(quiet)
			default:
				reply.cut, reply.speaking = false, true
				if err := begin(); err != nil {
					return err
				}
			}
		case <-held.until:
			if held.half && options.pending.cutOff() {
				held.continued, held.until = time.Now(), time.After(micStill)
				continue
			}
			// Only recent caller words can extend the pause, never room noise.
			if since := time.Since(held.continued); since < onsetWindow {
				if wait := reportPause - min(since, options.speech.quietFor()); wait > 0 {
					held.until = time.After(wait)
					continue
				}
			}
			if err := release(); err != nil {
				return err
			}
		case m := <-control:
			if m.Hush {
				reply.skip(opening.events)
				opening = earlyAnswer{}
				if held.until != nil {
					interrupt()
				}
				reply.cutReport = reportProgress{}
				reply.interim, reply.recoverText = nil, ""
				if reply.pending != nil {
					reply.pending = &voicelink.Up{CallID: reply.pending.CallID} // closes the request
				}
			}
			switch {
			case m.Cancel:
				if reply.cutReport.text != "" {
					reply.recoverText = reply.cutReport.remaining(time.Duration(m.PlayedMS) * time.Millisecond)
					reply.cutReport = reportProgress{}
				} else {
					// A direct Hush is not evidence of room noise.
					reply.recoverText = ""
					if reply.report {
						held = playbackHold{}
						reply.stop()
					}
				}
			case m.Commit:
				if offline {
					continue
				}
				committed = true
				// Some services finish a manual caption before Send.
				if d.ready() {
					first, _ := d.span()
					if at := options.pending.acknowledge(); !at.IsZero() {
						d.turns[first].recovered = at
					}
				}
				grace = time.After(transcriptGrace)
				if d.ready() {
					boundary = time.After(joinSpeech)
				}
			case m.WordsLost:
				// The page could not keep the rest of a sentence. Its first half
				// is no request.
				if capture != nil {
					capture.take()
				}
				if held.half {
					held = playbackHold{} // nor has it an answer
				}
				if address := d.discard(); address == "" {
					if err := conv.Tell(prompt.VoiceWordsLost); err != nil {
						return err
					}
				} else if err := conv.Answer(address, prompt.VoiceRepeat); err != nil {
					return err
				}
				due, tail, grace, caption, boundary = false, nil, nil, nil, nil
			case m.Admitted != "":
				d.settle(m.Admitted, true)
			case m.Declined != "":
				if !d.decline(m.Declined) {
					continue
				}
				if reply.turn == m.Declined {
					if id := reply.address; id != "" && !offline {
						back := conv.Answer // a model that waits for the result of its call
						if hearsNotes(conv) {
							back = conv.Settle
						}
						if err := back(id, prompt.VoiceNoWork); err != nil {
							return err
						}
					}
					reply.turn, reply.address = "", ""
				}
				if !reply.started {
					if err := down(voicelink.Down{State: voicelink.StateListening}); err != nil {
						return err
					}
				}
			case m.Agent != "":
				if offline || !d.handOver(m.Agent) {
					continue
				}
				due, repair = true, nil
				if hearsNotes(conv) {
					if err := conv.Note(prompt.VoiceTakenOver); err != nil {
						return err
					}
				} else {
					reply.addReport(m.Interim)
					reply.passing = m.Interim
				}
			case m.Interim != "":
				reply.addReport(m.Interim)
				reply.earlier = m.Earlier
				if m.Passing {
					reply.passing = m.Interim
				}
			case m.CallID != "" || m.Output != "" || m.Text != "":
				d.settle(m.CallID, false)
				reply.queue(m)
				if reply.pending != nil && !reply.started && d.hasInput() && !d.ready() {
					reply.speaking = false
				}
			}
		case words := <-reread:
			if err := down(words.message()); err != nil {
				return err
			}
		case err := <-recorded:
			d.settle("conversation", err == nil)
			if err != nil {
				if report := down(voicelink.Down{Notice: "Crude could not save this exchange. Keep the call open or copy the words you need."}); report != nil {
					return report
				}
			}
		case <-repair:
			repair = nil
			if !d.ready() || d.address() != "" || reply.started {
				continue
			}
			_, end := d.span()
			if end < len(d.turns) && d.turns[end].Assistant && d.turns[end].settled {
				// The caller final trailed a completed answer, and no work
				// signal or continuation followed during the repair window.
				d.answer(false)
				break
			}
			if !rechecked {
				rechecked = true
				if err := conv.Tell(prompt.VoiceRecheck); err != nil {
					return err
				}
				repair = time.After(transcriptGrace)
			} else {
				if persist {
					d.capture(capture)
					first, end := d.span()
					for i := first; i < end; i++ {
						d.turns[i].settled = true
					}
					d.answered = true
				}
				if err := down(voicelink.Down{State: voicelink.StateListening, Notice: "No voice reply. Continue speaking or use push to talk."}); err != nil {
					return err
				}
			}
		case c := <-saved:
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if !offeredAt.IsZero() {
				c.Ago = time.Since(offeredAt)
				offeredAt = time.Time{}
			}
			if err := down(voicelink.Down{Call: c, State: voicelink.StateThinking}); err != nil {
				return err
			}
		case <-boundary:
			boundary = nil
			due = true
		case <-resume:
			resume = nil
		case <-reply.deadline:
			text := reply.playing.text
			reply.stop()
			if text != "" && text != reply.repeated {
				// The service did not take the report. Ask once more.
				reply.repeated, reply.recoverText = text, text
				break
			}
			if err := down(voicelink.Down{State: voicelink.StateListening, Notice: "Crude could not play the reply. Read it in chat."}); err != nil {
				return err
			}
		case <-caption:
			caption = nil
			if quiet := options.speech.quietFor(); !committed && quiet < captionPause {
				caption = time.After(captionPause - quiet)
				continue
			}
			if d.take() {
				grace = nil
				due = true
			}
		case <-tail:
			tail = nil
			due = true
			lastOnset = time.Time{}
		case <-grace:
			grace = nil
			if d.ready() || d.active() && !committed {
				continue
			}
			// Services without explicit speech boundaries can hold the
			// final caption until the end of a long utterance. This clock
			// protects unfinished words, never delays a completed request.
			if quiet := options.speech.quietFor(); !committed && d.hasInput() && quiet < transcriptGrace {
				grace = time.After(transcriptGrace - quiet)
				continue
			}
			address := d.address()
			lost := d.expire()
			if d.ready() {
				first, _ := d.span()
				d.turns[first].address = address
				due = true
				break
			}
			if capture != nil {
				capture.take()
			}
			m := voicelink.Down{State: voicelink.StateListening}
			if address != "" && address == early && !lost && !committed {
				// The model read the history of a new call as a request. The
				// person had not spoken yet, so nothing is missing.
				if err := conv.Settle(address, prompt.VoiceSuperseded); err != nil {
					return err
				}
				address = ""
			}
			if lost || committed || address != "" {
				m.Notice = "Crude missed part of your speech. Repeat the request."
			}
			if address != "" {
				if err := conv.Answer(address, prompt.VoiceRepeat); err != nil {
					return err
				}
			}
			d.waiting, committed, due, boundary = "", false, false, nil
			paused = time.Time{}
			if err := down(m); err != nil {
				return err
			}
		case e, ok := <-conv.Events():
			if !ok {
				return nil
			}
			if e.Kind == EventGap {
				options.pending.stoodStill(e.Gap)
				continue
			}
			if e.ItemID != "" && d.seen["item:"+e.ItemID] && (e.Kind == EventSpeechStarted || e.Kind == EventSpeechStopped || e.Kind == EventHeard || e.Kind == EventSaid) {
				continue
			}
			if e.Kind == EventAudio || e.Kind == EventSaid || e.Kind == EventReplyDone {
				// The connection of the device was lost in a sentence, and the
				// service answers the half that it has. Wait for the rest.
				if held.until == nil && reply.speaking && !reply.started && !reply.report && !reply.cut && audible(e) && options.pending.cutOff() {
					held.half, held.continued, held.until = true, time.Now(), time.After(micStill)
				}
				if held.until != nil {
					if held.keep(e) {
						continue
					}
					if err := release(); err != nil {
						return err
					}
				}
				if err := output(e); err != nil {
					return err
				}
				break
			}
			// Strip words already handed off before deciding who speaks.
			// If the service reworded that prefix, keep only the newer deltas.
			if e.Kind == EventHeard && e.ItemID == "" && e.Final && d.taken != "" {
				e.Text, _ = cutSpoken(e.Text, d.taken)
				d.taken = ""
			}
			// A caption without words opens no request: the answer of the agent
			// would wait for the end of it.
			if e.Kind == EventHeard && !e.Final && strings.TrimSpace(e.Text) == "" && !d.hasInput() {
				continue
			}
			// A direct answer can arrive before the person's question ends.
			// Until any of it plays, a continuation of that same question
			// is not a barge-in. Still pause for an actual new onset.
			unheard := held.until != nil && !reply.audible && !reply.report
			// A report can make the service end the words that it left open.
			ends := e.Final && reply.report && !reply.started
			continuation := e.Kind == EventHeard && (ends || reply.started && (held.until == nil || e.Final || unheard)) && slices.ContainsFunc(d.turns[d.cut:], func(t utterance) bool {
				return !t.Assistant && !t.final && t.id == e.ItemID
			})
			words := e.Kind == EventHeard && strings.TrimSpace(e.Text) != ""
			if words {
				newer.Add(1)
				options.pending.captioned()
				if !e.Final {
					lastWords = time.Now()
					reply.spokeOn()
				}
			}
			if continuation && unheard && words {
				held.continued = time.Now()
			}
			if e.Kind == EventSpeechStarted || words && !continuation {
				if e.Kind == EventHeard && reply.started {
					if err := down(voicelink.Down{Interrupted: true, State: voicelink.StateHearing}); err != nil {
						return err
					}
				}
				interrupt()
			}
			if !continuation && !reply.play(e) {
				continue
			}
			switch e.Kind {
			case EventLost:
				options.pending.pause()
				held, opening = playbackHold{}, earlyAnswer{}
				offline = true
				grace, boundary, tail, repair, resume, caption = nil, nil, nil, nil, nil, nil
				reply.cutReport, reply.recoverText = reportProgress{}, ""
				committed, due, rechecked = false, false, false
				paused, lastOnset = time.Time{}, time.Time{}
				err := finish()
				if e.Saved != nil {
					close(e.Saved)
				}
				if err != nil {
					return PlainError("Crude could not save the last words. Check the chat before you continue.")
				}
			case EventBack:
				offline = false
				reply.cut, reply.interrupted = false, ""
				reply.clipped, reply.endMS = false, 0
				reply.speaking = true
				waiting, lost := options.pending.resume()
				if waiting {
					options.speech.heard()
				}
				if waiting && options.PushToTalk {
					if err := down(voicelink.Down{State: voicelink.StateTranscribing}); err != nil {
						return err
					}
					continue
				}
				if lost {
					if err := conv.Tell(prompt.VoiceWordsLost); err != nil {
						return err
					}
				}
			case EventCall:
				if e.Name != prompt.VoiceDelegateTool {
					if err := conv.Answer(e.CallID, "Unknown voice tool."); err != nil {
						return err
					}
					continue
				}
				if e.CallID == "" || d.seen["call:"+e.CallID] {
					continue
				}
				if len(e.CallID) > 512 {
					return errDialogueFull
				}
				d.remember("call:" + e.CallID)
				if !d.hasInput() && reply.turn != "" && reply.address == "" {
					reply.address = e.CallID
					continue
				}
				if !d.bind(e.CallID) {
					if err := conv.Settle(e.CallID, prompt.VoiceSuperseded); err != nil {
						return err
					}
					continue
				}
				if d.waiting == e.CallID && options.speech.unused() {
					early = e.CallID
				}
				if d.hasInput() {
					reply.speaking = true
				}
				if boundary == nil && d.ready() {
					due = true
				}
				repair = nil
				if !options.PushToTalk || committed {
					grace = time.After(transcriptGrace)
					caption = time.After(captionPause)
				}
			case EventSpeechStopped:
				for i := d.cut; i < len(d.turns); i++ {
					if e.ItemID == "" || d.turns[i].id == e.ItemID {
						d.turns[i].active = false
					}
				}
				if !options.PushToTalk || committed {
					paused = time.Now()
					grace = time.After(transcriptGrace)
				}
			case EventSpeechStarted, EventHeard:
				// A service may signal before a delayed transcript, but an
				// explicit *new* onset cannot be its source.
				// Neither can speech that the microphone heard only after it.
				if d.waiting != "" && (e.Kind == EventSpeechStarted || d.waiting == early && !options.speech.unused()) {
					if err := conv.Settle(d.waiting, prompt.VoiceSuperseded); err != nil {
						return err
					}
					d.waiting = ""
				}
				if err := d.add(e); err != nil {
					return err
				}
				if persist && e.Final && len(d.turns) > d.cut && d.turns[len(d.turns)-1].Assistant {
					d.capture(capture)
				}
				boundary, due = nil, false
				if caption != nil {
					caption = time.After(captionPause)
				}
				repair, rechecked = nil, false
				tail = nil
				if e.Kind == EventHeard && e.Text != "" {
					// A genuine new utterance owns the floor. Never repeat a
					// report over an instruction to stop or a correction.
					reply.cutReport, reply.recoverText = reportProgress{}, ""
				}
				if e.Kind == EventSpeechStarted {
					paused, grace = time.Time{}, nil
					if reply.cutReport.text != "" || reply.recoverText != "" {
						lastOnset = time.Now()
					}
				}
				if options.PushToTalk && !committed {
					break
				}
				if d.ready() {
					grace = nil
					remaining := joinSpeech
					// Recognition and the join pause run concurrently. When
					// there is no provider stop, count only the measured
					// quiet since speech in this group, not a prior turn.
					if !paused.IsZero() {
						remaining -= time.Since(paused)
					} else if !lastOnset.IsZero() && options.speech.quietFor() >= joinSpeech {
						remaining = 0
					}
					if remaining <= 0 {
						due = true
					} else {
						boundary = time.After(remaining)
					}
				} else if e.Kind == EventHeard {
					grace = time.After(transcriptGrace)
				}
			}
			if e.Kind != EventCall {
				if err := relayEvent(e, down); err != nil {
					return err
				}
			}
		}
		if offline {
			continue
		}
		// Tell the shell when the reply begins: a stop must not wait for its end.
		aside := d.answering()
		if persist && d.offered == "" {
			if lines, clip := d.exchange(); d.offered == "conversation" {
				// Words that the service sends after these are the next turn.
				// Bind a reread to the end of the recorded turn, not to the
				// later completion of transcription or the chat write.
				ended := time.Now()
				for i := d.cut - 1; i >= d.skip; i-- {
					if t := d.turns[i]; !t.Assistant && worded(t.Text) {
						if !t.recovered.IsZero() {
							ended = t.recovered
						}
						break
					}
				}
				seen, goesOn := newer.Load(), d.hasInput()
				reading, stop := context.WithCancel(ctx)
				stopReread = stop
				workers.Go(func() {
					defer stop()
					var words string
					if !goesOn {
						if full, all := options.reread(reading, lines, clip); newer.Load() == seen {
							lines, words = full, all
						}
					}
					err := options.record(ctx, lines, clip)
					if err == nil && words != "" {
						select {
						case reread <- spokenAside{words: words, at: ended}:
						default:
						}
					}
					recorded <- err
				})
				aside = cmp.Or(aside, d.asides(d.skip, d.cut))
			}
		}
		if aside.words != "" {
			if err := down(aside.message()); err != nil {
				return err
			}
		}
		if resume == nil && reply.waitingForFloor(&d) {
			if wait := reply.floorWait(&d, min(options.speech.quietFor(), time.Since(lastOnset), time.Since(lastWords))); wait > 0 {
				resume = time.After(wait)
			} else if m := reply.next(answersOnly(conv)); m != nil {
				if err := reply.speak(conv, m); err != nil {
					return err
				}
			}
		}
		if !due || options.PushToTalk && !committed || d.offered != "" || !d.ready() || tail != nil {
			continue
		}
		if options.pending.cutOff() {
			tail = time.After(micStill) // these words can be half a sentence
			continue
		}
		if time.Since(lastOnset) < joinSpeech {
			due = false
			paused = time.Time{}
			tail = time.After(onsetWindow - joinSpeech)
			continue
		}
		address := d.address()
		if address == "" && !committed {
			due = false
			if repair == nil && !rechecked {
				repair = time.After(transcriptGrace)
			}
			continue
		}
		repair = nil
		first, end := d.span()
		d.capture(capture)
		clip := d.clip(first, end)
		for _, t := range d.turns[first:end] {
			if !t.recovered.IsZero() && (offeredAt.IsZero() || t.recovered.Before(offeredAt)) {
				offeredAt = t.recovered
			}
		}
		c := d.reserve()
		if reply.address != "" {
			if err := conv.Settle(reply.address, prompt.VoiceSuperseded); err != nil {
				return err
			}
		}
		if p := reply.pending; p != nil && p.Text == "" && p.Output != "" {
			// They spoke again before they heard this result. Say it later.
			reply.addReport(p.Output)
			reply.earlier = true
		}
		reply.pending = nil
		if address == ownRequest {
			address = "" // the result is a message, or answers a later call of the model
		}
		reply.turn, reply.address, reply.latest = c.CallID, address, c.CallID
		committed, due, grace = false, false, nil
		paused, lastOnset = time.Time{}, time.Time{}
		if capture == nil {
			saved <- c
			continue
		}
		workers.Go(func() {
			if len(clip.Samples) > 0 && options.Keep != nil {
				c.Voice = options.Keep(ctx, clip)
			}
			select {
			case saved <- c:
			case <-ctx.Done():
			}
		})
	}
}
