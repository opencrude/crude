package viewmodel

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/lsp/lspclient/lspclienttest"
	"crude/tui/filetree"
	"crude/tui/screens/problems"
	"crude/tui/screens/shellheader"
	"crude/tui/screens/termdock"
	"crude/tui/ui"
	captypes "crude/types/capability"
	"crude/types/control"
	"crude/types/insight"
	"crude/types/inspect"
	"crude/types/setting"
	"crude/types/statuscenter"
	"crude/workspace"
)

func TestRemoteShellTreeProjectsGitBeforeAndAfterDirectoryLoad(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	runtime := remoteJourneyRuntime(t, "http://unused.invalid")
	root := newGitRepoFixture(t)
	path := filepath.Join(root, "tracked.txt")
	one := newRemoteJourneyShell(t, runtime, root)
	two := newRemoteJourneyShell(t, runtime, root)
	for _, shell := range []remoteJourneyShell{one, two} {
		// Hold real directory replies, including the initial workspace resync,
		// while Update installs the independent acknowledged Git topic.
		directories := remoteGitBeforeDirectory(t, shell, root)
		if len(shell.app.Tree.Model.Root.Children) != 0 {
			t.Fatal("fixture loaded directory rows before the Git projection")
		}
		if shell.app.Tree.Model.Root.AggregateStatus != filetree.GitModified {
			t.Fatal("connected tree has no Git aggregate before directory load")
		}
		paint := ansi.Strip(shell.app.View().RenderContent())
		if !strings.Contains(strings.Split(paint, "\n")[0], ui.EditIcon.ForFont(shell.app.rootHost.Tokens().NerdFont())+" 1") {
			t.Fatalf("Git topic did not paint header change count: %s", paint)
		}
		shell.app.Tree.Model.SetDiagnostics(path, 1, 0, 0)
		for _, directory := range directories {
			_, command := shell.app.Update(directory)
			runAppCommand(t, shell.app, command)
		}
		node := shell.app.Tree.Model.NodeByPath(path)
		if node == nil || node.GitStatus != filetree.GitModified || node.DiagErrors != 1 {
			t.Fatalf("late directory lost status projection: %+v", node)
		}
		if shell.app.Tree.Model.GitResolver() != nil {
			t.Fatal("connected tree started a client-side Git resolver or watcher")
		}
		_, command := shell.app.Update(shellheader.ActionMsg{Action: "git-changes"})
		runAppCommand(t, shell.app, command)
		if paint := ansi.Strip(shell.app.View().RenderContent()); !strings.Contains(paint, "Changes 1") || !strings.Contains(paint, "tracked.txt") {
			t.Fatalf("Git changes entrypoint did not paint topic snapshot: %s", paint)
		}
	}
	if err := os.WriteFile(path, []byte("one\n"), 0600); err != nil {
		t.Fatal(err)
	}
	remoteJourneyUntil(t, []remoteJourneyShell{one, two}, func() bool {
		return len(one.app.git.panel.Snapshot().Changes) == 0 && len(two.app.git.panel.Snapshot().Changes) == 0
	})
	for _, shell := range []remoteJourneyShell{one, two} {
		if node := shell.app.Tree.Model.NodeByPath(path); node.GitStatus != filetree.GitNone || shell.app.Tree.Model.Root.AggregateStatus != filetree.GitNone {
			t.Fatalf("clean Git snapshot retained stale markers: %+v", node)
		}
		if paint := ansi.Strip(shell.app.View().RenderContent()); strings.Contains(paint, "Changes 1") || !strings.Contains(paint, "Working tree clean") {
			t.Fatalf("clean Git topic did not replace panel contents: %s", paint)
		}
		if header, _, _ := strings.Cut(ansi.Strip(shell.app.View().RenderContent()), "\n"); strings.Contains(header, ui.EditIcon.ForFont(shell.app.rootHost.Tokens().NerdFont())+" 1") {
			t.Fatalf("clean Git topic retained header change count: %s", header)
		}
	}

	// Removing a tracked file on disk does not touch the index. Both shells
	// must still remove its Files row and keep the deletion in Git Changes.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	remoteJourneyUntil(t, []remoteJourneyShell{one, two}, func() bool {
		for _, shell := range []remoteJourneyShell{one, two} {
			changes := shell.app.git.panel.Snapshot().Changes
			if len(changes) != 1 || changes[0].Path != "tracked.txt" || changes[0].Code != "D" || changes[0].Area != gitrepo.AreaWorking {
				return false
			}
			if shell.app.Tree.Model.NodeByPath(path) != nil || shell.app.Tree.Model.Root.AggregateStatus != filetree.GitDeleted {
				return false
			}
		}
		return true
	})
	for _, shell := range []remoteJourneyShell{one, two} {
		if paint := ansi.Strip(shell.app.View().RenderContent()); !strings.Contains(paint, "Changes 1") || !strings.Contains(paint, "tracked.txt") {
			t.Fatalf("Git Changes no longer shows the deleted tracked file:\n%s", paint)
		}
	}
}

// Delay only actual directory results; replica batches and all other command
// results still enter Update. This preserves Git-before-browse ordering without
// injecting snapshots or bypassing the remote topic acknowledgement path.
func remoteGitBeforeDirectory(t *testing.T, shell remoteJourneyShell, root string) []clientTreeDirectoryMsg {
	t.Helper()
	var directories []clientTreeDirectoryMsg
	var drive func(tea.Cmd)
	commands := 0
	drive = func(command tea.Cmd) {
		if command == nil {
			return
		}
		commands++
		if commands > 64 {
			t.Fatal("Git-before-directory commands did not settle")
		}
		message := command()
		switch message := message.(type) {
		case tea.BatchMsg:
			for _, child := range message {
				drive(child)
			}
		case clientTreeDirectoryMsg:
			directories = append(directories, message)
		case nil:
		default:
			_, next := shell.app.Update(message)
			drive(next)
		}
	}
	drive(shell.app.beginClientFileTreeLoad())
	deadline := time.NewTimer(8 * time.Second)
	defer deadline.Stop()
	for shell.app.git.panel.Snapshot().RepositoryRoot != root {
		select {
		case message := <-shell.fifo:
			_, command := shell.app.Update(message)
			drive(command)
		case <-deadline.C:
			t.Fatal("acknowledged Git topic did not reach the UI before directory load")
		}
	}
	return directories
}

type gitFollowFixture struct {
	shellport.Workspace
	follow shellport.GitSnapshotChangedMsg
}

func (*gitFollowFixture) StartReplica() {}
func (w *gitFollowFixture) ApplyReplicaChanges(shellport.ReplicaChangesMsg) shellport.ReplicaApplied {
	return shellport.ReplicaApplied{Follow: []any{w.follow}}
}

func TestGitTopicFollowCannotPresentAnotherAttachment(t *testing.T) {
	app := newFullTestApp(t)
	port := app.ws
	replica := &gitFollowFixture{Workspace: port}
	app.ws = replica
	t.Cleanup(func() { app.ws = port })
	replica.follow = shellport.GitSnapshotChangedMsg{Owner: port, Snapshot: gitrepo.Snapshot{Branch: "stale"}}
	app.Update(shellport.ReplicaChangesMsg{Owner: replica})
	if got := app.git.panel.Snapshot().Branch; got != "" {
		t.Fatalf("another attachment changed Git projection: %q", got)
	}
	replica.follow.Owner = replica
	replica.follow.Snapshot.Branch = "current"
	app.Update(shellport.ReplicaChangesMsg{Owner: port})
	if got := app.git.panel.Snapshot().Branch; got != "" {
		t.Fatalf("stale publication changed Git projection: %q", got)
	}
	app.Update(shellport.ReplicaChangesMsg{Owner: replica})
	if got := app.git.panel.Snapshot().Branch; got != "current" {
		t.Fatalf("owning publication did not change Git projection: %q", got)
	}
}

func TestRemoteShellWorkingFileEventsReconcileGitWithoutIndexChange(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	runtime := remoteJourneyRuntime(t, "http://unused.invalid")
	root := newGitRepoFixture(t)
	shell := newRemoteJourneyShell(t, runtime, root)
	path := filepath.Join(root, "tracked.txt")
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		node := shell.app.Tree.Model.NodeByPath(path)
		return node != nil && node.GitStatus == filetree.GitModified
	})
	if err := os.WriteFile(path, []byte("one\n"), 0600); err != nil {
		t.Fatal(err)
	}
	runAppCommand(t, shell.app, shell.app.applyCoreFileChanges([]coreprotocol.FileChange{{Path: path}}))
	if shell.app.git.snapshotEventAt.IsZero() {
		t.Fatal("ordinary file write did not arm Git reconciliation")
	}
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		return len(shell.app.git.panel.Snapshot().Changes) == 0
	})
	if node := shell.app.Tree.Model.NodeByPath(path); node == nil || node.GitStatus != filetree.GitNone {
		t.Fatalf("working-tree-only change retained old Git state: %+v", node)
	}
}

func TestRemoteShellColdLauncherLoadsCapabilitiesWithoutSession(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	runtime := remoteJourneyRuntime(t, "http://unused.invalid")
	shell := newRemoteJourneyShell(t, runtime, t.TempDir())
	runAppCommand(t, shell.app, shell.app.capabilitySnapshotCmd())
	if snapshot := shell.app.capabilities.snapshot; snapshot.Generation == 0 || snapshot.Error != "" {
		t.Fatalf("cold workspace home cannot read capabilities: %+v", snapshot)
	}
	paint := ansi.Strip(shell.app.View().RenderContent())
	if strings.Contains(paint, "Couldn’t read") || strings.Contains(paint, "Checking…") {
		t.Fatalf("cold launcher did not settle its capability panels:\n%s", paint)
	}
}

func TestRemoteShellLSPDiagnosticsReachBothTreesBeforeBrowse(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root, path := createDiagnosticsProject(t)
	lsp := &immediateTreeDiagRuntime{filePath: path, diags: []insight.LSPDiagnostic{{Severity: insight.DiagError, Message: "Connected diagnostic evidence"}}}
	injectGoServerProgram(t)
	runtime := remoteJourneyRuntime(t, "http://unused.invalid", func(w *workspace.Workspace) {
		w.LSPMgr.SetRuntime(lsp)
		grantSemanticFixture(t, w)
	})
	one := newRemoteJourneyShell(t, runtime, root)
	two := newRemoteJourneyShell(t, runtime, root)
	command, err := one.app.openEditorTab(path)
	if err != nil {
		t.Fatal(err)
	}
	runAppCommand(t, one.app, command)
	remoteJourneyUntil(t, []remoteJourneyShell{one, two}, func() bool {
		return one.app.Tree.Model.Root.DiagErrors == 1 && two.app.Tree.Model.Root.DiagErrors == 1
	})
	for _, shell := range []remoteJourneyShell{one, two} {
		runAppCommand(t, shell.app, shell.app.beginClientFileTreeLoad())
		if node := shell.app.Tree.Model.NodeByPath(path); node == nil || node.DiagErrors != 1 {
			t.Fatalf("diagnostics did not attach to arriving directory rows: %+v", node)
		}
	}
	lsp.mu.Lock()
	client := lsp.client
	lsp.mu.Unlock()
	client.publishDiagnostics(nil)
	remoteJourneyUntil(t, []remoteJourneyShell{one, two}, func() bool {
		return one.app.Tree.Model.Root.DiagErrors == 0 && two.app.Tree.Model.Root.DiagErrors == 0
	})
}

func TestRemoteShellShowsWarningsAndHintsForAnUnopenedFile(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "closed.fixture")
	if err := os.WriteFile(path, []byte("source\n"), 0600); err != nil {
		t.Fatal(err)
	}
	retained := make(chan *workspace.Workspace, 1)
	transport := &lspclienttest.Runtime{}
	runtime := remoteJourneyRuntime(t, "http://unused.invalid", func(w *workspace.Workspace) {
		w.LSPMgr.SetRuntime(transport)
		grantSemanticFixture(t, w)
		retained <- w
	})
	one := newRemoteJourneyShell(t, runtime, root)
	two := newRemoteJourneyShell(t, runtime, root)
	shells := []remoteJourneyShell{one, two}
	own := <-retained
	remoteJourneyUntil(t, shells, func() bool { return own.LSPMgr.Assembly().State == insight.AssemblyReady })
	own.LSPMgr.SetProjectProducers([]insight.LSPProjectProducer{{Root: root, Spec: setting.LSPServerSpec{Command: "fixture-project"}}})
	remoteJourneyUntil(t, shells, func() bool {
		clients := transport.Snapshot()
		if len(clients) != 1 {
			return false
		}
		clients[0].Mu.Lock()
		defer clients[0].Mu.Unlock()
		return clients[0].Started && clients[0].Unopened != nil
	})
	client := transport.Snapshot()[0]
	client.EmitUnopened(path,
		insight.LSPDiagnostic{Severity: insight.DiagWarning, Message: "Closed file warning"},
		insight.LSPDiagnostic{Severity: insight.DiagHint, Message: "Closed file hint"})
	remoteJourneyUntil(t, shells, func() bool {
		for _, shell := range shells {
			node := shell.app.Tree.Model.Root
			if node.DiagWarnings != 1 || node.DiagHints != 1 || len(shell.app.problemsModel().Problems) != 2 {
				return false
			}
		}
		return true
	})
	for _, shell := range shells {
		runAppCommand(t, shell.app, shell.app.beginClientFileTreeLoad())
		if node := shell.app.Tree.Model.NodeByPath(path); node == nil || node.DiagWarnings != 1 || node.DiagHints != 1 {
			t.Fatalf("diagnostics did not attach to the unopened file row: %+v", node)
		}
	}
	if calls := client.Snapshot(); len(calls) != 0 {
		t.Fatalf("a native project report opened a document: %v", calls)
	}
	if result := requestShellForTest(t, runtime, shells, one, "panel.show", map[string]string{"id": termdock.PanelProblems}, nil); result.State != control.Applied {
		t.Fatalf("could not open Problems in the first shell: %+v", result)
	}
	remoteJourneyUntil(t, shells, func() bool {
		one.app.View()
		return len(one.app.problems.screen.Model().Problems) == 2
	})
	read := func(shell remoteJourneyShell, req inspect.Request) inspect.Page {
		t.Helper()
		result := requestShellForTest(t, runtime, shells, shell, "diagnostics.problems", map[string]any{"page": req}, nil)
		var page inspect.Page
		if result.State != control.Applied {
			t.Fatalf("Problems read failed: %+v", result)
		}
		if err := json.Unmarshal(result.Output, &page); err != nil {
			t.Fatal(err)
		}
		return page
	}
	first := read(one, inspect.Request{Limit: 1})
	if first.Total != 2 || len(first.Records) != 1 || first.Next == nil ||
		!strings.Contains(string(first.Records[0].Value), "Closed file warning") ||
		!strings.Contains(string(first.Source), `"visible":true`) {
		t.Fatalf("Problems read did not match the shown panel: %+v", first)
	}
	hidden := read(two, inspect.Request{})
	if !strings.Contains(string(hidden.Source), `"visible":false`) || two.app.panelShown(termdock.PanelProblems) {
		t.Fatalf("the read opened Problems in the second shell: %s", hidden.Source)
	}
	if !one.app.rootHost.Focus(problems.FilterID) {
		t.Fatal("could not focus the mounted Problems filter")
	}
	for _, key := range "hint" {
		_, cmd := one.app.Update(tea.KeyPressMsg{Code: key, Text: string(key)})
		runAppCommand(t, one.app, cmd)
	}
	narrow := read(one, inspect.Request{})
	if narrow.Total != 1 || len(narrow.Records) != 1 || !strings.Contains(string(narrow.Source), `"panel_filter":"hint"`) ||
		!strings.Contains(string(narrow.Records[0].Value), "Closed file hint") {
		t.Fatalf("Problems inspection ignored the panel filter: %+v", narrow)
	}
	second := read(one, *first.Next)
	if second.SnapshotID != first.SnapshotID || len(second.Records) != 1 ||
		!strings.Contains(string(second.Records[0].Value), "Closed file hint") || strings.Contains(string(second.Source), `"panel_filter":"hint"`) {
		t.Fatalf("the continuation did not preserve the original panel state: %+v", second)
	}
	if result := requestShellForTest(t, runtime, shells, two, "diagnostics.problems", map[string]any{"page": first.Next}, nil); result.State != control.Failed {
		t.Fatalf("the second shell could read the first shell's page: %+v", result)
	}
	if calls := client.Snapshot(); len(calls) != 0 {
		t.Fatalf("inspecting Problems sent a new language-server request: %v", calls)
	}
	client.EmitUnopened(path)
	remoteJourneyUntil(t, shells, func() bool {
		for _, shell := range shells {
			if node := shell.app.Tree.Model.NodeByPath(path); node.DiagWarnings != 0 || node.DiagHints != 0 || len(shell.app.problemsModel().Problems) != 0 {
				return false
			}
		}
		return true
	})
}

func TestCapabilityRefreshSupersessionDoesNotPublishCancellation(t *testing.T) {
	app := newDiagnosticsTreeApp(t, t.TempDir())
	old := app.capabilitySnapshotCmd()
	current := app.capabilitySnapshotCmd()
	runAppCommand(t, app, current)
	if app.capabilities.snapshot.Generation == 0 || app.capabilities.snapshot.Error != "" {
		t.Fatalf("current refresh failed: %+v", app.capabilities.snapshot)
	}
	runAppCommand(t, app, old)
	if app.capabilities.snapshot.Error != "" {
		t.Fatalf("superseded refresh replaced success with cancellation: %s", app.capabilities.snapshot.Error)
	}
}

func TestCapabilityRefreshCancelCannotInvalidateNewerPoll(t *testing.T) {
	app := newDiagnosticsTreeApp(t, t.TempDir())
	old := app.capabilitySnapshotCmd()
	current := app.capabilitySnapshotCmd()
	runAppCommand(t, app, current)
	poll := app.launcherCapabilitiesCmd(time.Now().Add(3 * time.Second))
	runAppCommand(t, app, old)
	runAppCommand(t, app, poll)
	if app.capabilities.snapshot.Error != "" || app.launcher.capabilityCancel != nil {
		t.Fatal("stale read cancelled or stranded the newer passive observation")
	}
}

func TestRemoteShellTerminalInventoryBeforePanelChange(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("ENV", "")
	runtime := remoteJourneyRuntime(t, "http://unused.invalid")
	shell := newRemoteJourneyShell(t, runtime, t.TempDir())
	shell.app.toggleWorkspacePanel(termdock.PanelWorkspace)
	command := shell.app.openNewTerminal()
	done := make(chan tea.Msg, 1)
	go func() { done <- command() }()
	var created terminalCreatedMsg
	completed := false
	// Like the real Program, apply replica ingress while creation waits off
	// Update. A private RPC receipt must not mount ahead of its inventory.
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		select {
		case result := <-done:
			var ok bool
			created, ok = result.(terminalCreatedMsg)
			if !ok || created.err != nil {
				t.Fatalf("terminal creation: %+v", created)
			}
			if _, installed := shell.app.ws.TermMgr().Get(created.info.ID); !installed {
				t.Fatal("terminal creation completed before inventory application")
			}
			if shell.app.terminals.dock.ActivePanel() != termdock.PanelWorkspace {
				t.Fatal("inventory publication alone displaced the selected Notices panel")
			}
			_, next := shell.app.Update(created)
			runTerminalCommand(t, shell.app, next)
			completed = true
		default:
		}
		return completed
	})
	if !shell.app.terminals.dock.TerminalActive() || shell.app.terminals.dock.ActiveID() != created.info.ID {
		t.Fatal("applied terminal creation left Notices painted")
	}
	if !shell.app.terminalDockOwnsKeys() {
		t.Fatal("inventory-mounted terminal did not receive keyboard focus")
	}
	shell.app.toggleWorkspacePanel(termdock.PanelWorkspace)
	shell.app.toggleWorkspacePanel(termdock.PanelTerminal)
	if !shell.app.terminals.dock.TerminalActive() || strings.Contains(ansi.Strip(shell.app.View().RenderContent()), "Notifications") {
		t.Fatal("Notices -> Terminal did not replace the rendered panel")
	}
}

func TestRemoteShellColdNoticesAndPeerDelivery(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	root := t.TempDir()
	seed := workspace.NewWorkspace(root, "", "tester", setting.Settings{}, nil)
	seed.Status.Notify(statuscenter.NotificationRecord{ID: "persisted-notice", Summary: "Persisted workspace notice", Detail: "Exact persisted evidence.", Source: "fixture"})
	seed.Close()
	runtime := remoteJourneyRuntime(t, "http://unused.invalid")
	one := newRemoteJourneyShell(t, runtime, root)
	two := newRemoteJourneyShell(t, runtime, root)
	for _, shell := range []remoteJourneyShell{one, two} {
		shell.app.toggleWorkspacePanel(termdock.PanelWorkspace)
		if !strings.Contains(ansi.Strip(shell.app.View().RenderContent()), "Persisted workspace notice") {
			t.Fatal("cold core omitted saved Notices from the connected panel")
		}
	}
	one.app.ws.Status().Notify(statuscenter.NotificationRecord{ID: "peer-notice", Summary: "Peer workspace notice", Source: "fixture"})
	remoteJourneyUntil(t, []remoteJourneyShell{one, two}, func() bool {
		return strings.Contains(ansi.Strip(two.app.View().RenderContent()), "Peer workspace notice")
	})
}

func TestCapabilityObservationFailureKeepsUsableLauncherResources(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 160, 40
	app.compositor.Resize(160, 40)
	snapshot := capabilityVisibilitySnapshot(1, "local:kept", "Kept skill", captypes.ScopeWorkspace)
	snapshot.Error = "Temporary observation failure"
	app.applyObservedCapabilitySnapshot(snapshot, nil, true)
	if paint := ansi.Strip(app.View().RenderContent()); !strings.Contains(paint, "Kept skill") {
		t.Fatalf("observation failure removed the usable last listing:\n%s", paint)
	}
}
