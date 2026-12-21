package core

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"crude/workspace/promptrefs"

	"crude/agent/sessiondb"
	"crude/core/coreprotocol"
)

func TestWorkspaceUploadRequiresExactOwnerAndContent(t *testing.T) {
	root := t.TempDir()
	m := NewReferenceUploads(root)
	defer func() { _ = m.Close() }()
	owner := coreprotocol.Owner{ClientID: "window", Epoch: 5}
	data := []byte("file")
	in := coreprotocol.ReferenceUploadCommand{Purpose: coreprotocol.WorkspaceUpload, Size: 4, Digest: contentDigest(data)}
	begin, err := m.run(t.Context(), owner, "ws", nil, coreprotocol.ReferenceUploadBegin, in)
	if err != nil {
		t.Fatal(err)
	}
	id := begin.(coreprotocol.ReferenceUploadResult).UploadID
	commit := coreprotocol.FileImportRequest{UploadID: id, Digest: in.Digest}
	key := uploadOwner{owner, "ws"}
	if _, err := m.takeWorkspaceFile(key, commit); err == nil {
		t.Fatal("partial transfer accepted")
	}
	if _, err := m.run(t.Context(), owner, "ws", nil, coreprotocol.ReferenceUploadChunk, coreprotocol.ReferenceUploadCommand{UploadID: id, Data: data}); err != nil {
		t.Fatal(err)
	}
	for _, foreign := range []uploadOwner{{owner, "other"}, {coreprotocol.Owner{ClientID: "window", Epoch: 6}, "ws"}, {coreprotocol.Owner{ClientID: "other", Epoch: 5}, "ws"}} {
		if _, err := m.takeWorkspaceFile(foreign, commit); err == nil {
			t.Fatal("staging handle crossed ownership")
		}
	}
	if _, err := m.open[id].file.WriteAt([]byte("oops"), 0); err != nil {
		t.Fatal(err)
	}
	if _, err := m.takeWorkspaceFile(key, commit); err == nil {
		t.Fatal("published substituted content")
	}
	if stages, err := os.ReadDir(root); err != nil || len(stages) != 0 {
		t.Fatal("failed commit retained stage", stages, err)
	}
}

func TestReferenceUploadFullSizeAndPreimage(t *testing.T) {
	root := t.TempDir()
	m := NewReferenceUploads(root)
	t.Cleanup(func() { _ = m.Close() })
	s := promptrefs.New("s", t.TempDir(), nil)
	owner := coreprotocol.Owner{ClientID: "client", Epoch: 1}
	run := func(method string, in coreprotocol.ReferenceUploadCommand) (any, error) {
		return m.run(context.Background(), owner, "workspace", s, method, in)
	}
	data := bytes.Repeat([]byte("abc\n"), (9<<20)/4)
	begin := coreprotocol.ReferenceUploadCommand{SessionID: "s", Purpose: coreprotocol.ReferenceUploadCreate, Size: int64(len(data)), Digest: contentDigest(data), Create: &coreprotocol.ReferenceCreateRequest{Kind: sessiondb.KindPastedTextFile}}
	value, err := run(coreprotocol.ReferenceUploadBegin, begin)
	if err != nil {
		t.Fatal(err)
	}
	id := value.(coreprotocol.ReferenceUploadResult).UploadID
	chunk := coreprotocol.ReferenceUploadCommand{SessionID: "s", UploadID: id, Data: data[:coreprotocol.ReferenceChunkBytes]}
	if _, err = run(coreprotocol.ReferenceUploadChunk, chunk); err != nil {
		t.Fatal(err)
	}
	if _, err = run(coreprotocol.ReferenceUploadChunk, chunk); err == nil {
		t.Fatal("replayed chunk appended twice")
	}
	for offset := coreprotocol.ReferenceChunkBytes; offset < len(data); offset += coreprotocol.ReferenceChunkBytes {
		chunk.Offset = int64(offset)
		chunk.Data = data[offset:min(offset+coreprotocol.ReferenceChunkBytes, len(data))]
		if _, err = run(coreprotocol.ReferenceUploadChunk, chunk); err != nil {
			t.Fatal(err)
		}
	}
	value, err = run(coreprotocol.ReferenceUploadCommit, coreprotocol.ReferenceUploadCommand{SessionID: "s", UploadID: id})
	if err != nil {
		t.Fatal(err)
	}
	view := value.(*coreprotocol.ReferenceView)
	actual, err := os.ReadFile(view.Reference.FilePath)
	if err != nil || !bytes.Equal(actual, data) {
		t.Fatal("large transfer truncated", err)
	}
	if _, err = run(coreprotocol.ReferenceUploadCommit, coreprotocol.ReferenceUploadCommand{SessionID: "s", UploadID: id}); err == nil {
		t.Fatal("commit replay created another reference")
	}
	begin = coreprotocol.ReferenceUploadCommand{SessionID: "s", Purpose: coreprotocol.ReferenceUploadReplace, ID: view.Reference.ID, Revision: view.Revision, OriginalDigest: contentDigest(data), Size: 3, Digest: contentDigest([]byte("new"))}
	value, err = run(coreprotocol.ReferenceUploadBegin, begin)
	if err != nil {
		t.Fatal(err)
	}
	id = value.(coreprotocol.ReferenceUploadResult).UploadID
	if _, err = run(coreprotocol.ReferenceUploadChunk, coreprotocol.ReferenceUploadCommand{SessionID: "s", UploadID: id, Data: []byte("new")}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(view.Reference.FilePath, []byte("external"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = run(coreprotocol.ReferenceUploadCommit, coreprotocol.ReferenceUploadCommand{SessionID: "s", UploadID: id}); err == nil {
		t.Fatal("stale original accepted")
	}
	actual, err = os.ReadFile(view.Reference.FilePath)
	if err != nil || string(actual) != "external" {
		t.Fatal("stale edit overwrote external bytes")
	}
	files, err := os.ReadDir(root)
	if err != nil || len(files) != 0 {
		t.Fatal("commit leaked staging files", err)
	}
}

func TestReferenceUploadQuotaDigestDetach(t *testing.T) {
	root := t.TempDir()
	m := NewReferenceUploads(root)
	s := promptrefs.New("s", t.TempDir(), nil)
	o := coreprotocol.Owner{ClientID: "client", Epoch: 1}
	begin := coreprotocol.ReferenceUploadCommand{SessionID: "s", Purpose: coreprotocol.ReferenceUploadCreate, Size: 3, Digest: contentDigest([]byte("yes")), Create: &coreprotocol.ReferenceCreateRequest{Kind: sessiondb.KindPastedTextFile}}
	first, err := m.run(context.Background(), o, "w", s, coreprotocol.ReferenceUploadBegin, begin)
	if err != nil {
		t.Fatal(err)
	}
	second, err := m.run(context.Background(), o, "w", s, coreprotocol.ReferenceUploadBegin, begin)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.run(context.Background(), o, "w", s, coreprotocol.ReferenceUploadBegin, begin); err == nil {
		t.Fatal("quota not enforced")
	}
	id := first.(coreprotocol.ReferenceUploadResult).UploadID
	command := coreprotocol.ReferenceUploadCommand{SessionID: "s", UploadID: id, Data: []byte("bad")}
	foreign := o
	foreign.Epoch++
	if _, err = m.run(context.Background(), foreign, "w", s, coreprotocol.ReferenceUploadChunk, command); err == nil {
		t.Fatal("foreign epoch accepted")
	}
	if _, err = m.run(context.Background(), o, "w", s, coreprotocol.ReferenceUploadChunk, command); err != nil {
		t.Fatal(err)
	}
	command.Data = nil
	if _, err = m.run(context.Background(), o, "w", s, coreprotocol.ReferenceUploadCommit, command); err == nil {
		t.Fatal("digest mismatch accepted")
	}
	if len(s.ListReferences()) != 0 {
		t.Fatal("bad digest published reference")
	}
	m.Detach(o, "w")
	if _, err = m.run(context.Background(), o, "w", s, coreprotocol.ReferenceUploadBegin, begin); err == nil {
		t.Fatal("delayed detached begin accepted")
	}
	command.UploadID = second.(coreprotocol.ReferenceUploadResult).UploadID
	if _, err = m.run(context.Background(), o, "w", s, coreprotocol.ReferenceUploadCommit, command); err == nil {
		t.Fatal("detached commit accepted")
	}
	files, err := os.ReadDir(root)
	if err != nil || len(files) != 0 {
		t.Fatal("detach leaked files", err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
}

// Ask Crude sends the asked lines as uploaded text and names the source file;
// the upload path must keep that path (a capture found it refused).
func TestReferenceUploadCreatesCodeSelectionWithItsFile(t *testing.T) {
	m := NewReferenceUploads(t.TempDir())
	t.Cleanup(func() { _ = m.Close() })
	s := promptrefs.New("s", t.TempDir(), nil)
	owner := coreprotocol.Owner{ClientID: "client", Epoch: 1}
	run := func(method string, in coreprotocol.ReferenceUploadCommand) (any, error) {
		return m.run(context.Background(), owner, "workspace", s, method, in)
	}
	data := []byte("func A() {}\nfunc B() {}")
	create := &coreprotocol.ReferenceCreateRequest{Kind: sessiondb.KindCodeSelection, Label: "[a.go:3-4]", Title: "a.go:3-4",
		Mime: "text/plain", ServerPath: "/w/a.go", SourceLine: 4, SourceColumn: 6}
	value, err := run(coreprotocol.ReferenceUploadBegin, coreprotocol.ReferenceUploadCommand{SessionID: "s", Purpose: coreprotocol.ReferenceUploadCreate, Size: int64(len(data)), Digest: contentDigest(data), Create: create})
	if err != nil {
		t.Fatal(err)
	}
	id := value.(coreprotocol.ReferenceUploadResult).UploadID
	if _, err = run(coreprotocol.ReferenceUploadChunk, coreprotocol.ReferenceUploadCommand{SessionID: "s", UploadID: id, Data: data}); err != nil {
		t.Fatal(err)
	}
	value, err = run(coreprotocol.ReferenceUploadCommit, coreprotocol.ReferenceUploadCommand{SessionID: "s", UploadID: id})
	if err != nil {
		t.Fatal(err)
	}
	ref := value.(*coreprotocol.ReferenceView).Reference
	if ref.Kind != sessiondb.KindCodeSelection || ref.SourcePath != "/w/a.go" || ref.FilePath != "" ||
		ref.SourceLine != 4 || ref.SourceColumn != 6 || ref.Content != string(data) || ref.DisplayName() != "[a.go:3-4]" {
		t.Fatalf("code selection = %+v", ref)
	}
	other := *create
	other.Kind = sessiondb.KindPastedText
	if _, err = run(coreprotocol.ReferenceUploadBegin, coreprotocol.ReferenceUploadCommand{SessionID: "s", Purpose: coreprotocol.ReferenceUploadCreate, Size: int64(len(data)), Digest: contentDigest(data), Create: &other}); err == nil {
		t.Fatal("pasted text may not name a server file")
	}
}

// A connected shell attaches a file from its own machine by uploading the
// file's bytes; the session stores its own copy with the file's extension.
// Before this, the core refused every uploaded selected file.
func TestReferenceCreateStoresAnUploadedSelectedFile(t *testing.T) {
	s := promptrefs.New("s", t.TempDir(), nil)
	data := []byte("ATTACHED_FILE_MARKER\n")
	create := &coreprotocol.ReferenceCreateRequest{Kind: sessiondb.KindSelectedFile, Title: "notes.txt", Mime: "text/plain", Data: data}
	value, err := runReferenceCommand(context.Background(), s, coreprotocol.ReferenceCreate, coreprotocol.ReferenceCommand{SessionID: "s", Create: create})
	if err != nil {
		t.Fatal(err)
	}
	ref := value.(*coreprotocol.ReferenceView).Reference
	stored, err := os.ReadFile(ref.FilePath)
	if err != nil || string(stored) != string(data) || filepath.Ext(ref.FilePath) != ".txt" || ref.Kind != sessiondb.KindSelectedFile || ref.Content != "" {
		t.Fatalf("uploaded selected file = %+v (%q, %v)", ref, stored, err)
	}
	empty := *create
	empty.Data = nil
	if _, err := runReferenceCommand(context.Background(), s, coreprotocol.ReferenceCreate, coreprotocol.ReferenceCommand{SessionID: "s", Create: &empty}); err == nil {
		t.Fatal("a selected file without a path or bytes was accepted")
	}
}
