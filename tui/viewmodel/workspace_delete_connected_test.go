package viewmodel

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crude/workspace/projectstore"

	"crude/core"
	"crude/core/coreclient"
	"crude/core/coreprotocol"
	"crude/core/shellport/remote"
	"crude/core/wirefault"
	"crude/tui/screens/activitylist"
	"crude/tui/screens/launcher"
	"crude/tui/ui"
	"crude/types/setting"
	"crude/workspace"

	tea "charm.land/bubbletea/v2"
)

func TestConnectedWorkspaceDeleteRetiresUnusedActorAndUndo(t *testing.T) {
	// The package-level test home also contains saved workspaces from other
	// journeys. This test owns its catalog and must not scan those unrelated DBs.
	t.Setenv("CRUDE_HOME", t.TempDir())
	r, err := core.New(func(root string) (*workspace.Workspace, error) {
		return workspace.NewWorkspace(root, "", "tester", setting.Settings{}, noopLogger{}), nil
	}, filepath.Join(t.TempDir(), "receipts.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	project := t.TempDir()
	old := newRemoteJourneyShell(t, r, project)
	current := newRemoteJourneyShell(t, r, t.TempDir())
	// The real shell switch detaches only its old attachment; the core stays up.
	old.app.StopAsyncIO()
	if err := old.app.CloseWorkspaceAttachment(); err != nil {
		t.Fatal(err)
	}
	root, err := projectstore.Root()
	if err != nil {
		t.Fatal(err)
	}
	saved := filepath.Join(root, projectstore.ID(project))
	if err := os.WriteFile(filepath.Join(saved, "saved-evidence"), []byte("retained conversation evidence"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "keep.txt"), []byte("project unchanged"), 0600); err != nil {
		t.Fatal(err)
	}
	app := current.app
	app.launcher.screen = nil // The sidebar remains usable during a live workflow.
	app.workspaces.infos = []projectstore.Info{{ID: projectstore.ID(project), ProjectDir: project, ProjectName: "unused"}}
	app.setActivity(activityWorkspaces, true)
	app.paintShellFrame()
	list, ok := app.rootHost.ScreenRect(activitylist.ListID)
	if !ok {
		t.Fatal("workspace sidebar is not mounted")
	}
	app.Update(tea.MouseClickMsg{X: list.X + 2, Y: list.Y + 1, Button: tea.MouseRight})
	if app.LastContextMenu == nil || !strings.Contains(app.View().RenderContent(), "Delete workspace") {
		t.Fatal("right-click did not paint the shared resource Delete action")
	}
	_, _, menuFrame := app.contextMenuLevel(0)
	menuList := ui.ContextMenuList(menuFrame)
	selectMenuAction := func(label string) {
		t.Helper()
		for range len(app.LastContextMenu.FlatItems) + 1 { // Delete is the last command
			if item, ok := menuList.Selected(); ok && item.Label == label {
				return
			}
			_, _ = app.Update(tea.KeyPressMsg{Code: tea.KeyDown})
		}
		item, _ := menuList.Selected()
		t.Fatalf("sidebar menu did not select %q: selected %q", label, item.Label)
	}
	selectMenuAction("Delete workspace…")
	_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, app, cmd)
	window := app.overlayHost.Window(ui.OverlayWorkspaceDelete)
	if window == nil {
		t.Fatal("sidebar context menu did not open the deletion review")
	}
	p := window.Content.(*ui.WindowFrameWidget).Body().(*workspaceDeletePrompt)
	remoteJourneyUntil(t, []remoteJourneyShell{current}, func() bool { return p.actions.ActionEnabled("delete") })
	runAppCommand(t, app, app.handleWorkspaceDeleteIntent(workspaceDeleteIntent{target: p, action: "delete"}))
	if p.deleted.RecoveryPath == "" {
		t.Fatalf("connected deletion failed: %s: %s", p.title.Text(), p.detail.Value())
	}
	status, err := r.Status(context.Background())
	if err != nil || len(status.Workspaces) != 1 || status.Workspaces[0].Root != app.ws.RootPath() {
		t.Fatalf("delete left stale actor or disturbed current workspace: %+v, %v", status, err)
	}
	if _, err := os.Stat(saved); !os.IsNotExist(err) {
		t.Fatalf("deleted workspace remains at source: %v", err)
	}
	for _, item := range app.workspaceSidebarItems() {
		if item.ID == sidebarItemWorkspacePrefix+project {
			t.Fatal("committed deletion left a stale sidebar resource")
		}
	}
	runAppCommand(t, app, app.handleWorkspaceDeleteIntent(workspaceDeleteIntent{target: p, action: "undo"}))
	data, err := os.ReadFile(filepath.Join(saved, "saved-evidence"))
	if err != nil || string(data) != "retained conversation evidence" {
		t.Fatalf("Undo lost saved work: %q, %v", data, err)
	}
	data, err = os.ReadFile(filepath.Join(project, "keep.txt"))
	if err != nil || string(data) != "project unchanged" {
		t.Fatalf("project was modified: %q, %v", data, err)
	}
	if !strings.Contains(p.title.Text(), "restored") {
		t.Fatal("Undo did not show restored status")
	}
	// Undo starts an asynchronous, generation-owned catalog read. Wait for that
	// actual read to finish, not merely a short deadline for its desired content.
	// A completed read which omits the restored resource is still a failure.
	gen := app.launcher.loadGen.Load()
	deadline := time.NewTimer(45 * time.Second)
	defer deadline.Stop()
	for app.workspaces.listLoading {
		select {
		case msg := <-current.fifo:
			_, cmd := app.Update(msg)
			runAppCommand(t, app, cmd)
		case <-deadline.C:
			t.Fatalf("restored workspace catalog did not finish: generation=%d current=%d error=%q",
				gen, app.launcher.loadGen.Load(), app.workspaces.listError)
		case <-t.Context().Done():
			t.Fatal("restored workspace catalog cancelled:", t.Context().Err())
		}
	}
	if app.launcher.loadGen.Load() != gen || app.workspaces.listError != "" {
		t.Fatalf("restored workspace catalog did not complete its original refresh: generation=%d current=%d error=%q",
			gen, app.launcher.loadGen.Load(), app.workspaces.listError)
	}
	found := false
	for _, info := range app.workspaces.infos {
		found = found || info.ID == projectstore.ID(project)
	}
	if !found {
		t.Fatalf("completed workspace catalog omitted restored workspace %s: %+v", project, app.workspaces.infos)
	}
	app.overlayHost.Close(ui.OverlayWorkspaceDelete)
	if !strings.Contains(app.View().RenderContent(), filepath.Base(project)) {
		t.Fatal("Undo did not return the resource to the rendered sidebar")
	}
}

func TestConnectedWorkspaceDeleteLostAcknowledgementChecksOriginalReceipt(t *testing.T) {
	r, err := core.New(func(root string) (*workspace.Workspace, error) {
		return workspace.NewWorkspace(root, "", "tester", setting.Settings{}, noopLogger{}), nil
	}, filepath.Join(t.TempDir(), "receipts.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	project := t.TempDir()
	old := newRemoteJourneyShell(t, r, project)
	old.app.StopAsyncIO()
	if err := old.app.CloseWorkspaceAttachment(); err != nil {
		t.Fatal(err)
	}
	var dropped chan struct{}
	dial := func(ctx context.Context, id string) (*coreclient.Client, error) {
		server, client := net.Pipe()
		fault := wirefault.NewDropReplies(server, coreprotocol.WorkspaceDelete)
		dropped = fault.Dropped
		go func() { _ = core.ServeConnection(t.Context(), r, fault) }()
		return coreclient.Dial(ctx, coreclient.SingleCarrier(client), id)
	}
	port, err := remote.Attach(t.Context(), remote.Options{Root: t.TempDir(), Dial: dial})
	if err != nil {
		t.Fatal(err)
	}
	app := NewApp(port, nil)
	fifo := make(chan any, 1024)
	app.eventBus.SetSink(remoteJourneySink{fifo})
	port.StartReplica()
	app.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	t.Cleanup(func() { app.StopAsyncIO(); _ = app.CloseWorkspaceAttachment() })
	shell := remoteJourneyShell{app: app, fifo: fifo}
	app.openWorkspaceDelete(launcher.WorkspaceEntry{ID: projectstore.ID(project), Path: project})
	p := app.overlayHost.Window(ui.OverlayWorkspaceDelete).Content.(*ui.WindowFrameWidget).Body().(*workspaceDeletePrompt)
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return p.actions.ActionEnabled("delete") })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan workspaceDeleteResultMsg, 1)
	go func() {
		deleted, err := port.DeleteSavedWorkspace(ctx, p.plan)
		result <- workspaceDeleteResultMsg{target: p, deleted: deleted, err: err}
	}()
	select {
	case <-dropped:
	case <-time.After(5 * time.Second):
		t.Fatal("real deletion acknowledgement was not reached")
	}
	cancel() // The effect committed; only delivery of its response was lost.
	msg := <-result
	var uncertain *coreclient.UncertainError
	if !errors.As(msg.err, &uncertain) || uncertain.RequestID == "" {
		t.Fatalf("lost acknowledgement has no original identity: %v", msg.err)
	}
	app.Update(msg)
	if !p.actions.ActionEnabled("check") || p.actions.ActionEnabled("delete") || p.actions.ActionEnabled("review") {
		t.Fatal("unknown result has no safe observation or permits replay")
	}
	runAppCommand(t, app, app.handleWorkspaceDeleteIntent(workspaceDeleteIntent{target: p, action: "check"}))
	if p.deleted.RecoveryPath == "" || !p.actions.ActionEnabled("undo") || p.title.Text() != "Workspace deleted" {
		t.Fatalf("receipt observation did not recover the original result: %s: %s", p.title.Text(), p.detail.Value())
	}
	root, err := projectstore.Root()
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(filepath.Dir(root), "deleted-workspaces"))
	count := 0
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), p.plan.ID+"-") {
			count++
		}
	}
	if err != nil || count != 1 {
		t.Fatalf("receipt observation repeated this deletion: %d entries, %v", count, err)
	}
	runAppCommand(t, app, app.handleWorkspaceDeleteIntent(workspaceDeleteIntent{target: p, action: "undo"}))
	if p.title.Text() != "Workspace restored" {
		t.Fatalf("recovered deletion lost Undo: %s: %s", p.title.Text(), p.detail.Value())
	}
}

func TestConnectedWorkspaceDeleteGroupAndUndo(t *testing.T) {
	t.Setenv("CRUDE_HOME", t.TempDir())
	r, err := core.New(func(root string) (*workspace.Workspace, error) {
		return workspace.NewWorkspace(root, "", "tester", setting.Settings{}, noopLogger{}), nil
	}, filepath.Join(t.TempDir(), "receipts.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	current := newRemoteJourneyShell(t, r, t.TempDir())
	app := current.app
	app.width, app.height = 52, 21
	var entries []launcher.WorkspaceEntry
	var saved []string
	for range 2 {
		path := t.TempDir()
		db, err := workspace.OpenWorkspaceDB(path)
		if err != nil {
			t.Fatal(err)
		}
		saved = append(saved, filepath.Join(db.Dir, "workspace.db"))
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		entries = append(entries, launcher.WorkspaceEntry{Path: path, ID: projectstore.ID(path)})
	}
	for _, individual := range []bool{false, true} {
		menu := app.workspaceSelectionMenu(entries, nil)
		for _, section := range menu.Sections {
			for _, item := range section.Items {
				if strings.HasPrefix(item.Label, "Review deletion") {
					item.Action()
				}
			}
		}
		w := app.overlayHost.Window(ui.OverlayWorkspaceDelete)
		if w == nil {
			t.Fatal("group review did not open")
		}
		p := w.Content.(*ui.WindowFrameWidget).Body().(*workspaceDeletePrompt)
		wait := func(done func() bool) { t.Helper(); remoteJourneyUntil(t, []remoteJourneyShell{current}, done) }
		wait(func() bool { return p.actions.ActionEnabled("each") })
		act := func(action string) {
			t.Helper()
			if !p.actions.ActionEnabled(action) {
				t.Fatalf("%s unavailable: %s %s", action, p.title.Text(), p.detail.Value())
			}
			runAppCommand(t, app, app.handleWorkspaceDeleteIntent(workspaceDeleteIntent{target: p, action: action}))
		}
		if individual {
			act("each")
			act("skip")
			if !strings.Contains(p.detail.Value(), entries[1].Path) {
				t.Fatal("skip retargeted the group")
			}
		}
		act("delete")
		wait(func() bool { return p.actions.ActionEnabled("undo") && !p.busy })
		for i, name := range saved {
			_, err := os.Stat(name)
			if individual && i == 0 {
				if err != nil {
					t.Fatal("skipped workspace changed")
				}
			} else if !os.IsNotExist(err) {
				t.Fatalf("workspace %d still present: %v", i, err)
			}
		}
		act("undo")
		wait(func() bool { return !p.busy && len(p.completed) == 0 })
		for _, name := range saved {
			if _, err := os.Stat(name); err != nil {
				t.Fatal(err)
			}
		}
		act("cancel")
	}
}

func TestConnectedWorkspaceDeletePeerBlockerAndExplicitReview(t *testing.T) {
	r, err := core.New(func(root string) (*workspace.Workspace, error) {
		return workspace.NewWorkspace(root, "", "tester", setting.Settings{}, noopLogger{}), nil
	}, filepath.Join(t.TempDir(), "receipts.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	project := t.TempDir()
	peer := newRemoteJourneyShell(t, r, project)
	current := newRemoteJourneyShell(t, r, t.TempDir())
	app := current.app
	app.openWorkspaceDelete(launcher.WorkspaceEntry{ID: projectstore.ID(project), Path: project})
	p := app.overlayHost.Window(ui.OverlayWorkspaceDelete).Content.(*ui.WindowFrameWidget).Body().(*workspaceDeletePrompt)
	remoteJourneyUntil(t, []remoteJourneyShell{peer, current}, func() bool { return p.actions.ActionEnabled("review") })
	if p.actions.ActionEnabled("delete") || !strings.Contains(p.detail.Value(), "open in 1 view(s)") || !strings.Contains(p.detail.Value(), "Switch those views") {
		t.Fatalf("peer view blocker is missing or unsafe: %s", p.detail.Value())
	}
	peer.app.StopAsyncIO()
	if err := peer.app.CloseWorkspaceAttachment(); err != nil {
		t.Fatal(err)
	}
	runAppCommand(t, app, app.handleWorkspaceDeleteIntent(workspaceDeleteIntent{target: p, action: "review"}))
	remoteJourneyUntil(t, []remoteJourneyShell{current}, func() bool { return p.actions.ActionEnabled("delete") })
	if p.deleted.RecoveryPath != "" || p.plan.Token == "" {
		t.Fatal("Review again either performed deletion or failed to prepare a fresh review")
	}
	_, cancel := app.dispatchFloatingWindowKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, app, cancel)
	if app.overlayHost.IsOpen(ui.OverlayWorkspaceDelete) {
		t.Fatal("fresh destructive review did not default to Cancel")
	}
}
