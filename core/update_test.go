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
	if why, _ := r.updateRestartBlockers(t.Context(), false); !strings.Contains(why, "reconnect") || !strings.Contains(why, "less than a minute") {
		t.Fatalf("restart would close other windows without explaining the remaining wait: %q", why)
	}
	c.Close()
	if why, _ := r.updateRestartBlockers(t.Context(), false); why != "" {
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
	r.requestUpdateRestart(false)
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
	r.requestUpdateRestart(false)
	r.update.mu.Lock()
	closed := r.update.closed
	r.update.mu.Unlock()
	if !closed {
		t.Fatal("restart admission remained open")
	}
}

func TestUpdateRestartCanBeWithdrawnWhileItWaits(t *testing.T) {
	r, service := updateTestRuntime(t)
	stopped := make(chan struct{}, 1)
	r.SetLifetimePolicy(false, time.Minute, func() { stopped <- struct{}{} })
	// With no blocker the supervisor can legitimately start closing windows
	// before Cancel runs. Keep a real check pending through withdrawal.
	service.mu.Lock()
	service.status.Checking = true
	service.mu.Unlock()
	r.requestUpdateRestart(false)
	if s := r.updateStatus(); s.Restart != coreprotocol.UpdateRestartWaiting || s.RestartID == "" {
		t.Fatalf("no pending restart to withdraw: %+v", s)
	}
	r.cancelUpdateRestart()
	r.update.wg.Wait()
	service.mu.Lock()
	service.status.Checking = false
	service.mu.Unlock()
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

type fixtureOutsideServer struct{ serving bool }

func (s *fixtureOutsideServer) Serving() bool { return s.serving }
func (s *fixtureOutsideServer) Release() bool { return false }

// Programs outside Crude reach a server of this core with no window open.
func TestCoreStaysWhileItServesOutsidePrograms(t *testing.T) {
	r, s := updateTestRuntime(t)
	s.mu.Lock()
	s.status.State = coreprotocol.UpdateReady
	s.mu.Unlock()
	server := &fixtureOutsideServer{serving: true}
	r.SetOutsideServer(server)
	if idle, err := r.Idle(context.Background(), 0); idle || err != nil {
		t.Fatalf("a serving core counted as idle: %v %v", idle, err)
	}
	server.serving = false
	if idle, err := r.Idle(context.Background(), 0); !idle || err != nil {
		t.Fatalf("the core stayed after its server stopped: %v %v", idle, err)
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

func TestUpdateRestartListsWhatItWaitsFor(t *testing.T) {
	r, _ := updateTestRuntime(t)
	c, err := r.Connect("disconnected")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.localHost = true
	c.graceDeadline = time.Now().Add(45 * time.Second)
	r.requestUpdateRestart(false)
	deadline := time.Now().Add(5 * time.Second)
	for {
		s := r.updateStatus()
		if s.Restart == coreprotocol.UpdateRestartWaiting && len(s.Blockers) == 1 {
			b := s.Blockers[0]
			if b.Kind != coreprotocol.UpdateBlockWindow || !strings.Contains(b.Detail, "reconnect") || s.Forced {
				t.Fatalf("blocker does not say what the restart waits for: %+v", s)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("waiting restart never listed its blocker: %+v", s)
		}
		time.Sleep(10 * time.Millisecond)
	}
	r.cancelUpdateRestart()
	if s := r.updateStatus(); len(s.Blockers) != 0 || s.Restart != "" {
		t.Fatalf("a withdrawn restart kept its list: %+v", s)
	}
}

func TestForcedUpdateRestartStopsWithoutWaitingForWork(t *testing.T) {
	r, _ := updateTestRuntime(t)
	stopped := make(chan struct{}, 1)
	r.SetLifetimePolicy(false, time.Minute, func() { stopped <- struct{}{} })
	c, err := r.Connect("disconnected")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.localHost = true
	c.graceDeadline = time.Now().Add(time.Hour)
	r.requestUpdateRestart(false)
	awaitUpdateState(t, r, coreprotocol.UpdateRestartWaiting)
	select {
	case <-stopped:
		t.Fatal("an unforced restart stopped the core while a window could reconnect")
	case <-time.After(1500 * time.Millisecond):
	}
	r.requestUpdateRestart(true)
	if s := r.updateStatus(); !s.Forced {
		t.Fatalf("status does not show the forced restart: %+v", s)
	}
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatalf("forced restart still waits: %+v", r.updateStatus())
	}
}

func TestForcedUpdateRestartStillWaitsForAnInstallation(t *testing.T) {
	r, s := updateTestRuntime(t)
	s.mu.Lock()
	s.status.State, s.status.Checking = coreprotocol.UpdateInstalling, false
	s.mu.Unlock()
	if _, blockers := r.updateRestartBlockers(t.Context(), true); len(blockers) != 1 || blockers[0].Kind != coreprotocol.UpdateBlockUpdate {
		t.Fatalf("a forced restart would interrupt an installation: %+v", blockers)
	}
	s.mu.Lock()
	s.status.State, s.status.Checking = coreprotocol.UpdateReady, true
	s.mu.Unlock()
	if _, blockers := r.updateRestartBlockers(t.Context(), true); len(blockers) != 0 {
		t.Fatalf("a forced restart waits for a release check: %+v", blockers)
	}
	if _, blockers := r.updateRestartBlockers(t.Context(), false); len(blockers) != 1 {
		t.Fatalf("an unforced restart ignores a release check: %+v", blockers)
	}
}

func TestAgentWorkWordsNameEachKindOfWork(t *testing.T) {
	got := agentWorkWords(workspace.ActiveWork{Turns: 1, Children: 2, AsyncCommands: 1, Goals: 1, MemoryJobs: 1})
	if want := "Working, 2 subagents working, 1 background command, goal active, updating memory"; got != want {
		t.Fatalf("agentWorkWords = %q, want %q", got, want)
	}
	if got := agentWorkWords(workspace.ActiveWork{Compaction: 1}); got != "Summarizing the conversation" {
		t.Fatalf("agentWorkWords = %q", got)
	}
}
