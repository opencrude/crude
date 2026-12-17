package core

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"crude/core/coreprotocol"
	"crude/workspace"
)

type fixtureUpdateService struct {
	mu               sync.Mutex
	status           coreprotocol.UpdateStatus
	checks, installs int
}

func TestUpdateRestartExplainsDisconnectedWindowBeforeClosingOthers(t *testing.T) {
	r, _ := updateTestRuntime(t)
	c, err := r.Connect("disconnected")
	if err != nil {
		t.Fatal(err)
	}
	c.localHost = true
	c.graceDeadline = time.Now().Add(45 * time.Second)
	if why := r.updateRestartBlocker(t.Context()); !strings.Contains(why, "reconnect") || !strings.Contains(why, "less than a minute") {
		t.Fatalf("restart would close other windows without explaining the remaining wait: %q", why)
	}
	c.Close()
	if why := r.updateRestartBlocker(t.Context()); why != "" {
		t.Fatal("a closed window is still blocking the restart:", why)
	}
}

func (s *fixtureUpdateService) Status() coreprotocol.UpdateStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}
func (s *fixtureUpdateService) Check() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.checks++
	return uint64(s.checks)
}
func (s *fixtureUpdateService) Install() { s.mu.Lock(); s.installs++; s.mu.Unlock() }
func updateTestRuntime(t *testing.T) (*Runtime, *fixtureUpdateService) {
	t.Helper()
	r, err := New(func(string) (*workspace.Workspace, error) { t.Error("unexpected workspace open"); return nil, nil }, filepath.Join(t.TempDir(), "receipts.db"))
	if err != nil {
		t.Fatal(err)
	}
	s := &fixtureUpdateService{status: coreprotocol.UpdateStatus{State: coreprotocol.UpdateReady, Latest: "v9.9.9", Program: "/installed/crude"}}
	r.SetUpdateService(s)
	t.Cleanup(func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	})
	return r, s
}
func awaitUpdateState(t *testing.T, r *Runtime, phase string) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for {
		if s := r.updateStatus(); s != nil && s.Restart == phase {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("restart never reached %q: %+v", phase, r.updateStatus())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestUpdateRestartWaitsForWindowsAndJoinsOnClose(t *testing.T) {
	r, _ := updateTestRuntime(t)
	stopped := make(chan struct{})
	r.SetLifetimePolicy(false, time.Minute, func() { close(stopped) })
	c, err := r.Connect("local-window")
	if err != nil {
		t.Fatal(err)
	}
	c.localHost = true
	r.requestUpdateRestart()
	awaitUpdateState(t, r, coreprotocol.UpdateRestartNow)
	select {
	case <-stopped:
		t.Fatal("restart stopped a still-attached window")
	default:
	}
	c.Close()
	select {
	case <-stopped:
	case <-time.After(8 * time.Second):
		t.Fatal("restart did not stop after its windows detached")
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	// Closing joins the supervisor and fences future restart admission.
	r.requestUpdateRestart()
	r.update.mu.Lock()
	closed := r.update.closed
	r.update.mu.Unlock()
	if !closed {
		t.Fatal("restart admission remained open")
	}
}

func TestUpdateRestartCanBeWithdrawnWhileItWaits(t *testing.T) {
	r, _ := updateTestRuntime(t)
	stopped := make(chan struct{}, 1)
	r.SetLifetimePolicy(false, time.Minute, func() { stopped <- struct{}{} })
	r.requestUpdateRestart()
	r.cancelUpdateRestart()
	r.update.wg.Wait()
	if s := r.updateStatus(); s.Restart != "" || s.RestartID != "" {
		t.Fatalf("restart still scheduled: %+v", s)
	}
	select {
	case <-stopped:
		t.Fatal("a withdrawn restart stopped the core")
	default:
	}
}

func TestUpdaterDoesNotIdleOutDuringAnInstallation(t *testing.T) {
	r, s := updateTestRuntime(t)
	for _, state := range []string{coreprotocol.UpdateDownloading, coreprotocol.UpdateInstalling} {
		s.mu.Lock()
		s.status.State = state
		s.mu.Unlock()
		if idle, err := r.Idle(context.Background(), 0); idle || err != nil {
			t.Fatalf("%s counted as idle: %v %v", state, idle, err)
		}
	}
	s.mu.Lock()
	s.status.State = coreprotocol.UpdateReady
	s.mu.Unlock()
	if idle, err := r.Idle(context.Background(), 0); !idle || err != nil {
		t.Fatalf("ready update unnecessarily kept the core alive: %v %v", idle, err)
	}
}

func TestRemoteWindowCannotInstallOrRestartCrude(t *testing.T) {
	r, s := updateTestRuntime(t)
	c, err := r.Connect("remote-window")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	for _, method := range []string{coreprotocol.UpdateInstallMethod, coreprotocol.UpdateRestartMethod, coreprotocol.UpdateRestartCancelMethod} {
		result := c.Call(t.Context(), coreprotocol.Request{ID: "remote:" + method, Owner: c.Owner, Method: method, Payload: mustTestPayload(coreprotocol.Empty{})})
		if result.Error == nil || result.Error.Code != "forbidden" {
			t.Fatalf("remote %s = %+v", method, result.Error)
		}
	}
	if s.installs != 0 {
		t.Fatal("remote window installed an update")
	}
}
