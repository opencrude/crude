package voicecall

import (
	"time"

	"crude/internal/audio"
	"crude/types/voicelink"
)

// A goodbye ends the call at once, but not in the middle of the word that the
// voice says back.
const (
	farewellStart = 900 * time.Millisecond // the voice begins to answer in this time
	farewellPause = 450 * time.Millisecond // a longer silence is the end of its answer
	farewellMost  = 3 * time.Second
)

// Leave closes the microphone now and ends the call after the goodbye of the
// voice. answered means that the voice has begun it already.
func (c *Call) Leave(answered bool) {
	c.mu.Lock()
	if c.stopped || !c.left.IsZero() {
		c.mu.Unlock()
		return
	}
	c.left = time.Now()
	c.finishTurn()
	c.status.State = voicelink.StateLeaving
	status := c.status
	c.mu.Unlock()
	c.update(status)
	go c.leave(answered)
}

func (c *Call) leave(answered bool) {
	tick := time.NewTicker(audio.FrameDuration)
	defer tick.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-tick.C:
		}
		c.mu.Lock()
		left, loud := c.left, c.loud
		c.mu.Unlock()
		since := time.Since(left)
		begun := answered || loud.After(left)
		if since >= farewellMost || begun && time.Since(loud) >= farewellPause || !begun && since >= farewellStart {
			c.end(nil)
			return
		}
	}
}
