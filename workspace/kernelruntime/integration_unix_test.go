//go:build !windows

package kernelruntime

import (
	"context"
	"errors"
	"strings"
	"syscall"
	"testing"
)

func processAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// A kernel that stops answering heartbeats is marked dead and ended.
func TestPythonKernelHeartbeatFailure(t *testing.T) {
	s := integrationService(t, "python3")
	s.hbInterval = 150 * 1e6
	s.hbMaxMisses = 3
	info := startKernel(t, s, "python3")
	c := newCollector(t, s, info.ID)
	p := s.testProcess(info.ID)
	if err := syscall.Kill(p.pid, syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	dead := c.until(func(e Event) bool { return e.MsgType == MsgKernelState && e.State == KernelDead })
	if !strings.Contains(string(dead.Content), "heartbeat") {
		t.Fatalf("dead event %s", dead.Content)
	}
	<-p.exited
	if processAlive(p.pid) {
		t.Fatal("the stopped kernel was not ended")
	}
	if _, err := s.Restart(context.Background(), info.ID); err != nil {
		t.Fatal(err)
	}
	if state, _ := c.run("1"); state != RunDone {
		t.Fatalf("after restart %s", state)
	}
}
