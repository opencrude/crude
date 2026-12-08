package core

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"crude/workspace/terminalruntime"

	"crude/core/coreprotocol"
	"crude/types/control"
)

func TestControlCatalogNestedDTOProperties(t *testing.T) {
	for id, dto := range map[string]any{"terminal.create": terminalruntime.CreateOptions{}, "terminal.input": coreprotocol.TerminalInputRequest{}, "files.search": coreprotocol.FileSearchRequest{}, "git.review": coreprotocol.GitCompareRequest{}, "git.stage_reviewed": coreprotocol.GitStageReviewedRequest{}, "git.discard_reviewed": coreprotocol.DiscardGitReviewedRequest{}, "history.plan": coreprotocol.HistoryPlanRequest{}, "history.apply": coreprotocol.HistoryApplyRequest{}} {
		d, ok := control.Lookup(id)
		if !ok {
			t.Fatal(id)
		}
		var got map[string]any
		if err := json.Unmarshal(d.Input.Document, &got); err != nil {
			t.Fatal(err)
		}
		want := control.StructSchema(reflect.TypeOf(dto))
		switch id {
		case "git.review", "git.stage_reviewed", "git.discard_reviewed":
			// These commands bind the checkout through the control target. Only
			// the connected shell RPC accepts a repository in the request body.
			delete(want["properties"].(map[string]any), "repository")
		}
		var check func(map[string]any, map[string]any)
		check = func(g, w map[string]any) {
			t.Helper()
			gp, _ := g["properties"].(map[string]any)
			wp, _ := w["properties"].(map[string]any)
			if len(gp) != len(wp) {
				t.Fatalf("%s properties differ: %v / %v", id, gp, wp)
			}
			for name, raw := range wp {
				gg, exists := gp[name].(map[string]any)
				if !exists {
					t.Fatalf("%s missing %s", id, name)
				}
				ww := raw.(map[string]any)
				if ww["type"] == "object" {
					check(gg, ww)
				}
				if ww["type"] == "array" {
					check(gg["items"].(map[string]any), ww["items"].(map[string]any))
				}
			}
		}
		check(got, want)
	}
}

func TestControlPublicationFailurePreservesCommittedEvidence(t *testing.T) {
	in := control.Request{ID: "publication"}
	mutations, publications := 0, 0
	run, apply, _ := wrapControlOperation(in, func(context.Context) coreprotocol.Response {
		mutations++
		return coreprotocol.Response{ID: in.ID, Value: struct {
			ID string `json:"id"`
		}{"created-file"}}
	}, func(coreprotocol.Response) error { publications++; return errors.New("replica failed") })
	result := run(context.Background())
	result.ResourceIDs = []string{"created-file"}
	result = apply(result)
	if result.State != control.Partial || result.Fault == nil || result.Fault.Code != control.OperationFailed || len(result.Output) == 0 || len(result.ResourceIDs) != 1 {
		t.Fatalf("lost committed effect: %#v", result)
	}
	apply(result)
	run(context.Background())
	if mutations != 1 || publications != 1 {
		t.Fatal("publication failure replayed effects")
	}
}

func TestControlDomainFailsClosedBeforeOwnerEffects(t *testing.T) {
	a := &actor{}
	for _, in := range []control.Request{
		{ID: "missing-owner", CommandID: "document.edit", Input: json.RawMessage(`{"id":"one","revision":3,"edits":[]}`)},
		{ID: "wrong-resource", CommandID: "document.edit", Target: control.Target{ResourceID: "two"}, Input: json.RawMessage(`{"id":"one","revision":3,"edits":[]}`)},
	} {
		owner := coreprotocol.Owner{ClientID: "trusted", Epoch: 1}
		if in.ID == "missing-owner" {
			owner = coreprotocol.Owner{}
		}
		run, _, handled := a.prepareControlDomain(in, owner)
		if !handled {
			t.Fatal("missing route")
		}
		got := run(context.Background())
		if got.State != control.Failed || got.Fault.Code != control.Invalid || got.OperationID != in.ID {
			t.Fatalf("unsafe admission: %#v", got)
		}
	}
	if _, _, handled := a.prepareControlDomain(control.Request{CommandID: "core.call"}, coreprotocol.Owner{}); handled {
		t.Fatal("arbitrary RPC dispatched")
	}
}

// An agent takes input control from the window that mounted a terminal, types
// a line and reads the screen back as text in one bounded result.
func TestControlTerminalTakesControlTypesTextAndReadsLines(t *testing.T) {
	a := controlExecutionFixture(t)
	agent := coreprotocol.Owner{ClientID: "agent:test", Epoch: 1}
	call := func(command string, input any) control.Result {
		t.Helper()
		raw, _ := json.Marshal(input)
		run, _, ok := a.prepareControlDomain(control.Request{ID: command, CommandID: command, Input: raw}, agent)
		if !ok {
			t.Fatalf("%s is not a domain command", command)
		}
		return run(t.Context())
	}
	decode := func(r control.Result, v any) {
		t.Helper()
		if r.State != control.Committed {
			t.Fatalf("control failed: %+v", r.Fault)
		}
		if err := json.Unmarshal(r.Output, v); err != nil {
			t.Fatal(err)
		}
	}
	var info terminalruntime.Info
	decode(call("terminal.create", terminalruntime.CreateOptions{Command: "/bin/sh", Args: []string{"-c", "cat"}, Cols: 40, Rows: 6}), &info)
	if _, err := a.ws.Terminals.Acquire(info.ID, terminalruntime.Controller{ClientID: "window", Epoch: 1}); err != nil {
		t.Fatal(err)
	}
	if r := call("terminal.control", map[string]any{"id": info.ID}); r.State != control.Failed {
		t.Fatal("a plain claim took control from the window")
	}
	var lease terminalruntime.Lease
	decode(call("terminal.control", map[string]any{"id": info.ID, "take_over": true}), &lease)
	if r := call("terminal.input", map[string]any{"lease": lease, "kind": "data", "data": []byte("x")}); r.State != control.Failed ||
		!strings.Contains(r.Fault.Message, "use text, key, paste") {
		t.Fatalf("an unknown kind did not name the valid kinds: %+v", r.Fault)
	}
	decode(call("terminal.input", map[string]any{"lease": lease, "kind": "text", "data": []byte("TYPED_LINE\r")}), &struct{}{})
	deadline := time.Now().Add(10 * time.Second)
	for {
		r := call("terminal.rows", map[string]any{"id": info.ID, "start": -1, "count": 6})
		var screen struct {
			Lines []string
			Rows  int
		}
		decode(r, &screen)
		if strings.Contains(string(r.Output), `"Cells"`) || len(r.Output) > 2048 || screen.Rows != 6 {
			t.Fatalf("terminal.rows is not a compact text screen (%d bytes): %s", len(r.Output), r.Output)
		}
		if slices.Contains(screen.Lines, "TYPED_LINE") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("typed text never reached the screen: %q", screen.Lines)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
