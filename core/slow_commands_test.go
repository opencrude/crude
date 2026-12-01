package core

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"crude/core/coreprotocol"
)

type slowCommandLog struct {
	mu    sync.Mutex
	lines []string
	dumps []string
}

func (l *slowCommandLog) add(level, tag, msg string, pairs ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, strings.TrimSpace(level+" "+tag+" "+msg+" "+fmt.Sprintln(pairs...)))
}
func (l *slowCommandLog) Debug(tag, msg string, pairs ...any) {}
func (l *slowCommandLog) Info(tag, msg string, pairs ...any)  { l.add("INFO", tag, msg, pairs...) }
func (l *slowCommandLog) Warn(tag, msg string, pairs ...any)  { l.add("WARN", tag, msg, pairs...) }
func (l *slowCommandLog) Error(tag, msg string, pairs ...any) { l.add("ERROR", tag, msg, pairs...) }
func (l *slowCommandLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.dumps = append(l.dumps, string(p))
	return len(p), nil
}
func (l *slowCommandLog) snapshot() ([]string, []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.lines...), append([]string(nil), l.dumps...)
}

// A command that hangs, like the settings save that stayed at "Saving…",
// leaves its name and every goroutine in core.log while it still hangs. No
// tester has to send a signal or attach a debugger. Fast commands write
// nothing, and dumps are rate limited.
func TestSlowCommandLeavesItsCauseInTheCoreLog(t *testing.T) {
	log := &slowCommandLog{}
	r := &Runtime{}
	r.SetLogger(log)
	r.watch.after = 20 * time.Millisecond
	r.watchCommand(coreprotocol.Request{Method: "status.snapshot"}, time.Now())(coreprotocol.Response{})

	stuck := make(chan struct{})
	go func() { holdSettingsLockForTest(stuck) }()
	defer close(stuck)
	finish := r.watchCommand(coreprotocol.Request{Method: coreprotocol.ApplicationPreferencesSave, WorkspaceID: "ws-1"}, time.Now())
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, dumps := log.snapshot(); len(dumps) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("a slow command left no goroutine dump")
		}
		time.Sleep(5 * time.Millisecond)
	}
	finish(coreprotocol.Response{Error: &coreprotocol.Fault{Code: "cancelled", Message: "Nothing was changed"}})
	second := r.watchCommand(coreprotocol.Request{Method: coreprotocol.AccountChange}, time.Now())
	time.Sleep(60 * time.Millisecond)
	second(coreprotocol.Response{})

	lines, dumps := log.snapshot()
	text := strings.Join(lines, "\n")
	for _, want := range []string{
		"WARN CORE slow_command method " + coreprotocol.ApplicationPreferencesSave + " workspace ws-1",
		"WARN CORE slow_command_goroutines method " + coreprotocol.ApplicationPreferencesSave,
		"WARN CORE slow_command_finished method " + coreprotocol.ApplicationPreferencesSave,
		"fault cancelled message Nothing was changed",
		"WARN CORE slow_command method " + coreprotocol.AccountChange,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("core log is missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "status.snapshot") {
		t.Fatal("a fast command was logged")
	}
	if len(dumps) != 1 || !strings.Contains(dumps[0], "holdSettingsLockForTest") {
		t.Fatalf("want one dump that names the stuck goroutine, got %d", len(dumps))
	}
}

//go:noinline
func holdSettingsLockForTest(release <-chan struct{}) { <-release }
