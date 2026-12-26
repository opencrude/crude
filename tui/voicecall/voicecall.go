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
	// agent or the composer: a transcribed turn (dictation and relay
	// conversations) or the request a live speech model hands over.
	Spoke func(text, callID string)
	// Update receives every change of Status. Both callbacks run off the
	// caller's goroutine and must not block.
	Update func(Status)
}

// Status is what the person sees of a call.
type Status struct {
	Activity string
	Ready    voicelink.Ready
	State    string
	// Heard is the person's words of the current turn; Said the speech
	// model's words of its current reply.
	Heard  string
	Said   string
	Notice string
	// Ended reports the end of the call, with Err when it failed.
	Ended bool
	Err   error
}

// Call is a running voice activity.
type Call struct {
	options Options
	link    voicelink.Link
	cancel  context.CancelFunc
	ctx     context.Context
	done    chan struct{}

	mu     sync.Mutex
	status Status
	device *audiodevice.Duplex
	mic    []int16

	muted   bool // the person interrupted this reply: drop the rest of it
	stopped bool
	// heardDone and saidDone mark a finished turn: its words stay shown
	// until the next turn starts.
	heardDone, saidDone bool
}

// Start opens the stream and, once the core says what runs the activity,
// the sound devices.
func Start(ctx context.Context, host Host, options Options) (*Call, error) {
	ctx, cancel := context.WithCancel(ctx)
	link, err := host.OpenVoice(ctx, options.Start)
	if err != nil {
		cancel()
		return nil, err
	}
	c := &Call{ctx: ctx, done: make(chan struct{}), options: options, link: link, cancel: cancel, status: Status{Activity: options.Start.Activity}}
	context.AfterFunc(ctx, c.Stop)
	go c.receive()
	return c, nil
}

// receive handles the core's messages until the stream ends.
func (c *Call) receive() {
	for {
		m, err := c.link.Recv()
		if err != nil {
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
		if m.Spoken && c.options.Start.Activity == voicelink.ActivitySpeak {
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
		if err := c.openDevices(*m.Ready); err != nil {
			c.mu.Unlock()
			return err
		}
	}
	device := c.device
	if len(m.Audio) > 0 && device != nil && !c.muted {
		device.Play(audio.Samples(m.Audio))
	}
	var cancel *voicelink.Up
	if m.Interrupted && device != nil {
		pending := device.Pending()
		played := device.Stop()
		if c.status.Ready.Engine == voicelink.EngineRealtime && (played > 0 || pending > 0) {
			cancel = &voicelink.Up{Cancel: true, PlayedMS: played.Milliseconds()}
		}
		if c.status.Ready.Engine == voicelink.EngineRelay {
			c.muted = true
		}
	}
	if m.State != "" {
		c.status.State = m.State
	}
	if m.Notice != "" {
		c.status.Notice = m.Notice
	}
	var spoke, callID string
	if m.Heard != nil {
		c.status.Heard, c.heardDone = merge(c.status.Heard, c.heardDone, *m.Heard)
		// A transcribed turn goes to the agent or the composer; a live
		// speech model hands requests over with Call instead.
		if m.Heard.Final && c.status.Ready.Engine != voicelink.EngineRealtime {
			spoke = strings.TrimSpace(c.status.Heard)
			c.muted = false
		}
	}
	if m.Said != nil {
		c.status.Said, c.saidDone = merge(c.status.Said, c.saidDone, *m.Said)
	}
	if m.Call != nil {
		callID = m.Call.CallID
		spoke = m.Call.Request
	}
	status := c.status
	c.mu.Unlock()
	if cancel != nil {
		if err := c.link.Send(*cancel); err != nil {
			return err
		}
	}
	if spoke != "" && c.options.Spoke != nil {
		c.options.Spoke(spoke, callID)
	}
	// Do not wake the shell for each PCM frame.
	if previous != status {
		c.update(status)
	}
	return nil
}

// merge applies a transcript piece to what came before. A piece after a
// final one starts a new turn.
func merge(before string, done bool, t voicelink.Text) (string, bool) {
	if t.Replace || done {
		before = ""
	}
	if t.Final && t.Text == "" {
		return before, true
	}
	return before + t.Text, t.Final
}

// openDevices opens what the activity needs. A conversation whose replies
// are not spoken still listens.
func (c *Call) openDevices(ready voicelink.Ready) error {
	if c.device != nil {
		return nil
	}
	mode := audiodevice.Both
	switch {
	case c.options.Start.Activity == voicelink.ActivitySpeak:
		mode = audiodevice.Playback
	case c.options.Start.Activity == voicelink.ActivityTranscribe, !ready.Speaks:
		mode = audiodevice.Capture
	}
	open := c.options.Devices
	var err error
	if open != nil {
		c.device, err = audiodevice.New(open, mode, c.capture)
	} else {
		c.device, err = audiodevice.Open(mode, c.capture)
	}
	if err != nil {
		return err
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
func (c *Call) capture(samples []int16) {
	c.mu.Lock()
	if c.stopped || c.ctx.Err() != nil {
		c.mu.Unlock()
		return
	}
	c.mic = append(c.mic, samples...)
	var frames [][]int16
	for len(c.mic) >= audio.FrameSamples {
		frames = append(frames, c.mic[:audio.FrameSamples:audio.FrameSamples])
		c.mic = c.mic[audio.FrameSamples:]
	}
	if len(c.mic) == 0 {
		c.mic = nil
	}
	c.mu.Unlock()
	for _, frame := range frames {
		if err := c.link.Send(voicelink.Up{Audio: audio.Bytes(frame)}); err != nil {
			c.end(err)
			return
		}
	}
}

func (c *Call) send(message voicelink.Up) {
	if c.ctx.Err() != nil {
		return
	}
	if err := c.link.Send(message); err != nil {
		c.end(err)
	}
}

// Speak adds text to read aloud (speak), or the agent's reply as it
// streams (a relay conversation).
func (c *Call) Speak(text string) {
	c.mu.Lock()
	muted := c.muted
	c.mu.Unlock()
	if text != "" && !muted {
		c.send(voicelink.Up{Text: text})
	}
}

// Replied ends the agent's reply. A live speech model gets the whole reply
// as the answer to its request; a relay conversation speaks what is left.
func (c *Call) Replied(callID, reply string) {
	if callID != "" {
		c.send(voicelink.Up{CallID: callID, Output: reply})
		return
	}
	c.mu.Lock()
	muted := c.muted
	c.mu.Unlock()
	if !muted {
		c.send(voicelink.Up{Flush: true})
	}
}

// Progress tells a live speech model what the agent is doing while it works.
func (c *Call) Progress(status string) {
	if status != "" {
		c.send(voicelink.Up{Tell: status})
	}
}

// EndTurn ends the person's turn now: the push-to-talk key, or the end of a
// dictation. For speak it ends the text.
func (c *Call) EndTurn() {
	if c.options.Start.Activity == voicelink.ActivitySpeak {
		c.send(voicelink.Up{Flush: true})
		return
	}
	c.mu.Lock()
	rest := c.mic
	c.mic = nil
	c.mu.Unlock()
	if len(rest) > 0 {
		c.send(voicelink.Up{Audio: audio.Bytes(rest)})
	}
	c.send(voicelink.Up{Commit: true, Flush: c.options.Start.Activity == voicelink.ActivityTranscribe})
}

// Hush stops the speech now and drops what is queued.
func (c *Call) Hush() {
	c.mu.Lock()
	if c.status.Ready.Engine == voicelink.EngineRelay {
		c.muted = true
	}
	device := c.device
	c.mu.Unlock()
	if device == nil {
		return
	}
	played := device.Stop()
	c.send(voicelink.Up{Cancel: true, PlayedMS: played.Milliseconds()})
}

// Level is the microphone level in dBFS, for a level meter.
func (c *Call) Level() float64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.device == nil {
		return -96
	}
	return c.device.Level()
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
	device := c.device
	c.status.Ended, c.status.Err = true, err
	status := c.status
	c.mu.Unlock()
	c.cancel()
	if device != nil {
		_ = device.Close()
	}
	_ = c.link.Close()
	c.update(status)
	close(c.done)
}

func (c *Call) update(s Status) {
	if c.options.Update != nil {
		c.options.Update(s)
	}
}
