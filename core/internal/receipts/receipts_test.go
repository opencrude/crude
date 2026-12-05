package receipts

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"crude/core/coreprotocol"
)

func TestReceiptExclusiveRecoveryAndReuse(t *testing.T) {
	path := filepath.Join(t.TempDir(), "receipts.db")
	journal, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if other, err := Open(path); err == nil {
		_ = other.Close()
		t.Fatal("concurrent journal owner accepted")
	}
	request := coreprotocol.Request{ID: "one", Owner: coreprotocol.Owner{ClientID: "client", Epoch: 1}, WorkspaceID: "workspace", Method: coreprotocol.SubmitInput, Payload: encode(t, &coreprotocol.InputRequest{Text: "hello"})}
	if _, fresh, err := journal.Begin(context.Background(), request); err != nil || !fresh {
		t.Fatalf("begin: %v %v", fresh, err)
	}
	if err := journal.Close(); err != nil {
		t.Fatal(err)
	}
	journal, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	request.Owner.Epoch++
	prior, fresh, err := journal.Begin(context.Background(), request)
	if err != nil || fresh || prior.State != "uncertain" {
		t.Fatalf("crash replay: %+v %v %v", prior, fresh, err)
	}
	request.ID = "two"
	if _, fresh, err := journal.Begin(context.Background(), request); err != nil || !fresh {
		t.Fatal(err)
	}
	out := coreprotocol.Response{ID: request.ID, Payload: encode(t, &coreprotocol.DecisionResult{Accepted: true})}
	if err := journal.Complete(context.Background(), request, out); err != nil {
		t.Fatal(err)
	}
	prior, fresh, err = journal.Begin(context.Background(), request)
	if err != nil || fresh || prior.State != "completed" || string(prior.Response.Payload) != string(out.Payload) {
		t.Fatalf("lost response: %+v %v %v", prior, fresh, err)
	}
	// Reusing an identity with any other content is refused, whatever the
	// payload's encoding: the digest covers its exact bytes.
	request.Payload = encode(t, &coreprotocol.InputRequest{Text: "different"})
	if _, _, err := journal.Begin(context.Background(), request); err == nil {
		t.Fatal("request reuse accepted")
	}
}

func TestReceiptRejectsSymlinkAndPublicFile(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, []byte{}, 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if journal, err := Open(link); err == nil {
		_ = journal.Close()
		t.Fatal("symlink accepted")
	}
	makeReceiptPublic(t, target)
	if journal, err := Open(target); err == nil {
		_ = journal.Close()
		t.Fatal("public file accepted")
	}
}

func TestReceiptRejectsPublicSidecars(t *testing.T) {
	for _, suffix := range []string{".lock", "-wal", "-shm"} {
		t.Run(suffix, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "receipts.db")
			if err := os.WriteFile(path+suffix, nil, 0600); err != nil {
				t.Fatal(err)
			}
			makeReceiptPublic(t, path+suffix)
			if journal, err := Open(path); err == nil {
				_ = journal.Close()
				t.Fatalf("public %s sidecar accepted", suffix)
			}
		})
	}
}

func encode(t *testing.T, value coreprotocol.Value) []byte {
	t.Helper()
	payload, err := coreprotocol.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return payload
}
