package viewmodel

import (
	"testing"

	"crude/workspace/projectstore"
)

// TestLauncherOpen_PaintsWithoutWorkspaceScan: openLauncher must never run
// the workspace DB scan on the update goroutine. Immediately after open, the
// launcher shows only the fixed actions (SetData(cwd, nil)) and a load is
// in flight (gen bumped); the listing arrives later via launcherWorkspacesMsg.
func TestLauncherOpen_PaintsWithoutWorkspaceScan(t *testing.T) {
	app := newTestApp(t)
	app.AgentView.ClearActive()
	app.ws.AgentMgr().Remove("agent-1")
	app.width, app.height = 100, 30
	app.openLauncher()
	app.paintShellFrame()
	if !app.shellSlotActive(shellLauncherSlot) {
		t.Fatal("precondition: launcher slot active")
	}
	if app.launcher.loadGen.Load() == 0 {
		t.Fatal("openLauncher must kick an async workspace load")
	}
	if app.launcher.screen.WorkspaceCount() != 0 {
		t.Fatalf("the start page must show no workspace until the async listing arrives, got %d items", app.launcher.screen.WorkspaceCount())
	}
}

// TestLauncherAsyncLoad_AppliesLatestGen: the async listing applies only for
// the newest generation, only while the launcher is mounted, and lands in
// the workspace list without resetting the user's filter state.
func TestLauncherAsyncLoad_AppliesLatestGen(t *testing.T) {
	app := newTestApp(t)
	app.AgentView.ClearActive()
	app.ws.AgentMgr().Remove("agent-1")
	app.openLauncher()
	gen := app.launcher.loadGen.Load()

	infos := []projectstore.Info{
		{ID: "w1", ProjectDir: "C:\\one", SessionCount: 2},
		{ID: "w2", ProjectDir: "C:\\two", SessionCount: 0},
	}

	// A stale generation must be dropped.
	_, _ = app.Update(launcherWorkspacesMsg{Screen: app.launcher.screen, Cwd: ".", Infos: infos, Gen: gen - 1})
	if app.launcher.screen.WorkspaceCount() != 0 {
		t.Fatalf("stale generation applied; items=%d", app.launcher.screen.WorkspaceCount())
	}

	// The current generation applies.
	_, _ = app.Update(launcherWorkspacesMsg{Screen: app.launcher.screen, Cwd: ".", Infos: infos, Gen: gen})
	if app.launcher.screen.WorkspaceCount() != 2 {
		t.Fatalf("current generation not applied; items=%d", app.launcher.screen.WorkspaceCount())
	}

	// A second kick invalidates the first: an old-gen message after a new
	// kick must not apply.
	app.openLauncher()
	gen2 := app.launcher.loadGen.Load()
	if gen2 == gen {
		t.Fatal("openLauncher must bump the load generation")
	}
	_, _ = app.Update(launcherWorkspacesMsg{Screen: app.launcher.screen, Cwd: ".", Infos: infos, Gen: gen})
	if app.launcher.screen.WorkspaceCount() != 2 {
		t.Fatalf("stale generation applied after re-kick; items=%d", app.launcher.screen.WorkspaceCount())
	}
	_, _ = app.Update(launcherWorkspacesMsg{Screen: app.launcher.screen, Cwd: ".", Infos: infos, Gen: gen2})
	if app.launcher.screen.WorkspaceCount() != 2 {
		t.Fatalf("latest generation not applied; items=%d", app.launcher.screen.WorkspaceCount())
	}
}

// TestLauncherAsyncLoad_DroppedWhenLauncherClosed: a listing that lands after
// the launcher was replaced by a session must not resurrect launcher state.
func TestLauncherAsyncLoad_DroppedWhenLauncherClosed(t *testing.T) {
	app := newTestApp(t)
	app.AgentView.ClearActive()
	app.ws.AgentMgr().Remove("agent-1")
	app.openLauncher()
	gen := app.launcher.loadGen.Load()

	app.AgentView.ClearActive()
	app.launcher.screen = nil // simulate AddOrchestrator replacing the launcher

	_, _ = app.Update(launcherWorkspacesMsg{
		Cwd:   ".",
		Infos: []projectstore.Info{{ID: "w1", ProjectDir: "C:\\one"}},
		Gen:   gen,
	})
	if app.launcher.screen != nil {
		t.Fatal("async listing resurrected the launcher screen")
	}
}
