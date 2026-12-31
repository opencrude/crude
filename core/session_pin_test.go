package core

import (
	"encoding/json"
	"testing"

	"crude/core/coreclient"
	"crude/core/coreprotocol"
	"crude/types/control"
	"crude/workspace"
)

func TestSessionPinControlReceiptAndRegistry(t *testing.T) {
	r := newInvocationRuntime(t)
	t.Cleanup(func() { r.Close() })
	c := controlWireClient(t, r, "pin-control")
	ctx := t.Context()
	var attach coreprotocol.AttachResult
	if err := c.Call(ctx, "", coreprotocol.Attach, &coreprotocol.AttachRequest{Root: t.TempDir()}, &attach); err != nil {
		t.Fatal(err)
	}
	ws := attach.WorkspaceID
	if err := c.Call(ctx, ws, coreprotocol.ControlClientRegister, &coreprotocol.ControlClientGrant{Effects: []control.Effect{control.Read, control.Write}}, nil); err != nil {
		t.Fatal(err)
	}
	var root workspace.NewSessionResult
	if err := c.Call(ctx, ws, coreprotocol.NewSession, &coreprotocol.InvocationSessionRequest{}, &root); err != nil || root.SessionID == "" {
		t.Fatal(root, err)
	}
	id := root.SessionID
	execute := func(request, command string, args any) control.Result {
		t.Helper()
		in := control.Request{ID: request, CommandID: command, Input: controlJSON(args)}
		var result control.Result
		if _, err := c.CallWith(ctx, ws, coreprotocol.ControlExecute, &in, &result, coreclient.CallOptions{ID: request}); err != nil {
			t.Fatal(err)
		}
		return result
	}
	check := func(request string, pinned bool) {
		t.Helper()
		result := execute(request, "session.list", struct{}{})
		var list coreprotocol.SessionRegistry
		if result.Fault != nil || json.Unmarshal(result.Output, &list) != nil || len(list) != 1 || list[0].ID != id || list[0].Pinned != pinned {
			t.Fatalf("want pinned %t: %+v %s", pinned, result.Fault, result.Output)
		}
	}
	pin := func(request string, pinned bool) {
		t.Helper()
		result := execute(request, "session.pin", map[string]any{"session_id": id, "pinned": pinned})
		if result.State != control.Committed || len(result.ResourceIDs) != 1 || result.ResourceIDs[0] != id {
			t.Fatalf("pin: %+v", result)
		}
	}
	pin("pin-on", true)
	check("show-on", true)
	pin("pin-off", false)
	check("show-off", false)
	pin("pin-on", true)
	check("after-replay", false)
	if result := execute("absent", "session.pin", map[string]any{"session_id": "missing", "pinned": true}); result.Fault == nil {
		t.Fatal("accepted missing session")
	}
}
