package langserver

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crude/agent/toolstore"
	"crude/agent/toolstore/toolstoretest"
	"crude/lsp/lspclient/lspclienttest"
	"crude/types/setting"
)

func managedLifecycleManager(t *testing.T, store *toolstore.Store, executable string) (*Manager, *lspclienttest.Runtime, string) {
	t.Helper()
	m, r, root := lifecycleManager(t)
	m.SetToolStore(store)
	settings := m.Settings()
	settings.Languages["lease-fixture"] = setting.LSPLanguage{
		Enabled: true, Command: executable, Extensions: []string{".leasefixture"}, LanguageID: "lease-fixture",
	}
	m.SetSettings(settings)
	return m, r, filepath.Join(root, "main.leasefixture")
}

func TestLSPManagedLeasePinsUntilExactStopJoinsAndRestartReacquires(t *testing.T) {
	store, tool := toolstoretest.ManagedFixture(t)
	m, r, path := managedLifecycleManager(t, store, tool.Executable)
	stopGate := make(chan struct{})
	r.StopGate = stopGate
	// Ensure cleanup cannot deadlock if a blocked-removal assertion fails.
	defer func() {
		select {
		case <-stopGate:
		default:
			close(stopGate)
		}
	}()
	editorSource(t, m, path, "fixture")
	awaitLSP(t, func() bool { cs := r.Snapshot(); return len(cs) == 1 && len(cs[0].Snapshot()) == 1 })
	toolstoretest.RequireRemovalBlocked(t, store, tool)
	id := m.ServerHealthSnapshots()[0].ID
	if !m.StopServer(id) {
		t.Fatal("stop refused")
	}
	toolstoretest.RequireRemovalBlocked(t, store, tool)
	close(stopGate)
	awaitLSP(t, func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.states[id] != nil && m.states[id].client == nil && !m.states[id].closing
	})
	if !m.RestartServer(id) {
		t.Fatal("restart refused")
	}
	awaitLSP(t, func() bool { cs := r.Snapshot(); return len(cs) == 2 && len(cs[1].Snapshot()) == 1 })
	toolstoretest.RequireRemovalBlocked(t, store, tool)
	m.Close()
	toolstoretest.RemoveFixture(t, store, tool)
}

func TestLSPManagedLeaseSharedAcrossTwoWorkspaceManagers(t *testing.T) {
	store, tool := toolstoretest.ManagedFixture(t)
	first, a, firstPath := managedLifecycleManager(t, store, tool.Executable)
	second, b, secondPath := managedLifecycleManager(t, store, tool.Executable)
	editorSource(t, first, firstPath, "first")
	editorSource(t, second, secondPath, "second")
	awaitLSP(t, func() bool {
		x, y := a.Snapshot(), b.Snapshot()
		return len(x) == 1 && len(y) == 1 && len(x[0].Snapshot()) == 1 && len(y[0].Snapshot()) == 1
	})
	current, ok := store.Lookup(tool.Package, tool.Version)
	if !ok || len(current.Workspaces) != 2 || current.LastUsed.IsZero() {
		t.Fatalf("actual launches did not record both workspaces: %+v", current)
	}
	first.Close()
	toolstoretest.RequireRemovalBlocked(t, store, tool)
	second.Close()
	toolstoretest.RemoveFixture(t, store, tool)
}

func TestLSPManagedLeaseRetainedAfterUnverifiedTeardown(t *testing.T) {
	store, tool := toolstoretest.ManagedFixture(t)
	m, r, path := managedLifecycleManager(t, store, tool.Executable)
	r.StopErr = errors.New("exact process teardown is unverified")
	editorSource(t, m, path, "fixture")
	awaitLSP(t, func() bool { cs := r.Snapshot(); return len(cs) == 1 && len(cs[0].Snapshot()) == 1 })
	m.Close()
	toolstoretest.RequireRemovalBlocked(t, store, tool)
	if health := m.ServerHealthSnapshots(); len(health) != 1 || !strings.Contains(health[0].Error, "unverified") {
		t.Fatalf("failed teardown lost its owner: %+v", health)
	}
	// The fake transport can now positively join; the exact retained wrapper
	// releases its pin, not a manager key that a restart could have replaced.
	client := r.Snapshot()[0]
	client.Mu.Lock()
	client.StopErr = nil
	client.Mu.Unlock()
	id := m.ServerHealthSnapshots()[0].ID
	m.mu.Lock()
	exact := m.states[id].client
	m.mu.Unlock()
	if err := exact.Stop(); err != nil {
		t.Fatal(err)
	}
	toolstoretest.RemoveFixture(t, store, tool)
}

func TestLSPManagedLeaseReleasesAfterLateVerifiedTeardown(t *testing.T) {
	store, tool := toolstoretest.ManagedFixture(t)
	m, r, path := managedLifecycleManager(t, store, tool.Executable)
	pending := &delayedRetirement{done: make(chan struct{})}
	r.StopErr = pending
	editorSource(t, m, path, "fixture")
	awaitLSP(t, func() bool { cs := r.Snapshot(); return len(cs) == 1 && len(cs[0].Snapshot()) == 1 })
	id := m.ServerHealthSnapshots()[0].ID
	releasing, releaseGate := make(chan struct{}), make(chan struct{})
	defer func() {
		select {
		case <-releaseGate:
		default:
			close(releaseGate)
		}
	}()
	m.mu.Lock()
	client := m.states[id].client.(*leasedClient)
	release := client.release
	client.release = func() {
		close(releasing)
		<-releaseGate
		release()
	}
	m.mu.Unlock()
	if !m.StopServer(id) {
		t.Fatal("stop refused")
	}
	awaitLSP(t, func() bool {
		health := m.ServerHealthSnapshots()
		return len(health) == 1 && strings.Contains(health[0].Error, "teardown is unverified")
	})
	toolstoretest.RequireRemovalBlocked(t, store, tool)
	close(pending.done)
	select {
	case <-releasing:
	case <-time.After(3 * time.Second):
		t.Fatal("managed executable lease release did not start")
	}
	read := make(chan struct{})
	go func() { m.Status(); close(read) }()
	select {
	case <-read:
	case <-time.After(time.Second):
		close(releaseGate)
		t.Fatal("managed executable lease was released under the manager lock")
	}
	close(releaseGate)
	awaitLSP(t, func() bool {
		health := m.ServerHealthSnapshots()
		return len(health) == 1 && health[0].Status == "Stopped"
	})
	toolstoretest.RemoveFixture(t, store, tool)
}

func TestLSPStaleManagedExecutableNeverConstructsRuntime(t *testing.T) {
	store, tool := toolstoretest.ManagedFixture(t)
	toolstoretest.RemoveFixture(t, store, tool)
	m, r, path := managedLifecycleManager(t, store, tool.Executable)
	editorSource(t, m, path, "fixture")
	awaitLSP(t, func() bool {
		health := m.ServerHealthSnapshots()
		return len(health) == 1 && health[0].Status == "Failed"
	})
	if len(r.Snapshot()) != 0 {
		t.Fatal("fake runtime bypassed missing managed executable refusal")
	}
	current, _, err := store.List(t.Context())
	if err != nil || len(current) != 0 {
		t.Fatalf("stale launch changed the store: %+v, %v", current, err)
	}
}
