package core

import (
	"reflect"
	"sync"
	"time"

	"crude/core/coreprotocol"
	"crude/internal/logger"
	"crude/types/control"
	"crude/workspace"
)

// The request log answers "why did nothing happen?". It records every request
// that the core refused, with the reason, and every request that took long,
// with the goroutines that were running. A request that succeeds quickly
// leaves nothing. Dumps are rate limited and bounded.
const (
	slowCommandAfter     = 15 * time.Second
	slowRemoteAfter      = 5 * time.Minute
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

// slowAfter returns when a request of method is late. Zero is never: a watch
// waits for the next change, and a long wait is its normal state.
func (w *commandWatch) slowAfter(method string) time.Duration {
	switch {
	case method == coreprotocol.RemoteAccessWatch:
		return 0
	case w.after > 0:
		return w.after
	case coreprotocol.RemoteBound(method):
		return slowRemoteAfter
	}
	return slowCommandAfter
}

// SetLogger installs the core's process log. Runtime-level evidence, such as
// refused and slow requests, is written there.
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

// watchCommand starts the watch of one admitted request. The returned function
// records its outcome.
func (r *Runtime) watchCommand(request coreprotocol.Request, admitted time.Time) func(coreprotocol.Response) {
	slow := func() bool { return false }
	if after := r.watch.slowAfter(request.Method); after > 0 {
		reported := make(chan struct{})
		timer := time.AfterFunc(after, func() { defer close(reported); r.reportSlowCommand(request, after) })
		slow = func() bool {
			if timer.Stop() {
				return false
			}
			<-reported
			return true
		}
	}
	return func(response coreprotocol.Response) {
		late := slow()
		code, message := refusal(response)
		// A caller that gave up knows why its own request stopped.
		refused := code != "" && code != "cancelled" && code != "detached"
		if !late && !refused {
			return
		}
		log := r.logger()
		if log == nil {
			return
		}
		pairs := []any{"method", request.Method, "workspace", shortID(request.WorkspaceID), "client", shortID(request.Owner.ClientID),
			"elapsed", time.Since(admitted).Round(time.Millisecond)}
		if code != "" {
			pairs = append(pairs, "fault", code, "message", message)
		}
		if late {
			log.Warn("REQUEST", "slow_finished", pairs...)
		} else {
			log.Warn("REQUEST", "refused", pairs...)
		}
	}
}

func shortID(id string) string { return id[:min(len(id), 16)] }

// refusal returns why a request did not do its work. Some results carry the
// reason inside a successful response, in a field that is named Error or
// Fault; a request that failed this way is as silent as any other.
func refusal(response coreprotocol.Response) (code, message string) {
	if response.Error != nil {
		return response.Error.Code, response.Error.Message
	}
	value := reflect.ValueOf(response.Value)
	for value.Kind() == reflect.Pointer && !value.IsNil() {
		value = value.Elem()
	}
	if value.Kind() != reflect.Struct {
		return "", ""
	}
	fields := refusalFields(value.Type())
	if fields.fault != nil {
		if fault, ok := reflect.TypeAssert[*control.Fault](value.FieldByIndex(fields.fault)); ok && fault != nil {
			return string(fault.Code), fault.Message
		}
	}
	if fields.text != nil {
		if text := value.FieldByIndex(fields.text).String(); text != "" {
			return "failed", text
		}
	}
	return "", ""
}

type refusalIndex struct{ text, fault []int }

var refusalIndexes sync.Map // reflect.Type -> refusalIndex

func refusalFields(t reflect.Type) refusalIndex {
	if known, ok := refusalIndexes.Load(t); ok {
		return known.(refusalIndex)
	}
	var index refusalIndex
	// Only fields of the result itself: an embedded pointer can be nil.
	if field, ok := t.FieldByName("Error"); ok && len(field.Index) == 1 && field.Type.Kind() == reflect.String {
		index.text = field.Index
	}
	if field, ok := t.FieldByName("Fault"); ok && len(field.Index) == 1 && field.Type == reflect.TypeFor[*control.Fault]() {
		index.fault = field.Index
	}
	refusalIndexes.Store(t, index)
	return index
}

func (r *Runtime) reportSlowCommand(request coreprotocol.Request, after time.Duration) {
	log := r.logger()
	if log == nil {
		return
	}
	log.Warn("REQUEST", "slow", "method", request.Method, "workspace", shortID(request.WorkspaceID), "client", shortID(request.Owner.ClientID),
		"elapsed", after, "stacks_saved", r.saveStacks())
}

// saveStacks writes what every goroutine does to the stacks file, at most once
// in slowCommandDumpEvery. It reports whether it did.
func (r *Runtime) saveStacks() bool {
	r.watch.mu.Lock()
	writer, ok := r.watch.log.(interface{ Stacks([]byte) })
	due := ok && time.Since(r.watch.lastDump) >= slowCommandDumpEvery
	if due {
		r.watch.lastDump = time.Now()
	}
	r.watch.mu.Unlock()
	if due {
		writer.Stacks(logger.GoroutineDump(slowCommandDumpLimit))
	}
	return due
}
