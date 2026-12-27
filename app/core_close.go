package app

import (
	"time"

	"crude/internal/logger"
)

// A core that closes joins everything it started. One part that never ends
// must not keep Crude from closing or a new window from opening, so the join
// has a limit. Chats, drafts and receipts are in their databases when they
// change, not at the end: a core that ends at the limit is recovered like one
// that the system ended. The limit is shorter than coreOwnerWait.
const (
	coreCloseSlow  = 10 * time.Second
	coreCloseLimit = time.Minute
	coreCloseDump  = 512 << 10
)

// closeLimit ends the process when its joined shutdown does not.
type closeLimit struct{ slow, end *time.Timer }

// start records after slow what the shutdown waits for, while it happens: a
// person can end the process at any time. After limit it calls exit.
func (c *closeLimit) start(lg *logger.ProcessLog, slow, limit time.Duration, exit func()) {
	c.slow = time.AfterFunc(slow, func() {
		lg.Warn("CORE", "stop_slow", "elapsed", slow.String(), "stacks", logger.StacksPath(lg.Path()))
		lg.Stacks(logger.GoroutineDump(coreCloseDump))
	})
	c.end = time.AfterFunc(limit, func() {
		lg.Error("CORE", "stop_forced", "elapsed", limit.String(), "stacks", logger.StacksPath(lg.Path()))
		exit()
	})
}

func (c *closeLimit) stop() {
	if c.slow != nil {
		c.slow.Stop()
		c.end.Stop()
	}
}
