package viewmodel

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"crude/core"
	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/tui/screens/boardbrowser"
	"crude/tui/screens/termdock"
	"crude/tui/screens/workspacehub"
	"crude/tui/ui"
	"crude/types/control"
	"crude/types/inspect"

	"github.com/charmbracelet/x/ansi"
)

var shellControlTestSequence atomic.Uint64

func requestShellForTest(t *testing.T, runtime *core.Runtime, shells []remoteJourneyShell, shell remoteJourneyShell, id string, input any, adjust func(*coreprotocol.ControlEnvelope)) control.Result {
	t.Helper()
	port := shell.app.ws.(shellport.ShellControl)
	d, ok := ShellCommandDescriptor(id)
	if !ok && id != "shell.control" {
		t.Fatal(id)
	}
	raw, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	seq := shellControlTestSequence.Add(1)
	e := coreprotocol.ControlEnvelope{Descriptor: d, Request: control.Request{ID: fmt.Sprintf("test-%d", seq), CommandID: id, Target: port.ControlIdentity(), Caller: control.Caller{Kind: control.ExternalCaller, ClientID: "test-controller"}, Input: raw}}
	if adjust != nil {
		adjust(&e)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	type outcome struct {
		result control.Result
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		for {
			result, err := runtime.RequestShellControl(ctx, e.Request.Target.WorkspaceID, *e.Request.Target.Shell, e)
			if err != nil && strings.Contains(err.Error(), "not registered") {
				select {
				case <-ctx.Done():
					done <- outcome{result, err}
					return
				case <-time.After(time.Millisecond):
					continue
				}
			}
			done <- outcome{result, err}
			return
		}
	}()
	var got outcome
	finished := false
	remoteJourneyUntil(t, shells, func() bool {
		select {
		case got = <-done:
			finished = true
		default:
		}
		return finished
	})
	if got.err != nil {
		t.Fatal(got.err)
	}
	return got.result
}

func TestConnectedShellControlWorkspacePanels(t *testing.T) {
	runtime := remoteJourneyRuntime(t, "")
	one := newRemoteJourneyShell(t, runtime, t.TempDir())
	shells := []remoteJourneyShell{one}
	for _, id := range []string{termdock.PanelProblems, "notices", "jobs", termdock.PanelWorkspace, "memory", "board"} {
		result := requestShellForTest(t, runtime, shells, one, "panel.show", map[string]any{"id": id}, nil)
		if result.State != control.Applied || !one.app.terminals.dock.IsOpen() {
			t.Fatalf("panel %s did not apply: %+v", id, result)
		}
		one.app.View()
		if id == "notices" || id == "jobs" || id == "memory" || id == "board" {
			if !one.app.workspacePageShown(workspacehub.Tab(id)) {
				t.Fatal("wrong Workspace page", id)
			}
		} else if one.app.terminals.dock.ActivePanel() != id || one.app.terminals.dock.Panel(id) == nil {
			t.Fatal("no mounted content", id)
		}
	}
	result := requestShellForTest(t, runtime, shells, one, "panel.show", map[string]any{"id": "nonexistent"}, nil)
	if result.State != control.Failed || !one.app.workspacePageShown(workspacehub.TabBoard) {
		t.Fatal("missing panel falsely applied", result)
	}
}

func TestBoardNavigationBeforeFirstReplicaPage(t *testing.T) {
	runtime := remoteJourneyRuntime(t, "")
	one := newRemoteJourneyShell(t, runtime, t.TempDir())
	// No shell messages have been pumped. Complete the control through Update
	// before releasing the real replica publications waiting in the FIFO.
	if _, err := one.app.ws.BoardSnapshot(t.Context(), "", "", 0, 0); err == nil {
		t.Fatal("fixture loaded the Board before navigation")
	}
	port := one.app.ws.(shellport.ShellControl)
	descriptor, _ := ShellCommandDescriptor("panel.show")
	var result control.Result
	_, command := one.app.Update(shellport.ControlRequestMsg{
		Owner: port,
		Envelope: coreprotocol.ControlEnvelope{Descriptor: descriptor, Request: control.Request{
			ID: "cold-board", CommandID: descriptor.ID, Target: port.ControlIdentity(),
			Caller: control.Caller{Kind: control.ExternalCaller, ClientID: "test"},
			Input:  json.RawMessage(`{"id":"board"}`),
		}},
		Reply: func(_ context.Context, got control.Result) error { result = got; return nil },
	})
	// Use a FIFO-free command pump until the navigation receipt arrives.
	entry, _ := liveTestFIFOs.LoadAndDelete(one.app)
	runAppCommand(t, one.app, command)
	liveTestFIFOs.Store(one.app, entry)
	one.app.View()
	if rect, mounted := one.app.rootHost.ScreenRect(boardbrowser.ScreenID); result.State != control.Applied || !mounted || rect.Empty() {
		t.Fatalf("opening the loading Board did not mount and apply: result=%+v rect=%+v", result, rect)
	}
	remoteJourneyUntil(t, []remoteJourneyShell{one}, func() bool {
		return strings.Contains(ansi.Strip(one.app.View().RenderContent()), "No workspace agents or communication yet.")
	})
}

func TestConnectedShellControlExactOwnerAndPaint(t *testing.T) {
	runtime := remoteJourneyRuntime(t, "")
	root := t.TempDir()
	one, two := newRemoteJourneyShell(t, runtime, root), newRemoteJourneyShell(t, runtime, root)
	shells := []remoteJourneyShell{one, two}
	one.app.composer.input.SetInput("private composer should never escape")
	before := one.app.inspectShell()
	if before.Revision != one.app.inspectShell().Revision {
		t.Fatal("unchanged inspection advanced revision")
	}
	result := requestShellForTest(t, runtime, shells, one, "shell.inspect", struct{}{}, nil)
	if result.State != control.Applied || strings.Contains(string(result.Output), "private composer") {
		t.Fatal(result)
	}
	result = requestShellForTest(t, runtime, shells, one, "tree.set_visible", map[string]any{"visible": false}, nil)
	if result.State != control.Applied || one.app.Tree.Visible || !two.app.Tree.Visible {
		t.Fatal("shell-local visibility failed", result)
	}
	one.app.View()
	two.app.View()
	if one.app.computeLayout().SidebarW >= two.app.computeLayout().SidebarW {
		t.Fatal("painted sidebar did not disappear")
	}
	result = requestShellForTest(t, runtime, shells, one, "tree.set_width", map[string]any{"columns": 32, "unexpected": true}, nil)
	if result.State != control.Failed {
		t.Fatal("unknown input accepted", result)
	}
	result = requestShellForTest(t, runtime, shells, one, "tree.set_visible", map[string]any{"visible": true}, func(e *coreprotocol.ControlEnvelope) { e.Request.Preconditions.Revision = &before.Revision })
	if result.State != control.Failed || result.Fault.Code != control.Stale || one.app.Tree.Visible {
		t.Fatal("stale revision mutated shell", result)
	}
	result = requestShellForTest(t, runtime, shells, one, "settings.open", map[string]any{"scope": "application"}, nil)
	if result.State != control.Applied || !strings.Contains(ansi.Strip(one.app.View().RenderContent()), "General") {
		t.Fatal("settings did not paint", result)
	}
	result = requestShellForTest(t, runtime, shells, one, "tree.set_visible", map[string]any{"visible": false}, nil)
	if result.State != control.Applied || one.app.Tree.Visible || one.app.activeSettingsPage() == nil {
		t.Fatal("ordinary Settings blocked shell navigation", result)
	}
}

func TestConnectedShellControlFileMountAndDirtyDecision(t *testing.T) {
	runtime := remoteJourneyRuntime(t, "")
	root := t.TempDir()
	path := filepath.Join(root, "control.txt")
	if err := os.WriteFile(path, []byte("real connected editor content\nsecond line\n"), 0600); err != nil {
		t.Fatal(err)
	}
	one, two := newRemoteJourneyShell(t, runtime, root), newRemoteJourneyShell(t, runtime, root)
	shells := []remoteJourneyShell{one, two}
	result := requestShellForTest(t, runtime, shells, one, "file.open", map[string]any{"path": path, "line": 1, "column": 2}, nil)
	if result.State != control.Applied || len(result.ResourceIDs) != 2 || one.app.EditorState.Editor == nil || two.app.EditorState.Editor.IsOpen() {
		t.Fatal("file receipt is not exact mount", result)
	}
	if !strings.Contains(ansi.Strip(one.app.View().RenderContent()), "real connected editor content") {
		t.Fatal("opened content not painted")
	}
	one.app.EditorState.Editor.InsertRune('X')
	seen := requestShellForTest(t, runtime, shells, one, "shell.inspect", map[string]any{"include_diagnostics": true}, nil)
	var workingSet openFilesInspection
	if seen.State != control.Applied || json.Unmarshal(seen.Output, &workingSet) != nil || len(workingSet.Editors) != 1 ||
		workingSet.Editors[0].DiagnosticEvidence != "not_observed" || !strings.Contains(string(seen.Output), "control.txt") ||
		strings.Contains(string(seen.Output), "real connected editor content") {
		t.Fatalf("exact shell did not expose safe open-file evidence: %s", seen.Output)
	}
	seen = requestShellForTest(t, runtime, shells, two, "shell.inspect", map[string]any{"include_diagnostics": true}, nil)
	if seen.State != control.Applied || strings.Contains(string(seen.Output), "control.txt") {
		t.Fatalf("another shell exposed the original shell's editor: %s", seen.Output)
	}
	tab := one.app.Win.ActiveTab()
	result = requestShellForTest(t, runtime, shells, one, "tab.close", map[string]any{"tab_id": tab.ID}, nil)
	if result.State != control.PendingDecision || one.app.editor.dirtyPromptPath == "" || one.app.Win.IndexOf(tab.ID) < 0 {
		t.Fatal("dirty close falsely succeeded", result)
	}
}

func TestConnectedShellControlDescribeAndExecuteButton(t *testing.T) {
	runtime := remoteJourneyRuntime(t, "")
	one := newRemoteJourneyShell(t, runtime, t.TempDir())
	shells := []remoteJourneyShell{one}
	path := filepath.Join(one.app.ws.RootPath(), "generic.txt")
	if err := os.WriteFile(path, []byte("generic tab content"), 0600); err != nil {
		t.Fatal(err)
	}
	requestShellForTest(t, runtime, shells, one, "file.open", map[string]any{"path": path}, nil)
	tab := one.app.Win.ActiveTab()
	one.app.View()
	page, err := one.app.rootHost.InspectControls(one.app.ws.(shellport.ShellControl).ControlIdentity(), control.PageRequest{Limit: 128})
	if err != nil {
		t.Fatal(err)
	}
	id := ""
	for _, node := range page.Nodes {
		for _, action := range node.Actions {
			if action.ID == "tabs.close" {
				id = node.ID
			}
		}
	}
	if id == "" {
		t.Fatal("real tab strip was not inspectable")
	}
	intent := shellControlIntent{ComponentID: id, Operation: ui.ControlOperation{Verb: "close", ItemID: uiTabID(tab.ID)}}
	result := requestShellForTest(t, runtime, shells, one, "shell.describe_control", intent, nil)
	if result.State != control.Applied {
		t.Fatal(result)
	}
	var described struct {
		Descriptor control.Descriptor `json:"descriptor"`
		Node       control.Node       `json:"node"`
	}
	if err := json.Unmarshal(result.Output, &described); err != nil {
		t.Fatal(err)
	}
	intent.ExpectedAction = described.Descriptor.ID
	result = requestShellForTest(t, runtime, shells, one, "shell.control", intent, func(e *coreprotocol.ControlEnvelope) {
		e.Descriptor = described.Descriptor
		e.Descriptor.ID = "shell.control"
		e.Request.Target.ResourceID = id
		e.Request.Preconditions = control.Preconditions{Revision: &described.Node.Revision, OpenEpoch: &described.Node.OpenEpoch}
	})
	if result.State != control.Applied || one.app.Win.IndexOf(tab.ID) >= 0 {
		t.Fatal("real tab strip Close did not execute", result)
	}
	result = requestShellForTest(t, runtime, shells, one, "shell.control", intent, func(e *coreprotocol.ControlEnvelope) {
		e.Descriptor = described.Descriptor
		e.Descriptor.ID = "shell.control"
		e.Request.Target.ResourceID = id
		e.Request.Preconditions = control.Preconditions{Revision: &described.Node.Revision, OpenEpoch: &described.Node.OpenEpoch}
	})
	if result.State != control.Failed {
		t.Fatal("unmounted control preimage accepted", result)
	}
}

func TestConnectedShellControlContinuesTabInventory(t *testing.T) {
	runtime := remoteJourneyRuntime(t, "http://127.0.0.1:1")
	one := newRemoteJourneyShell(t, runtime, t.TempDir())
	for i := range 145 {
		one.app.Win.OpenTabInactive(fmt.Sprintf("tab-%d", i), "", true)
	}
	var args any = map[string]any{}
	count := 0
	for range 4 {
		out := requestShellForTest(t, runtime, []remoteJourneyShell{one}, one, "shell.inspect", args, nil)
		var page shellInspection
		if out.Fault != nil || json.Unmarshal(out.Output, &page) != nil {
			t.Fatalf("bad page: %v", out.Fault)
		}
		for _, tab := range page.Tabs {
			want, ok := one.app.Win.TabAt(count)
			if !ok || want.ID != tab.ID {
				t.Fatal("tabs skipped or duplicated")
			}
			count++
		}
		if page.Next == nil {
			break
		}
		args = page.Next
	}
	if count != one.app.Win.TabCount() || count < 145 {
		t.Fatalf("read only %d tabs", count)
	}
}

func TestConnectedShellControlOutputStaysInOriginatingWindow(t *testing.T) {
	runtime := remoteJourneyRuntime(t, "")
	root := t.TempDir()
	one, two := newRemoteJourneyShell(t, runtime, root), newRemoteJourneyShell(t, runtime, root)
	shells := []remoteJourneyShell{one, two}
	port := one.app.ws.(shellport.ShellControl)
	d, _ := ShellCommandDescriptor("shell.inspect")
	var first control.Result
	msg := shellport.ControlRequestMsg{Owner: port, Envelope: coreprotocol.ControlEnvelope{Descriptor: d, Request: control.Request{ID: "shell-large", CommandID: d.ID, Target: port.ControlIdentity(), Caller: control.Caller{Kind: control.ExternalCaller, ClientID: "test-controller"}}}, Reply: func(_ context.Context, r control.Result) error { first = r; return nil }}
	payload, _ := json.Marshal(strings.Repeat("sample", 15000))
	one.app.replyShellControl(msg, control.Result{State: control.Applied, Output: payload})()
	var page inspect.Page
	if first.State != control.Applied || json.Unmarshal(first.Output, &page) != nil || page.Next == nil || page.View != control.ShellOutput {
		t.Fatal("no usable shell continuation")
	}
	args := map[string]any{"page": page.Next}
	if wrong := requestShellForTest(t, runtime, shells, two, control.ShellOutput, args, nil); wrong.Fault == nil || len(wrong.Output) > 0 {
		t.Fatal("peer read private output")
	}
	next := requestShellForTest(t, runtime, shells, one, control.ShellOutput, args, nil)
	var second inspect.Page
	if next.Fault != nil || json.Unmarshal(next.Output, &second) != nil || second.Offset != page.Returned || second.SnapshotID != page.SnapshotID {
		t.Fatalf("bad continuation: %v", next.Fault)
	}
}
