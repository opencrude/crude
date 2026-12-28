package core

import (
	"cmp"
	"context"
	"errors"
	"sync"
	"time"

	"crude/agent/voice"
	"crude/core/coreprotocol"
	"crude/core/corewire"
	"crude/types/usertext"
	"crude/types/voicelink"
	"crude/workspace"
)

// voiceUpBacklog bounds the device messages waiting for a voice activity:
// about two seconds of 20 ms microphone frames.
const voiceUpBacklog = 100

var errVoiceMoved = errors.New("the conversation moved to another window")

// voiceFloor lets one spoken conversation run at a time. A person has one
// voice and one pair of ears, in whichever window or on whichever device they
// talk now, so a new conversation takes the floor from the one before.
type voiceFloor struct {
	mu   sync.Mutex
	stop context.CancelCauseFunc
	turn uint64
}

func (f *voiceFloor) take(ctx context.Context) (context.Context, func()) {
	ctx, stop := context.WithCancelCause(ctx)
	f.mu.Lock()
	previous := f.stop
	f.turn++
	turn := f.turn
	f.stop = stop
	f.mu.Unlock()
	if previous != nil {
		previous(errVoiceMoved)
	}
	return ctx, func() {
		stop(nil)
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.turn == turn {
			f.stop = nil
		}
	}
}

// voiceFarewell bounds the wait for a device that read the last message.
const voiceFarewell = 5 * time.Second

func (c *Connection) serveLive(ctx context.Context, s corewire.Stream, reader *corewire.Reader, open coreprotocol.Open, rest []byte) {
	if open.Topic != coreprotocol.TopicVoice || !validID(open.ID) {
		return
	}
	var start voicelink.Start
	if coreprotocol.Decode(rest, &start) != nil {
		return
	}
	c.serveVoice(ctx, s, reader, open, start)
}

// serveVoice holds one voice activity. A new stream with the same ID
// replaces the old one. The activity's plan is resolved on the workspace
// actor; its services connect and run off it.
func (c *Connection) serveVoice(ctx context.Context, s corewire.Stream, reader *corewire.Reader, open coreprotocol.Open, start voicelink.Start) {
	ctx, release := c.claimTopic(ctx, open.WorkspaceID+"/voice/"+open.ID, func() { _ = s.Close() })
	defer release()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = s.Close() })
	defer stop()
	down := func(m voicelink.Down) error { return send(s, &m) }
	fail := func(err error) {
		_ = down(voicelink.Down{Fault: cmp.Or(usertext.Reason(err), err.Error())})
		_ = s.CloseWrite()
	}
	// Observe a departing shell even during a slow provider handshake.
	up := make(chan voicelink.Up, voiceUpBacklog)
	go func() {
		defer close(up)
		defer cancel()
		for {
			body, err := reader.Next()
			if err != nil {
				return // the device left (EOF) or the carrier failed
			}
			var m voicelink.Up
			if coreprotocol.Decode(body, &m) != nil {
				cancel()
				return
			}
			select {
			case up <- m:
			case <-ctx.Done():
				return
			}
		}
	}()
	// The end of this handler resets the stream, and a reset can overtake the
	// last message: the saved file, or the reason of a failure. Let the device
	// read it and leave first.
	defer func() {
		late := time.NewTimer(voiceFarewell)
		defer late.Stop()
		for {
			select {
			case _, open := <-up:
				if !open {
					return
				}
			case <-ctx.Done():
				return
			case <-late.C:
				return
			}
		}
	}()
	c.mu.Lock()
	a := c.attached[open.WorkspaceID]
	c.mu.Unlock()
	if a == nil {
		fail(errors.New("the project is not open"))
		return
	}
	plan, err := a.planVoice(ctx, start)
	if err != nil {
		fail(err)
		return
	}
	activity, err := plan.Open(ctx)
	if err != nil {
		fail(err)
		return
	}
	defer activity.Close()
	ready := activity.Ready
	if ctx.Err() != nil || down(voicelink.Down{Ready: &ready}) != nil {
		cancel()
		return
	}
	running := ctx
	if start.Activity == voicelink.ActivityConverse {
		var leave func()
		running, leave = c.runtime.voiceFloor.take(ctx)
		defer leave()
	}
	err = activity.Run(running, up, down)
	if ctx.Err() == nil && context.Cause(running) == errVoiceMoved {
		fail(errVoiceMoved)
		return
	}
	if err != nil && ctx.Err() == nil {
		fail(errors.New(voice.PublicError(err)))
		return
	}
	_ = s.CloseWrite()
}

// planVoice resolves a voice plan on the actor goroutine, which owns the
// workspace's settings, accounts and agents.
func (a *actor) planVoice(ctx context.Context, start voicelink.Start) (workspace.VoicePlan, error) {
	type result struct {
		plan workspace.VoicePlan
		err  error
	}
	ready := make(chan result, 1)
	command := actorCommand{inspect: func() {
		plan, err := a.ws.PlanVoice(start)
		ready <- result{plan, err}
	}}
	select {
	case a.commands <- command:
	case <-ctx.Done():
		return workspace.VoicePlan{}, ctx.Err()
	case <-a.done:
		return workspace.VoicePlan{}, errors.New("the project closed")
	}
	select {
	case r := <-ready:
		return r.plan, r.err
	case <-ctx.Done():
		return workspace.VoicePlan{}, ctx.Err()
	case <-a.done:
		return workspace.VoicePlan{}, errors.New("the project closed")
	}
}
