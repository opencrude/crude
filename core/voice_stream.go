package core

import (
	"context"
	"errors"

	"crude/core/coreprotocol"
	"crude/core/corewire"
	"crude/types/voicelink"
	"crude/workspace"
)

// voiceUpBacklog bounds the device messages waiting for a voice activity:
// about two seconds of 20 ms microphone frames.
const voiceUpBacklog = 100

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
		_ = down(voicelink.Down{Fault: err.Error()})
		_ = s.CloseWrite()
	}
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
	ready := activity.Ready
	if down(voicelink.Down{Ready: &ready}) != nil {
		return
	}
	up := make(chan voicelink.Up, voiceUpBacklog)
	go func() {
		defer close(up)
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
	if err := activity.Run(ctx, up, down); err != nil && ctx.Err() == nil {
		fail(err)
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
