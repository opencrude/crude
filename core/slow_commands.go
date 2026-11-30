package core

import (
	"sync"
	"time"

	"crude/core/coreprotocol"
	"crude/internal/logger"
	"crude/workspace"
)

// A command that has not finished after slowCommandAfter is logged with the
// goroutines that were running, so a hang leaves its cause in core.log. No
// user signal or debugger is needed. Dumps are rate limited and bounded.
const (
	slowCommandAfter     = 15 * time.Second
	slowCommandDumpEvery = 10 * time.Minute
	slowCommandDumpLimit = 512 << 10
)

type commandWatch struct {
	mu       sync.Mutex
	log      workspace.Logger
	lastDump time.Time
	// after replaces slowCommandAfter in tests.
	after time.Duration
}

func (w *commandWatch) slowAfter() time.Duration {
	if w.after > 0 {
		return w.after
	}
	return slowCommandAfter
}

// SetLogger installs the core's process log. Runtime-level evidence, such as
// slow commands, is written there.
func (r *Runtime) SetLogger(log workspace.Logger) {
	r.watch.mu.Lock()
	r.watch.log = log
	r.watch.mu.Unlock()
}

func (r *Runtime) logger() workspace.Logger {
	r.watch.mu.Lock()
	defer r.watch.mu.Unlock()
	return r.watch.log
}

// watchCommand starts the slow-command timer for one admitted command. The
// returned function records the outcome; it logs only a slow command.
func (r *Runtime) watchCommand(request coreprotocol.Request, admitted time.Time) func(coreprotocol.Response) {
	reported := make(chan struct{})
	timer := time.AfterFunc(r.watch.slowAfter(), func() { defer close(reported); r.reportSlowCommand(request) })
	return func(response coreprotocol.Response) {
		if timer.Stop() {
			return
		}
		<-reported
		log := r.logger()
		if log == nil {
			return
		}
		pairs := []any{"method", request.Method, "workspace", request.WorkspaceID, "elapsed", time.Since(admitted).Round(time.Millisecond)}
		if response.Error != nil {
			pairs = append(pairs, "fault", response.Error.Code, "message", response.Error.Message)
		}
		log.Warn("CORE", "slow_command_finished", pairs...)
	}
}

func (r *Runtime) reportSlowCommand(request coreprotocol.Request) {
	log := r.logger()
	if log == nil {
		return
	}
	log.Warn("CORE", "slow_command", "method", request.Method, "workspace", request.WorkspaceID, "elapsed", r.watch.slowAfter())
	r.watch.mu.Lock()
	due := time.Since(r.watch.lastDump) >= slowCommandDumpEvery
	if due {
		r.watch.lastDump = time.Now()
	}
	r.watch.mu.Unlock()
	if !due {
		return
	}
	text := logger.GoroutineDump(slowCommandDumpLimit)
	log.Warn("CORE", "slow_command_goroutines", "method", request.Method, "bytes", len(text))
	if writer, ok := log.(interface{ Write([]byte) (int, error) }); ok {
		_, _ = writer.Write(text)
	}
}
