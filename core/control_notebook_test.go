package core

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"crude/core/coreclient"
	"crude/core/coreprotocol"
	"crude/types/control"
	"crude/workspace/document"
	"crude/workspace/kernelruntime"
)

func TestNotebookControlSharesRevisionsOutputsAndAuthorUndo(t *testing.T) {
	runtime, root := sharedDocumentRuntime(t)
	path := filepath.Join(root, "demo.ipynb")
	original := `{"nbformat":4,"nbformat_minor":5,"metadata":{"custom":42},"cells":[{"id":"a","cell_type":"code","metadata":{},"source":["print(1)"],"execution_count":1,"outputs":[{"output_type":"display_data","metadata":{},"data":{"text/plain":"one","application/custom+json":{"x":7}}}]},{"id":"b","cell_type":"markdown","metadata":{},"source":"notes"}]}`
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	type client func(string, any) control.Result
	connect := func(name string) client {
		c := controlWireClient(t, runtime, name)
		var a coreprotocol.AttachResult
		if err := c.Call(t.Context(), "", coreprotocol.Attach, &coreprotocol.AttachRequest{Root: root}, &a); err != nil {
			t.Fatal(err)
		}
		if err := c.Call(t.Context(), a.WorkspaceID, coreprotocol.ControlClientRegister, &coreprotocol.ControlClientGrant{Effects: []control.Effect{control.Read, control.Write}}, nil); err != nil {
			t.Fatal(err)
		}
		seq := 0
		return func(command string, in any) control.Result {
			t.Helper()
			seq++
			data, _ := json.Marshal(in)
			req := control.Request{ID: fmt.Sprintf("%s-%d", name, seq), CommandID: command, Input: data}
			var out control.Result
			if _, err := c.CallWith(t.Context(), a.WorkspaceID, coreprotocol.ControlExecute, &req, &out, coreclient.CallOptions{ID: req.ID}); err != nil {
				t.Fatal(err)
			}
			return out
		}
	}
	one, two := connect("writer-a"), connect("writer-b")
	check := func(r control.Result) json.RawMessage {
		t.Helper()
		if r.Fault != nil || r.State != control.Committed {
			t.Fatalf("control: %s %+v", r.State, r.Fault)
		}
		return r.Output
	}
	var snap document.Snapshot
	for _, call := range []client{one, two} {
		if err := json.Unmarshal(check(call("document.open", map[string]any{"path": path})), &snap); err != nil {
			t.Fatal(err)
		}
	}
	id, rev := snap.ID, snap.Revision
	page := check(one("notebook.inspect", map[string]any{"id": id, "limit": 1}))
	if !strings.Contains(string(page), `"next":1`) || strings.Contains(string(page), "notes") {
		t.Fatal(string(page))
	}
	read := func(rev uint64) string {
		return string(check(two("notebook.read", map[string]any{"id": id, "revision": rev, "cell": "a", "output": 0, "mime": "application/custom+json"})))
	}
	if !strings.Contains(read(rev), `\"x\":7`) {
		t.Fatal("custom output lost")
	}
	edit := map[string]any{"id": id, "revision": rev, "cell": "a", "action": "replace", "source": "print(2)"}
	check(one("notebook.edit", edit))
	edit["source"] = "print(3)"
	if got := two("notebook.edit", edit); got.Fault == nil || got.Fault.Code != control.Stale {
		t.Fatalf("stale agent replaced newer work: %+v", got)
	}
	if !strings.Contains(read(rev+1), `\"x\":7`) {
		t.Fatal("edit removed custom output")
	}
	if got := string(check(two("notebook.read", map[string]any{"id": id, "revision": rev + 1, "cell": "a"}))); !strings.Contains(got, "print(2)") {
		t.Fatal(got)
	}
	check(one("document.undo", map[string]any{"id": id, "revision": rev + 1}))
	if err := json.Unmarshal(check(two("document.read", map[string]any{"id": id})), &snap); err != nil || string(snap.Text) != original {
		t.Fatalf("undo did not restore original bytes: %v", err)
	}
}

func TestNotebookControlEventsKeepCursorWithoutSecrets(t *testing.T) {
	page := kernelruntime.EventsPage{Info: kernelruntime.Info{Generation: 2, Pending: &kernelruntime.InputRequest{Prompt: "private", Password: true}}, Next: 12, Truncated: true, Events: []kernelruntime.Event{
		{Generation: 1, Seq: 11, CellID: "obsolete"}, {Generation: 2, Seq: 12, CellID: "active", RunID: "request", MsgType: "input_request", Content: json.RawMessage(`{"value":"private"}`)},
	}}
	data, err := json.Marshal(notebookEvents(page))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"next":12`, `"truncated":true`, `"cell":"active"`} {
		if !strings.Contains(string(data), want) {
			t.Fatal(string(data))
		}
	}
	if strings.Contains(string(data), "private") || strings.Contains(string(data), "obsolete") {
		t.Fatal("leaked prompt or retired event")
	}
}
