package voice

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"crude/agent/prompt"
	"crude/internal/audio"
	"crude/types/voicelink"
)

// A delegation is a request for the floor, not a quotation of the caller.
// Transcripts run independently of both speakers and the tool channel. Keep
// their order of onset, even if the speakers finish in the opposite order.
type utterance struct {
	voicelink.Line
	id    string
	final bool
}

type dialogue struct {
	turns []utterance
	bytes int
	// Only one snapshot may be awaiting a prompt receipt. Speech keeps flowing.
	offered string
	cut     int
	pending string
	seen    map[string]bool
}

const (
	// Stay inside the steering journal's 64 KiB body and 1 MiB context bounds.
	maxDialogue = 60 << 10
	// A live call may ask before its final transcript (or never send a final).
	// Wait only on an unfinished item; the microphone and speaker never wait.
	transcriptGrace = 1500 * time.Millisecond
)

func (d *dialogue) add(e Event) error {
	assistant := e.Kind == EventSaid
	if len(e.ItemID) > 512 || len(d.seen) > 16384 {
		return errDialogueFull
	}
	if e.ItemID != "" && d.seen["item:"+e.ItemID] {
		return nil
	}
	i := slices.IndexFunc(d.turns, func(t utterance) bool { return !t.final && t.Assistant == assistant && t.id == e.ItemID })
	if i < 0 {
		if e.Text == "" && e.Kind != EventSpeechStarted && e.ItemID == "" {
			return nil
		}
		if len(d.turns) >= 2048 {
			return errDialogueFull
		}
		i = len(d.turns)
		d.turns = append(d.turns, utterance{Assistant: assistant, id: e.ItemID})
	}
	t := &d.turns[i]
	d.bytes -= len(t.Text)
	switch {
	case e.Kind == EventSpeechStarted:
	case e.Final && e.Text == "": // a final marker alone does not erase the deltas
	case e.Replace:
		// With no item IDs, a late final can cover only a prefix of the
		// already received text. Retain the continuation, not a shorter echo.
		if !e.Final || e.ItemID != "" || !strings.HasPrefix(strings.TrimSpace(t.Text), strings.TrimSpace(e.Text)) {
			t.Text = e.Text
		}
	default:
		t.Text += e.Text
	}
	t.final = e.Final
	if t.final && e.ItemID != "" {
		d.remember("item:" + e.ItemID)
	}
	d.bytes += len(t.Text)
	if d.bytes > maxDialogue {
		return errDialogueFull
	}
	return nil
}

const errDialogueFull = PlainError("This voice conversation is too long. Start a new call or type your request.")

func (d *dialogue) remember(key string) {
	if d.seen == nil {
		d.seen = make(map[string]bool)
	}
	d.seen[key] = true
}

// ready needs one completed user turn and no earlier user turn still in flight.
func (d *dialogue) ready() bool {
	found := false
	for _, t := range d.turns[d.cut:] {
		if !t.Assistant {
			if !t.final {
				return false
			}
			found = strings.TrimSpace(t.Text) != ""
		}
	}
	return found
}

// reserve exposes only the person's words as a prompt. Keep earlier exchanges
// separately attributed. Anything arriving after the request stays for next time.
func (d *dialogue) reserve() *voicelink.Call {
	last := -1
	for i, t := range d.turns {
		if !t.Assistant && strings.TrimSpace(t.Text) != "" {
			last = i
		}
	}
	first := last
	for first > 0 && !d.turns[first-1].Assistant {
		first--
	}
	c := &voicelink.Call{CallID: d.pending}
	for _, t := range d.turns[:first] {
		if strings.TrimSpace(t.Text) != "" {
			c.History = append(c.History, t.Line)
		}
	}
	var text []string
	for _, t := range d.turns[first : last+1] {
		if line := strings.TrimSpace(t.Text); line != "" {
			text = append(text, line)
		}
	}
	c.Request = strings.Join(text, "\n")
	d.cut, d.offered, d.pending = last+1, d.pending, ""
	return c
}

func (d *dialogue) settle(id string, accepted bool) {
	if id == "" || d.offered != id {
		return
	}
	if accepted {
		for _, t := range d.turns[:d.cut] {
			d.bytes -= len(t.Text)
		}
		d.turns = slices.Delete(d.turns, 0, d.cut)
	}
	d.offered, d.cut = "", 0
}

// callerAudio retains only near-end speech, not model playback or the time
// spent waiting for work. Only enabled for an audio-capable agent with consent.
// The capture goroutine owns Push; snapshot detaches the samples before I/O.
type callerAudio struct {
	mu      sync.Mutex
	segment *audio.Segmenter
	samples []int16
	tooLong bool
}

func (a *callerAudio) save(s audio.Segment) {
	if s.Dropped || !s.Ended || a.tooLong {
		return
	}
	if len(a.samples)+len(s.Audio) > audio.SamplesIn(10*time.Minute, audio.LinkRate) {
		a.tooLong = true
		a.samples = nil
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
	for frame := range slices.Chunk(samples, audio.FrameSamples) {
		a.save(a.segment.Push(frame))
	}
}

func (a *callerAudio) take() audio.Clip {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.save(a.segment.End())
	clip := audio.Clip{Samples: a.samples, Rate: audio.LinkRate}
	a.samples, a.tooLong = nil, false
	return clip
}

// runDelegations serializes model events and receipts. Only saving a detached
// recording runs on a worker; no audio or transcript waits on the filesystem.
func runDelegations(ctx context.Context, conv Conversation, down Down, receipts <-chan voicelink.Up, capture *callerAudio, keep func(context.Context, audio.Clip) string) error {
	var d dialogue
	var grace <-chan time.Time
	var saving sync.WaitGroup
	defer saving.Wait()
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	saved := make(chan *voicelink.Call, 1)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case m := <-receipts:
			if m.Admitted != "" {
				d.settle(m.Admitted, true)
			} else {
				d.settle(m.CallID, false)
			}
		case c := <-saved:
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err := down(voicelink.Down{Call: c, State: voicelink.StateThinking}); err != nil {
				return err
			}
		case <-grace:
			grace = nil
		case e, ok := <-conv.Events():
			if !ok {
				return nil
			}
			switch e.Kind {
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
				if len(d.seen) > 16384 || len(e.CallID) > 512 {
					return errDialogueFull
				}
				d.remember("call:" + e.CallID)
				if d.pending != "" {
					if err := conv.Answer(d.pending, prompt.VoiceSuperseded); err != nil {
						return err
					}
				}
				d.pending = e.CallID
				grace = time.After(transcriptGrace)
			case EventSpeechStarted, EventHeard, EventSaid:
				if err := d.add(e); err != nil {
					return err
				}
				if e.Kind != EventSaid && d.pending != "" {
					grace = time.After(transcriptGrace)
				}
			}
			if e.Kind != EventCall {
				if err := relayEvent(e, down); err != nil {
					return err
				}
			}
		}
		if d.pending == "" || d.offered != "" {
			continue
		}
		// A timeout is not a final. An incomplete item must not become an
		// instruction or hold every later hand-off open indefinitely.
		if !d.ready() {
			if grace != nil {
				continue
			}
			id := d.pending
			d.pending = ""
			d.turns = slices.DeleteFunc(d.turns, func(t utterance) bool {
				if !t.Assistant && (!t.final || strings.TrimSpace(t.Text) == "") {
					d.bytes -= len(t.Text)
					if t.id != "" {
						d.remember("item:" + t.id)
					}
					return true
				}
				return false
			})
			if capture != nil {
				capture.take()
			}
			if err := conv.Answer(id, prompt.VoiceRepeat); err != nil {
				return err
			}
			if err := down(voicelink.Down{Notice: "Crude did not get a complete transcript. Repeat the request or use push to talk."}); err != nil {
				return err
			}
			continue
		}
		grace = nil
		c := d.reserve()
		if capture == nil {
			saved <- c
			continue
		}
		clip := capture.take()
		saving.Go(func() {
			if len(clip.Samples) > 0 {
				c.Voice = keep(ctx, clip)
			}
			select {
			case saved <- c:
			case <-ctx.Done():
			}
		})
	}
}
