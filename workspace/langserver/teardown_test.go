package langserver

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crude/types/insight"
)

// delayedRetirement represents the exact process owner finishing after its
// original bounded stop returned. A closed connection is not this proof.
type delayedRetirement struct {
	done   chan struct{}
	result error
}

func (*delayedRetirement) Error() string                  { return "server shutdown timed out" }
func (d *delayedRetirement) CleanupDone() <-chan struct{} { return d.done }
func (d *delayedRetirement) CleanupResult() error         { return d.result }

func TestLateVerifiedTeardownReleasesOnlyItsOwnSlot(t *testing.T) {
	m, r, root := lifecycleManager(t)
	settings := m.Settings()
	settings.MaxServers = 1
	m.SetSettings(settings)
	pending := &delayedRetirement{done: make(chan struct{})}
	r.StopErr = pending
	path := filepath.Join(root, "main.go")
	editorSource(t, m, path, "package main")
	awaitLSP(t, func() bool {
		clients := r.Snapshot()
		return len(clients) == 1 && len(clients[0].Snapshot()) == 1
	})
	id := m.ServerHealthSnapshots()[0].ID
	if !m.StopServer(id) {
		t.Fatal("stop was not admitted")
	}
	awaitLSP(t, func() bool {
		health := m.ServerHealthSnapshots()
		return len(health) == 1 && strings.Contains(health[0].Error, "teardown is unverified")
	})
	if m.RestartServer(id) {
		t.Fatal("an unfinished process was replaced")
	}
	close(pending.done) // the exact owner's complete, successful retirement
	awaitLSP(t, func() bool {
		health := m.ServerHealthSnapshots()
		return len(health) == 1 && health[0].Status == "Stopped" && health[0].Error == ""
	})
	r.Mu.Lock()
	r.StopErr = nil
	r.Mu.Unlock()
	if !m.RestartServer(id) {
		t.Fatal("a verified, stopped server still cannot restart")
	}
	awaitLSP(t, func() bool {
		clients := r.Snapshot()
		return len(clients) == 2 && len(clients[1].Snapshot()) > 0
	})
}

func TestLateFailedTeardownStillRetainsItsSlot(t *testing.T) {
	m, r, root := lifecycleManager(t)
	pending := &delayedRetirement{done: make(chan struct{}), result: errors.New("job cleanup failed")}
	r.StopErr = pending
	editorSource(t, m, filepath.Join(root, "main.go"), "package main")
	awaitLSP(t, func() bool {
		clients := r.Snapshot()
		return len(clients) == 1 && len(clients[0].Snapshot()) == 1
	})
	id := m.ServerHealthSnapshots()[0].ID
	if !m.StopServer(id) {
		t.Fatal("stop was not admitted")
	}
	awaitLSP(t, func() bool {
		health := m.ServerHealthSnapshots()
		return len(health) == 1 && strings.Contains(health[0].Error, "teardown is unverified")
	})
	close(pending.done)
	awaitLSP(t, func() bool {
		health := m.ServerHealthSnapshots()
		return len(health) == 1 && strings.Contains(health[0].Error, "job cleanup failed")
	})
	if m.RestartServer(id) || len(r.Snapshot()) != 1 {
		t.Fatal("a failed final cleanup admitted another process")
	}
}

func TestAdmittedRestartContinuesAfterLateVerifiedTeardown(t *testing.T) {
	m, r, root := lifecycleManager(t)
	pending := &delayedRetirement{done: make(chan struct{})}
	r.StopErr = pending
	path := filepath.Join(root, "main.go")
	editorSource(t, m, path, "package main")
	awaitLSP(t, func() bool {
		clients := r.Snapshot()
		return len(clients) == 1 && len(clients[0].Snapshot()) == 1
	})
	id := m.ServerHealthSnapshots()[0].ID
	if !m.RestartServer(id) {
		t.Fatal("restart was not admitted")
	}
	awaitLSP(t, func() bool {
		health := m.ServerHealthSnapshots()
		return len(health) == 1 && strings.Contains(health[0].Error, "teardown is unverified")
	})
	if len(r.Snapshot()) != 1 {
		t.Fatal("restart replaced an unjoined process")
	}
	r.Mu.Lock()
	r.StopErr = nil
	r.Mu.Unlock()
	close(pending.done)
	awaitLSP(t, func() bool {
		clients := r.Snapshot()
		return len(clients) == 2 && len(clients[1].Snapshot()) > 0
	})
}

func TestStopCancelsRestartDuringLateTeardown(t *testing.T) {
	m, r, root := lifecycleManager(t)
	pending := &delayedRetirement{done: make(chan struct{})}
	r.StopErr = pending
	editorSource(t, m, filepath.Join(root, "main.go"), "package main")
	awaitLSP(t, func() bool {
		clients := r.Snapshot()
		return len(clients) == 1 && len(clients[0].Snapshot()) == 1
	})
	id := m.ServerHealthSnapshots()[0].ID
	if !m.RestartServer(id) {
		t.Fatal("restart was not admitted")
	}
	awaitLSP(t, func() bool {
		health := m.ServerHealthSnapshots()
		return len(health) == 1 && strings.Contains(health[0].Error, "teardown is unverified")
	})
	if !m.StopServer(id) {
		t.Fatal("the user could not stop the pending restart")
	}
	close(pending.done)
	awaitLSP(t, func() bool {
		health := m.ServerHealthSnapshots()
		return len(health) == 1 && health[0].Status == "Stopped"
	})
	if len(r.Snapshot()) != 1 {
		t.Fatal("a stopped server restarted after its previous process retired")
	}
}

func TestLSPUnverifiedTeardownNeverReleasesProcessAdmission(t *testing.T) {
	for _, reason := range []string{"stop", "connection-death", "initialization-failure"} {
		t.Run(reason, func(t *testing.T) {
			m, r, root := lifecycleManager(t)
			settings := m.Settings()
			settings.MaxServers = 1
			m.SetSettings(settings)
			r.StopErr = errors.New("owned process identity cleanup could not be verified")
			if reason == "initialization-failure" {
				r.StartErrs = []error{errors.New("initialize failed")}
			}
			first := filepath.Join(root, "main.go")
			editorSource(t, m, first, "package main")
			awaitLSP(t, func() bool {
				clients := r.Snapshot()
				return len(clients) == 1 && (reason == "initialization-failure" || len(clients[0].Snapshot()) == 1)
			})
			switch reason {
			case "stop":
				m.StopServer(m.ServerHealthSnapshots()[0].ID)
			case "connection-death":
				close(r.Snapshot()[0].Exited)
			}
			awaitLSP(t, func() bool {
				health := m.ServerHealthSnapshots()
				return len(health) == 1 && strings.Contains(health[0].Error, "teardown is unverified")
			})
			health := m.ServerHealthSnapshots()[0]
			if health.Status != "Failed" || health.Connected || health.Starting {
				t.Fatalf("unproven cleanup looked stopped or ready: %+v", health)
			}
			// Neither disabled admission nor an explicit restart can turn a
			// failed cleanup into a successful release of a real process slot.
			m.Stop()
			if connected, state, detail := m.Status(); connected || state != insight.LSPFailed || !strings.Contains(detail, "process slot is retained") {
				t.Fatalf("Stop hid an unverified lifetime: %v %v %q", connected, state, detail)
			}
			if m.RestartServer(health.ID) {
				t.Fatal("an unverified lifetime cannot be restarted")
			}
			m.StartForWorkspace(root)
			closeEditor(t, m, first)
			editorSource(t, m, filepath.Join(root, "next.py"), "print('next')")
			awaitLSP(t, func() bool {
				for _, server := range m.ServerHealthSnapshots() {
					if server.Status == "Waiting for slot" {
						return true
					}
				}
				return false
			})
			if len(r.Snapshot()) != 1 {
				t.Fatal("replacement provider started against an uncertain resource budget")
			}
			m.mu.Lock()
			if m.liveCountLocked() != 1 || m.states[health.ID].client != r.Snapshot()[0] {
				t.Error("failed exact owner was replaced or forgotten")
			}
			m.mu.Unlock()
			r.Snapshot()[0].Emit(r.Snapshot()[0].Publication(first, []insight.LSPDiagnostic{{Severity: insight.DiagError, Message: "late after failed stop"}}))
			for _, batch := range m.AllDiagnostics() {
				if batch.ID != "" || batch.HasExactSource() {
					t.Fatalf("retired provider resurrected findings: %+v", batch)
				}
			}
			closed := make(chan struct{})
			go func() { m.Close(); close(closed) }()
			select {
			case <-closed:
			case <-time.After(time.Second):
				t.Fatal("uncertain cleanup caused a worker retry loop on shutdown")
			}
			if !m.ProjectInsights().ServerFailed {
				t.Fatal("closed manager manufactured verified cleanup")
			}
		})
	}
}
