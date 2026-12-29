package core

import (
	"context"
	"errors"
	"sync"
	"time"

	"crude/core/coreprotocol"
	"crude/core/corewire"
	"crude/internal/callstream"
	"crude/types/voicelink"
)

// A device shell has a live microphone even while its carrier is gone. Keep
// the service and its unconfirmed speech on their original session. Never
// look up a conversation by agent, device or account alone.
type browserTalk struct {
	ctx           context.Context
	cancel        context.CancelFunc
	id, workspace string
	up            chan voicelink.Up
	down          *callstream.Window[voicelink.Down]
	ready         chan struct{}
	greeting      voicelink.Down
	private       bool // immutable after ready closes
	finished      bool // protected by mu
	mu            sync.Mutex
	idle          *time.Timer
}

// resetGrace is the time for the end of a carrier to follow the reset of a
// stream, or for the hangup.
const resetGrace = time.Second

func (c *Connection) startBrowserTalk(open coreprotocol.Open, start voicelink.Start) *browserTalk {
	owner, release := c.claimTopic(c.ctx, open.WorkspaceID+"/browser-talk")
	ctx, cancel := context.WithCancel(owner)
	t := &browserTalk{ctx: ctx, cancel: cancel, id: open.ID, workspace: open.WorkspaceID,
		up: make(chan voicelink.Up, voiceUpBacklog), down: callstream.New[voicelink.Down](), ready: make(chan struct{})}
	c.mu.Lock()
	if ctx.Err() != nil || c.attached[open.WorkspaceID] == nil {
		c.mu.Unlock()
		cancel()
		release()
		return nil
	}
	if prior := c.talk; prior != nil {
		prior.cancel()
	}
	c.talk = t
	c.mu.Unlock()
	go func() {
		defer release()
		defer func() {
			t.cancel()
			t.mu.Lock()
			if t.idle != nil {
				t.idle.Stop()
			}
			t.mu.Unlock()
			c.mu.Lock()
			if c.talk == t {
				c.talk = nil
			}
			c.mu.Unlock()
		}()
		err := c.runVoice(ctx, t, t.workspace, start, t.up, func(m voicelink.Down) error {
			if m.Ready != nil {
				t.greeting = m
				close(t.ready)
				return nil
			}
			t.mu.Lock()
			defer t.mu.Unlock()
			return callstream.QueueReply(t.down, m, t.idle != nil)
		})
		if ctx.Err() != nil {
			return
		}
		t.mu.Lock()
		t.finished = true
		t.mu.Unlock()
		if err == nil {
			err = errors.New("the call ended. Start Talk again")
		}
		fault := voiceFault(err)
		if t.greeting.Ready == nil {
			t.greeting = fault
			close(t.ready)
		} else if t.down.Queue(fault, fault.Msgsize(), 0) != nil {
			return
		}
		// Permit the final reason to cross the current stream before resetting it.
		select {
		case <-ctx.Done():
		case <-time.After(voiceFarewell):
		}
	}()
	return t
}

func (t *browserTalk) attach() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.idle != nil {
		if t.finished {
			return false
		}
		if !t.idle.Stop() {
			return false
		}
		t.idle = nil
	}
	return t.ctx.Err() == nil
}

func (t *browserTalk) waitForReturn() {
	t.mu.Lock()
	defer t.mu.Unlock()
	// Only a microphone that has actually opened can return. Private chats
	// end with their carrier, including during a slow provider handshake.
	select {
	case <-t.ready:
		if t.private || t.finished {
			t.cancel()
			return
		}
	default:
		t.cancel()
		return
	}
	if t.ctx.Err() == nil {
		t.idle = time.AfterFunc(callstream.Limit, t.cancel)
		callstream.DiscardQuiet(t.down)
	}
}

// A return is never a start. claimTopic joins the previous reader and
// writer before another carrier advances either acknowledgment.
func (c *Connection) serveBrowserTalk(ctx context.Context, carrier corewire.Conn, s corewire.Stream, reader *corewire.Reader, open coreprotocol.Open, start voicelink.Start) {
	c.carrierMu.Lock()
	current := c.carrier == carrier
	c.carrierMu.Unlock()
	if !current || ctx.Err() != nil {
		return
	}
	var t *browserTalk
	if open.Key != callstream.Start {
		c.mu.Lock()
		t = c.talk
		if t != nil && (t.id != open.ID || t.workspace != open.WorkspaceID || c.attached[t.workspace] == nil) {
			t = nil
		}
		c.mu.Unlock()
		if open.Key == callstream.End {
			if t != nil {
				t.cancel()
			}
			_ = s.CloseWrite()
			return
		}
		if t == nil {
			return
		}
	}
	ctx, release := c.claimTopic(ctx, open.WorkspaceID+"/talk-wire/"+open.ID, func() { _ = s.Close() })
	defer release()
	if ctx.Err() != nil {
		return
	}
	if open.Key == callstream.Start {
		t = c.startBrowserTalk(open, start)
	}
	if t == nil || !t.attach() {
		return
	}
	stop := context.AfterFunc(t.ctx, func() { _ = s.Close() })
	defer stop()
	claim := ctx
	ctx, cancel := context.WithCancel(ctx)
	written := make(chan struct{})
	go func() {
		defer close(written)
		select {
		case <-ctx.Done():
			return
		case <-t.ready:
		}
		hello := t.greeting
		hello.Delivery.Through = t.down.Accepted()
		if err := send(s, &hello); err != nil {
			_ = s.Close()
			return
		}
		if hello.Fault != "" {
			_ = s.CloseWrite()
			return
		}
		err := t.down.Write(ctx, open.Since, func(m voicelink.Down, h voicelink.Delivery) error { m.Delivery = h; return send(s, &m) })
		if err != nil && ctx.Err() == nil {
			_ = s.Close()
		}
	}()
	err := t.read(ctx, reader)
	// The page can return before this side knows that the old carrier is dead.
	lost := claim.Err() != nil
	cancel()
	_ = s.Close()
	<-written
	select {
	case <-carrier.Done():
		lost = lost || errors.Is(err, corewire.ErrClosed) || errors.Is(err, corewire.ErrTimeout) || errors.Is(err, context.Canceled)
	default:
		// A carrier that closes in order can reset its streams first. A hangup
		// resets the stream too, and says so on its own stream.
		// The writer sees the reset first at times and closes the stream here.
		if !lost && (errors.Is(err, corewire.ErrReset) || errors.Is(err, corewire.ErrClosed)) {
			select {
			case <-carrier.Done():
				lost = true
			case <-t.ctx.Done():
			case <-time.After(resetGrace):
			}
		}
	}
	if lost {
		t.waitForReturn()
	} else {
		t.cancel()
	}
}

func (t *browserTalk) read(ctx context.Context, reader *corewire.Reader) error {
	for {
		body, err := reader.Next()
		if err != nil {
			return err
		}
		var m voicelink.Up
		if err := coreprotocol.Decode(body, &m); err != nil {
			return callstream.ErrOrder
		}
		_, err = t.down.Receive(m.Delivery, func(delay time.Duration) error {
			if m.Age < 0 || m.Age > callstream.Limit {
				return callstream.ErrOrder
			}
			if len(m.Audio) > 0 && delay > 100*time.Millisecond {
				m.Age = min(callstream.Limit, m.Age+delay)
			}
			select {
			case t.up <- m:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			case <-t.ctx.Done():
				return t.ctx.Err()
			}
		})
		if err != nil {
			return err
		}
	}
}
