package core

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"crude/core/coreprotocol"
	"crude/core/internal/rpccall"
	"crude/types/control"
	"crude/workspace"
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
func (l *slowCommandLog) Stacks(p []byte) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.dumps = append(l.dumps, string(p))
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
		"WARN REQUEST slow method " + coreprotocol.ApplicationPreferencesSave + " workspace ws-1",
		"stacks_saved true",
		"WARN REQUEST slow_finished method " + coreprotocol.ApplicationPreferencesSave,
		"fault cancelled message Nothing was changed",
		"WARN REQUEST slow method " + coreprotocol.AccountChange,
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

// A tester could not start a session in one workspace, and nothing in the logs
// that he sent said why: a request that the core refuses quickly left no line.
// The reason can be a fault, or a field of a response that looks successful.
func TestRefusedRequestLeavesItsReasonInTheCoreLog(t *testing.T) {
	log := &slowCommandLog{}
	r := &Runtime{}
	r.SetLogger(log)
	request := coreprotocol.Request{ID: "r1", Method: coreprotocol.NewSession, WorkspaceID: strings.Repeat("ab", 32)}
	request.Owner.ClientID = "window-1"
	answer := func(response coreprotocol.Response) { r.watchCommand(request, time.Now())(response) }

	answer(rpccall.Fault(request, "session_busy", "Another session is opening."))
	answer(coreprotocol.Response{Value: workspace.NewSessionResult{Error: "database is locked"}})
	answer(coreprotocol.Response{Value: &control.Result{Fault: &control.Fault{Code: control.Denied, Message: "a restore is running"}}})
	answer(coreprotocol.Response{Value: workspace.NewSessionResult{SessionID: "s1"}})
	answer(coreprotocol.Response{Value: (*control.Result)(nil)})
	answer(coreprotocol.Response{})
	answer(rpccall.Fault(request, "cancelled", "context canceled"))

	lines, _ := log.snapshot()
	if len(lines) != 3 {
		t.Fatalf("want one line for each refusal, got %d:\n%s", len(lines), strings.Join(lines, "\n"))
	}
	for i, want := range []string{"fault session_busy message Another session is opening.", "fault failed message database is locked",
		"fault " + string(control.Denied) + " message a restore is running"} {
		if !strings.Contains(lines[i], want) || !strings.Contains(lines[i], "WARN REQUEST refused method "+coreprotocol.NewSession+" workspace abababababababab client window-1") {
			t.Errorf("line %d does not say %q: %s", i, want, lines[i])
		}
	}
}

// A watch waits until something changes. It was reported as a slow command with
// a dump of every goroutine, all day.
func TestWaitingForAChangeIsNotSlow(t *testing.T) {
	log := &slowCommandLog{}
	r := &Runtime{}
	r.SetLogger(log)
	r.watch.after = time.Millisecond
	finish := r.watchCommand(coreprotocol.Request{Method: coreprotocol.RemoteAccessWatch}, time.Now())
	time.Sleep(20 * time.Millisecond)
	finish(coreprotocol.Response{})
	if lines, dumps := log.snapshot(); len(lines)+len(dumps) != 0 {
		t.Fatalf("an idle watch left %d lines and %d dumps: %v", len(lines), len(dumps), lines)
	}
}
