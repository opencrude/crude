package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"crude/workspace/projectcontext"
)

func writeProjectContextFixture(t *testing.T, root, name, text string) {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}

func awaitProjectContext(t *testing.T, p *projectcontext.Service, state string) projectcontext.Snapshot {
	t.Helper()
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	for {
		_, changed := p.Changed()
		snapshot := p.Snapshot()
		if snapshot.State == state {
			return snapshot
		}
		select {
		case <-changed:
		case <-timer.C:
			t.Fatalf("context did not reach %q; observed %+v", state, snapshot)
		}
	}
}

func TestProjectContextIdleFencePreservesInvalidationAndReleasesAtomically(t *testing.T) {
	root := t.TempDir()
	writeProjectContextFixture(t, root, "commands.json", "[]")
	p := projectcontext.New(root, "workspace-1")
	t.Cleanup(p.Close)
	selection := []projectcontext.Selection{{ID: "db", CompilationDatabase: "commands.json"}}
	if err := p.Select(selection); err != nil {
		t.Fatal(err)
	}
	before := awaitProjectContext(t, p, "ready")
	w := &Workspace{ProjectContext: p}
	release, err := w.BeginIdleLease(t.Context(), IdleAutomatic)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err := p.Select([]projectcontext.Selection{{ID: "replacement", CompilationDatabase: "other.json"}}); !errors.Is(err, projectcontext.ErrReserved) {
		t.Fatal("idle-reserved owner admitted new artifact observation", err)
	}
	p.Invalidate()
	snapshot := p.Snapshot()
	if snapshot.State != "pending" || snapshot.Generation != before.Generation+1 || snapshot.ObservedGeneration != before.Generation {
		t.Fatal("idle fence discarded passive invalidation or relabelled former evidence current", snapshot)
	}
	if u, err := w.BeginIdleLease(t.Context(), IdleAutomatic); err == nil {
		u()
		t.Fatal("second idle lease bypassed the existing context reservation")
	}
	release()
	release()
	after := awaitProjectContext(t, p, "ready")
	if after.Generation != snapshot.Generation || after.ObservedGeneration != after.Generation ||
		!reflect.DeepEqual(after.Artifacts, before.Artifacts) {
		t.Fatal("rollback failed to recompute retained metadata intent exactly once", after)
	}
}

func TestWorkspaceProjectContextLifecycleReplacesOwnerAndJoinsOldWorker(t *testing.T) {
	w, _ := newSwitchPreflightWorkspace(t)
	old := w.ProjectContext
	if old == nil || old.Snapshot().Owner != w.LiveDocuments.Insight.Generation() {
		t.Fatal("workspace did not own one context for its source generation")
	}
	writeProjectContextFixture(t, w.RootPath, "commands.json", "[]")
	if err := old.Select([]projectcontext.Selection{{ID: "db", CompilationDatabase: "commands.json"}}); err != nil {
		t.Fatal(err)
	}
	awaitProjectContext(t, old, "ready")
	if err := w.SwitchProject(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if old.Snapshot().State != "closed" || w.ProjectContext == old || w.ProjectContext.Snapshot().Owner == old.Snapshot().Owner ||
		w.ProjectContext.Snapshot().Owner != w.LiveDocuments.Insight.Generation() || len(w.ProjectContext.Snapshot().Artifacts) != 0 {
		t.Fatal("workspace replacement retained an old root/worker/observation authority")
	}
	w.Close()
	if w.ProjectContext.Snapshot().State != "closed" {
		t.Fatal("workspace teardown did not join its new context owner")
	}
}
