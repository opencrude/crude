package voicecall

import (
	"context"
	"errors"
	"time"

	"crude/internal/audiodevice"
	"crude/types/voicelink"
)

// A device shell survives a carrier change. It may return to its original call
// on that same client session, never on a replacement shell or account.
type browserLink interface {
	voicelink.Link
	CarrierLost() bool
	Stalled() bool
	Reopen(context.Context) (voicelink.Link, error)
}

func (c *Call) dropped(link voicelink.Link) (browserLink, bool) {
	l, ok := link.(browserLink)
	if !ok || !l.CarrierLost() {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return l, c.ctx.Err() == nil && c.page != nil && c.ready && !c.stopped
}

// Even a silent socket can accept seconds of audio before its carrier
// expires. Observe receipts, not an extra ping. The transport still owns
// recovery; a stalled carrier can also start delivering again in place.
func (c *Call) watchDelivery(page audiodevice.Conversation) {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	stalled := false
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-ticker.C:
		}
		c.mu.Lock()
		link, ok := c.link.(browserLink)
		stopped := c.stopped
		c.mu.Unlock()
		if !ok || stopped {
			return
		}
		if link.CarrierLost() {
			stalled = false
			continue
		}
		if waiting := link.Stalled(); waiting != stalled {
			stalled = waiting
			page.SetConnected(!waiting)
		}
	}
}

// Only the receiver replaces the carrier. Keep the existing captions,
// speaker queue and push-to-talk boundaries: this is not a provider restart.
func (c *Call) rejoin(lost browserLink) error {
	c.mu.Lock()
	if c.stopped || c.ctx.Err() != nil {
		c.mu.Unlock()
		return context.Canceled
	}
	page, status := c.page, c.status
	c.mu.Unlock()
	status.State = voicelink.StateReconnecting
	c.update(status)
	page.SetConnected(false)
	ctx, cancel := context.WithTimeout(c.ctx, 2*time.Minute)
	defer cancel()
	next, err := lost.Reopen(ctx)
	if err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { _ = next.Close() })
	ready, err := next.Recv()
	if !stop() || ctx.Err() != nil || err != nil || ready.Ready == nil {
		_ = next.Close()
		if ready.Fault != "" {
			return err
		}
		return errors.New("the call ended. Start Talk again")
	}
	c.mu.Lock()
	if c.stopped || c.ctx.Err() != nil {
		c.mu.Unlock()
		_ = next.Close()
		return context.Canceled
	}
	c.link = next
	status = c.status
	c.mu.Unlock()
	c.update(status)
	page.SetConnected(true)
	return nil
}

// A return comes from the same open microphone in both kinds of shell.
func (c *Call) returned(lost bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopped || c.ctx.Err() != nil {
		return
	}
	// A waiting answer already announces the return. Never append a
	// delayed turn cue to the end of it.
	if _, quiet := c.device.CaptureBoundary(); quiet {
		c.cue(yourTurn)
	}
	if lost {
		c.post(voicelink.Up{WordsLost: true})
	}
}
