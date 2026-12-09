package core

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crude/core/internal/filewatch"

	"crude/core/coreclient"
	"crude/core/coreprotocol"
	"crude/text/textencoding"
	"crude/types/control"
	"crude/workspace/document"
)

func TestControlDocumentReadNeedsReturnedIdentity(t *testing.T) {
	r, root := sharedDocumentRuntime(t)
	path := filepath.Join(root, "saved")
	if err := os.WriteFile(path, []byte("on disk"), 0600); err != nil {
		t.Fatal(err)
	}
	c := controlWireClient(t, r, "document-read")
	var attached coreprotocol.AttachResult
	if err := c.Call(t.Context(), "", coreprotocol.Attach, &coreprotocol.AttachRequest{Root: root}, &attached); err != nil {
		t.Fatal(err)
	}
	if err := c.Call(t.Context(), attached.WorkspaceID, coreprotocol.ControlClientRegister, &coreprotocol.ControlClientGrant{Effects: []control.Effect{control.Read}}, nil); err != nil {
		t.Fatal(err)
	}
	reads := 0
	read := func(id string) control.Result {
		t.Helper()
		raw, _ := json.Marshal(coreprotocol.DocumentReadRequest{ID: id})
		var out control.Result
		reads++
		req := control.Request{ID: fmt.Sprintf("read-%d", reads), CommandID: "document.read", Input: raw}
		if _, err := c.CallWith(t.Context(), attached.WorkspaceID, coreprotocol.ControlExecute, &req, &out, coreclient.CallOptions{ID: req.ID}); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if out := read(path); out.Fault == nil || out.Fault.Code == control.Denied || !strings.Contains(out.Fault.Message, "document ID") || strings.Contains(out.Fault.Message, "file does not exist") {
		t.Fatalf("unknown document ID misreported disk absence or permission denial: %+v", out)
	}
	var opened document.Snapshot
	raw, _ := json.Marshal(coreprotocol.DocumentOpenRequest{Path: path})
	var out control.Result
	req := control.Request{ID: "open", CommandID: "document.open", Input: raw}
	if _, err := c.CallWith(t.Context(), attached.WorkspaceID, coreprotocol.ControlExecute, &req, &out, coreclient.CallOptions{ID: req.ID}); err != nil || out.Fault != nil {
		t.Fatalf("open: %+v %v", out, err)
	}
	if err := json.Unmarshal(out.Output, &opened); err != nil {
		t.Fatal(err)
	}
	out = read(opened.ID)
	if out.Fault != nil {
		t.Fatalf("returned identity unreadable: %+v", out)
	}
	var got document.Snapshot
	if err := json.Unmarshal(out.Output, &got); err != nil || string(got.Text) != "on disk" {
		t.Fatalf("read: %+v %v", got, err)
	}
}

func TestControlUnnamedEncodingJourney(t *testing.T) {
	r, root := sharedDocumentRuntime(t)
	c := controlWireClient(t, r, "encoding-control")
	var attached coreprotocol.AttachResult
	if err := c.Call(t.Context(), "", coreprotocol.Attach, &coreprotocol.AttachRequest{Root: root}, &attached); err != nil {
		t.Fatal(err)
	}
	if err := c.Call(t.Context(), attached.WorkspaceID, coreprotocol.ControlClientRegister, &coreprotocol.ControlClientGrant{Effects: []control.Effect{control.Read, control.Write}}, nil); err != nil {
		t.Fatal(err)
	}
	call := func(id, command, resource string, input any, output any) control.Result {
		t.Helper()
		raw, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		req := control.Request{ID: id, CommandID: command, Target: control.Target{ResourceID: resource}, Input: raw}
		var out control.Result
		if _, err := c.CallWith(t.Context(), attached.WorkspaceID, coreprotocol.ControlExecute, &req, &out, coreclient.CallOptions{ID: id}); err != nil {
			t.Fatal(err)
		}
		if out.Fault != nil {
			t.Fatalf("%s: %+v", command, out)
		}
		if output != nil {
			if err := json.Unmarshal(out.Output, output); err != nil {
				t.Fatalf("%s: %v", command, err)
			}
		}
		return out
	}
	call("preference", "settings.set", "", map[string]any{"scope": "workspace", "path": "editor.new_file_encoding", "value": "utf-16-le"}, nil)
	var draft document.Snapshot
	call("new", "document.new", "", struct{}{}, &draft)
	if draft.Path != "" || draft.Dirty || draft.Encoding != textencoding.UTF16LE {
		t.Fatalf("default was not applied to the unnamed document: %+v", draft)
	}
	var edit document.Receipt
	call("edit", "document.edit", draft.ID, coreprotocol.DocumentEditRequest{ID: draft.ID, Revision: draft.Revision, Edits: []document.Edit{{Text: "café 😀\r\n"}}}, &edit)
	var saved document.Snapshot
	call("save", "document.save_untitled", draft.ID, coreprotocol.DocumentSaveUntitledRequest{ID: draft.ID, Revision: edit.Revision, Directory: root, Name: "new.txt", Encoding: draft.Encoding}, &saved)
	encoding := textencoding.UTF8BOM
	result := call("convert", "document.save", draft.ID, coreprotocol.DocumentRevisionRequest{ID: draft.ID, Revision: saved.Revision, Encoding: &encoding}, &saved)
	if result.State != control.Committed || saved.ID != draft.ID || saved.Encoding != encoding || saved.Dirty {
		t.Fatalf("conversion not committed: %+v %+v", result, saved)
	}
	want := []byte("\xef\xbb\xbfcafé 😀\r\n")
	actual, err := os.ReadFile(filepath.Join(root, "new.txt"))
	if err != nil || !bytes.Equal(actual, want) {
		t.Fatalf("control saved wrong bytes: %x, %v", actual, err)
	}
	call("reload", "document.reload", draft.ID, coreprotocol.DocumentRevisionRequest{ID: draft.ID, Revision: saved.Revision}, &saved)
	if saved.Encoding != encoding || string(saved.Text) != "café 😀\r\n" {
		t.Fatal("reload changed the text or encoding")
	}
}

func TestEncodingConversionWaitsForDeliveredFirstSave(t *testing.T) {
	r, root := sharedDocumentRuntime(t)
	wire := newResourceWire(t, r, "first-save-observation")
	var attached coreprotocol.AttachResult
	wire.call(t, "", coreprotocol.Attach, &coreprotocol.AttachRequest{Root: root}, &attached)
	ws := attached.WorkspaceID
	a, err := r.workspaceForEntry(t.Context(), ws, root, false)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "first.txt")
	// Hold only delivery of the native create. The writer, review, file
	// observer and subsequent encoding request are the real core services.
	a.fileWatch.Close()
	created, release := make(chan struct{}, 1), make(chan struct{})
	w, err := startCoreFileWatch(root, nil, func(ctx context.Context, name string, kind int) {
		if filewatch.PathKey(name) == filewatch.PathKey(path) && kind == 1 {
			select {
			case created <- struct{}{}:
			default:
			}
			select {
			case <-release:
			case <-ctx.Done():
				return
			}
		}
		a.notifyProjectFiles(ctx, []filewatch.Change{{Path: name, Kind: kind}})
	}, func(reliable bool) {
		a.ws.LSPMgr.SetProjectWatchReliable(reliable)
		a.firstSaves.SetCoverage(reliable)
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.inspect(t.Context(), func() { a.fileWatch = w }); err != nil {
		w.Close()
		t.Fatal(err)
	}
	<-w.Ready()
	var draft, saved document.Snapshot
	wire.call(t, ws, coreprotocol.DocumentCreateUntitled, &coreprotocol.DocumentCreateUntitledRequest{}, &draft)
	var edit document.Receipt
	wire.call(t, ws, coreprotocol.DocumentEdit, &coreprotocol.DocumentEditRequest{
		ID: draft.ID, Revision: draft.Revision, Edits: []document.Edit{{Text: "é"}},
	}, &edit)
	wire.call(t, ws, coreprotocol.DocumentSaveUntitled, &coreprotocol.DocumentSaveUntitledRequest{
		ID: draft.ID, Revision: edit.Revision, Directory: root, Name: "first.txt", Encoding: textencoding.UTF16LE,
	}, &saved)
	select {
	case <-created:
	case <-time.After(5 * time.Second):
		t.Fatal("the native observer did not see the first save")
	}
	encoding := textencoding.UTF8BOM
	req := &coreprotocol.DocumentRevisionRequest{ID: draft.ID, Revision: saved.Revision, Encoding: &encoding}
	id := wire.send(t, ws, coreprotocol.DocumentSave, req)
	reply := wire.receive(t, 1)[id]
	if reply.Error == nil || !strings.Contains(reply.Error.Message, "has not reported the new file") {
		t.Fatalf("conversion did not wait for the create: %+v", reply.Error)
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, []byte{0xff, 0xfe, 0xe9, 0x00}) {
		t.Fatalf("the refused conversion changed the original file: %x, %v", got, err)
	}
	close(release)
	wire.call(t, ws, coreprotocol.DocumentSave, req, &saved)
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, []byte("\xef\xbb\xbfé")) ||
		saved.ID != draft.ID || saved.Dirty || saved.Encoding != encoding {
		t.Fatalf("conversion after delivery: bytes=%x, encoding=%v, error=%v", got, saved.Encoding, err)
	}
}
