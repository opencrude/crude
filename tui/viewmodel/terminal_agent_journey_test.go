package viewmodel

import (
	"encoding/json"
	"fmt"
	"runtime"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/core/wiretest"
	"crude/types/control"
	"crude/types/setting"
	"crude/workspace"
	"crude/workspace/terminalruntime"
)

func TestConnectedMountedTerminalHandoffAndCommandResults(t *testing.T) {
	shell := setting.Terminal{Shell: setting.TerminalShellCustom, Command: "/bin/sh", Args: []string{"-i"}, LoginShell: "off"}
	if runtime.GOOS == "windows" {
		shell.Command = "cmd.exe"
		shell.Args = []string{"/d", "/q", "/k", "prompt $G"}
	}
	rt := remoteJourneyRuntime(t, "", func(ws *workspace.Workspace) {
		defaults := ws.AppDefaults()
		defaults.Terminal = shell
		ws.SetAppDefaults(defaults)
	})
	root := t.TempDir()
	mounted := newRemoteJourneyShell(t, rt, root)
	shells := []remoteJourneyShell{mounted}
	target := mounted.app.ws.(shellport.ShellControl).ControlIdentity()
	opened := requestShellForTest(t, rt, shells, mounted, "terminal.open", struct{}{}, nil)
	if opened.State != control.Applied || len(opened.ResourceIDs) != 1 {
		t.Fatalf("open receipt: %+v", opened)
	}
	id := opened.ResourceIDs[0]
	initial := mounted.app.terminals.leases[id]
	if !mounted.app.terminals.dock.Contains(id) || initial.Generation == 0 {
		t.Fatal("the opened terminal must be visible and controlled by the window")
	}
	controller, err := rt.Connect("terminal-handoff-client")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(controller.Close)
	n := 0
	call := func(method string, input any) coreprotocol.Response {
		t.Helper()
		n++
		payload, err := wiretest.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		got := controller.Call(t.Context(), coreprotocol.Request{ID: fmt.Sprintf("handoff-%d", n), Owner: controller.Owner, WorkspaceID: target.WorkspaceID, Method: method, Payload: payload})
		if got.Error != nil {
			t.Fatalf("%s: %v", method, got.Error)
		}
		return got
	}
	call(coreprotocol.Attach, &coreprotocol.AttachRequest{Root: root})
	call(coreprotocol.ControlClientRegister, coreprotocol.ControlClientGrant{Effects: []control.Effect{control.Read, control.Write, control.Execute}})
	act := func(command string, input any, out any) control.Result {
		t.Helper()
		raw, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		resource := id
		if command == "terminal.list" {
			resource = ""
		}
		reply := call(coreprotocol.ControlExecute, control.Request{ID: fmt.Sprintf("handoff-%d", n+1), CommandID: command, Target: control.Target{WorkspaceID: target.WorkspaceID, ResourceID: resource}, Input: raw})
		var result control.Result
		if err := coreprotocol.Decode(reply.Payload, &result); err != nil {
			t.Fatal(err)
		}
		if out != nil {
			if result.State != control.Committed {
				t.Fatalf("%s: %+v", command, result)
			}
			if err := json.Unmarshal(result.Output, out); err != nil {
				t.Fatal(err)
			}
		}
		return result
	}
	// Replay the retained ordering: mount, read the live screen and inventory,
	// then attempt to acquire control of the same visible terminal.
	var screenBefore struct{ Info terminalruntime.Info }
	act("terminal.rows", coreprotocol.TerminalRowsRequest{ID: id, Start: -1, Count: 20}, &screenBefore)
	var inventory []terminalruntime.Info
	act("terminal.list", struct{}{}, &inventory)
	if screenBefore.Info.ID != id || !screenBefore.Info.Alive || len(inventory) != 1 || inventory[0].ID != id {
		t.Fatalf("mounted terminal disagrees with its live reads: %+v %+v", screenBefore, inventory)
	}
	conflict := act("terminal.control", coreprotocol.TerminalIDRequest{ID: id}, nil)
	if conflict.State != control.Failed || conflict.Fault == nil || !strings.Contains(conflict.Fault.Message, "Another window or agent") {
		t.Fatalf("claim did not report the actual holder conflict: %+v", conflict)
	}
	var lease terminalruntime.Lease
	act("terminal.control", coreprotocol.TerminalIDRequest{ID: id, TakeOver: true}, &lease)
	if lease.TerminalID != id || lease.Generation <= initial.Generation || lease.Owner == initial.Owner {
		t.Fatalf("takeover did not transfer exact terminal: %+v -> %+v", initial, lease)
	}
	var output terminalruntime.OutputPage
	act("terminal.output", terminalruntime.OutputQuery{ID: id}, &output)
	after := output.Latest
	// The command-line text must not contain the expected output marker.
	// ConPTY may prefix the output with cursor controls instead of a newline.
	for _, suffix := range []string{"FIRST", "SECOND"} {
		word := "CRUDE_HANDOFF_" + suffix
		command := "printf '%s%s\\n' CRUDE_HANDOFF_ " + suffix
		if runtime.GOOS == "windows" {
			command = "echo CRUDE_HANDOFF_^" + suffix
		}
		var accepted struct{}
		act("terminal.input", coreprotocol.TerminalInputRequest{Lease: lease, Kind: "text", Text: command + "\r"}, &accepted)
		var match terminalruntime.OutputEvent
		act("terminal.wait", terminalruntime.OutputWait{IDs: []string{id}, After: map[string]uint64{id: after}, Text: word, TimeoutMS: 8000}, &match)
		if match.ID != id || match.Kind != "match" || match.Sequence <= after {
			var evidence terminalruntime.OutputPage
			act("terminal.output", terminalruntime.OutputQuery{ID: id, After: &after}, &evidence)
			t.Fatalf("command did not produce %s: %+v; PTY: %+v", word, match, evidence.Chunks)
		}
		after = match.Sequence
	}
	var released struct{}
	act("terminal.release", lease, &released)
	if stale := act("terminal.input", coreprotocol.TerminalInputRequest{Lease: lease, Kind: "text", Text: "stale"}, nil); stale.State != control.Failed {
		t.Fatal("released controller retained input authority")
	}
	// The viewer must learn of the released lease without probe keystrokes.
	remoteJourneyUntil(t, shells, func() bool { return mounted.app.terminals.leases[id].Generation == 0 })
	// A user returning to the terminal clicks its content, not the dock tabs.
	mounted.app.View()
	screen := mounted.app.terminals.screens[id]
	rect, shown := mounted.app.rootHost.ScreenRect(screen.ID())
	if !shown || rect.Empty() {
		t.Fatal("released terminal is no longer visible")
	}
	rowJourneyClick(t, mounted.app, rect.X+1, rect.Y+1, tea.MouseLeft)
	if !mounted.app.terminalOwnsKeys() || mounted.app.rootHost.Focused() != screen.ID() {
		t.Fatalf("terminal click did not focus input: %q", mounted.app.rootHost.Focused())
	}
	command := "printf '%s%s\\n' CRUDE_RETURNED_ USER"
	if runtime.GOOS == "windows" {
		command = "echo CRUDE_RETURNED_^USER"
	}
	typeTerminalText(t, mounted, command+"\r")
	remoteJourneyUntil(t, shells, func() bool {
		return mounted.app.terminals.leases[id].Generation > lease.Generation && strings.Contains(paintedText(mounted.app), "CRUDE_RETURNED_USER")
	})
	command = "printf '%s%s\\n' CRUDE_FINAL_ OUTPUT; exit"
	if runtime.GOOS == "windows" {
		command = "echo CRUDE_FINAL_^OUTPUT&exit"
	}
	// The agent ends the shell, so its last output stays readable.
	act("terminal.control", coreprotocol.TerminalIDRequest{ID: id, TakeOver: true}, &lease)
	var ended struct{}
	act("terminal.input", coreprotocol.TerminalInputRequest{Lease: lease, Kind: "text", Text: command + "\r"}, &ended)
	remoteJourneyUntil(t, shells, func() bool {
		info, retained := mounted.app.termMgr().Get(id)
		view := mounted.app.terminals.screens[id]
		return retained && !info.Alive && view != nil && view.Exited()
	})
	if !mounted.app.terminals.dock.Contains(id) || screen.PasteAllowed() {
		t.Fatal("exited terminal did not stay visible as a read-only transcript")
	}
	var finished terminalruntime.OutputEvent
	act("terminal.wait", terminalruntime.OutputWait{IDs: []string{id}, Exit: true, TimeoutMS: 2000}, &finished)
	if finished.Kind != "exit" || finished.ID != id || finished.ExitCode != 0 {
		t.Fatalf("exit was not readable on the original terminal: %+v", finished)
	}
	var retainedText strings.Builder
	for after < finished.Sequence {
		var page terminalruntime.OutputPage
		act("terminal.output", terminalruntime.OutputQuery{ID: id, After: &after}, &page)
		if page.Gap || page.Next <= after || page.Latest != finished.Sequence {
			t.Fatalf("output did not reach the retained exit: cursor %d, exit %+v, page %+v", after, finished, page)
		}
		for _, chunk := range page.Chunks {
			if chunk.Bytes != nil {
				retainedText.Write(chunk.Bytes)
			} else {
				retainedText.WriteString(chunk.Text)
			}
		}
		after = page.Next
	}
	if !strings.Contains(retainedText.String(), "CRUDE_FINAL_OUTPUT") {
		t.Fatalf("final output was lost after exit: %q", retainedText.String())
	}
}
