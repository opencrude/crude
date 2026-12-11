package core

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"crude/workspace/terminalruntime"

	"crude/core/coreprotocol"
	"crude/internal/terminalvt"
	"crude/types/setting"
	"crude/workspace"
)

// Terminals share no state with documents, files or language servers. A slow
// document effect (a large open, a save waiting on a disk lease) must not hold
// a terminal's creation, keystrokes or redraw reads behind it.
func TestTerminalOperationsDoNotWaitBehindDocumentLane(t *testing.T) {
	setCoreTestHome(t, t.TempDir())
	root := t.TempDir()
	r, err := New(func(root string) (*workspace.Workspace, error) {
		return workspace.NewWorkspace(root, "", "tester", setting.Settings{}, coreTestLogger{}), nil
	}, filepath.Join(t.TempDir(), "receipts.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	c, ws := resourceConnection(t, r, root, "terminal-lane")
	actors := r.actors()
	if len(actors) != 1 {
		t.Fatalf("actors = %d", len(actors))
	}
	release := make(chan struct{})
	if !actors[0].resourceLane.Submit(func(context.Context) { <-release }) {
		t.Fatal("could not occupy the document lane")
	}
	defer close(release)

	call := func(id, method string, value, out any) {
		t.Helper()
		raw, err := testPayload(value)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		result := c.Call(ctx, coreprotocol.Request{ID: id, Owner: c.Owner, WorkspaceID: ws, Method: method, Payload: raw})
		if result.Error != nil {
			t.Fatalf("%s waited behind unrelated document work: %v", method, result.Error)
		}
		if out != nil {
			if err := testDecode(result.Payload, out); err != nil {
				t.Fatal(err)
			}
		}
	}
	opts := terminalruntime.CreateOptions{Command: "/bin/sh", Args: []string{"-c", "stty -echo; printf READY; cat"}, Cols: 40, Rows: 4}
	if runtime.GOOS == "windows" {
		// A long Windows fixture CWD wraps the prompt across more than four
		// rows, hiding READY above the active grid before the first read.
		opts = terminalruntime.CreateOptions{Command: "cmd.exe", Args: []string{"/d", "/q", "/k", "prompt $G&echo READY"}, Cols: 40, Rows: 4}
	}
	var info terminalruntime.Info
	call("create", coreprotocol.TerminalCreate, opts, &info)
	var lease terminalruntime.Lease
	call("control", coreprotocol.TerminalControl, coreprotocol.TerminalIDRequest{ID: info.ID}, &lease)
	reads := 0
	waitFor := func(want string) {
		t.Helper()
		deadline := time.Now().Add(20 * time.Second)
		for {
			reads++
			var p terminalruntime.Projection
			call(fmt.Sprintf("rows-%d", reads), coreprotocol.TerminalRows, coreprotocol.TerminalRowsRequest{ID: info.ID, Start: -1, Count: 4}, &p)
			if strings.Contains(projectionText(p), want) {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("terminal never showed %q: %q", want, projectionText(p))
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	waitFor("READY")
	// Dispatch admits the wait before any input. A wait on the terminal effect
	// lane would prevent the only input that can produce the match.
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	waitRequest := terminalruntime.OutputWait{IDs: []string{info.ID}, After: map[string]uint64{info.ID: 0}, Text: "zzmark", TimeoutMS: 2000}
	raw, err := testPayload(waitRequest)
	if err != nil {
		t.Fatal(err)
	}
	waiting := c.Dispatch(ctx, coreprotocol.Request{ID: "wait-output", Owner: c.Owner, WorkspaceID: ws, Method: coreprotocol.TerminalWait, Payload: raw})
	input := "zzmark"
	if runtime.GOOS == "windows" {
		// Print a short successful result rather than a long error that scrolls
		// the typed marker out of this deliberately four-row terminal.
		input = "echo zzmark"
	}
	for i, ch := range input {
		call(fmt.Sprintf("key-%d", i), coreprotocol.TerminalInput, coreprotocol.TerminalInputRequest{Lease: lease, Kind: "key", Key: terminalvt.Key{Code: ch, Text: string(ch)}}, nil)
	}
	call("enter", coreprotocol.TerminalInput, coreprotocol.TerminalInputRequest{Lease: lease, Kind: "key", Key: terminalvt.Key{Code: terminalvt.KeyEnter}}, nil)
	select {
	case got := <-waiting:
		if got.Error != nil {
			t.Fatal(got.Error)
		}
		var event terminalruntime.OutputEvent
		if err := testDecode(got.Payload, &event); err != nil || event.Kind != "match" {
			t.Fatalf("wait blocked its input: %+v %v", event, err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	waitFor("zzmark")
	call("close", coreprotocol.TerminalClose, coreprotocol.TerminalIDRequest{ID: info.ID}, nil)
}
