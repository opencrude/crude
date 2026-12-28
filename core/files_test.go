package core

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"crude/core/coreprotocol"
	"crude/types/control"
	"crude/types/setting"
	"crude/workspace"
	"crude/workspace/fileops"
	"crude/workspace/localhistory"
)

func TestFilesDeleteReportsJoinedProgress(t *testing.T) {
	r, root := sharedDocumentRuntime(t)
	path := filepath.Join(root, ".claude")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	c := controlWireClient(t, r, "delete-progress")
	var attached coreprotocol.AttachResult
	if err := c.Call(t.Context(), "", coreprotocol.Attach, &coreprotocol.AttachRequest{Root: root}, &attached); err != nil {
		t.Fatal(err)
	}
	// The wire intentionally coalesces intermediate notes. Hold the worker
	// only after publishing its first real phase, until this original caller
	// has observed it; then assert the last phase and actual deletion.
	r.mu.Lock()
	a := r.workspaces[attached.WorkspaceID]
	original := a.progress
	firstObserved := make(chan struct{})
	var release sync.Once
	a.progress = func(owner coreprotocol.Owner, event coreprotocol.Progress) {
		original(owner, event)
		if event.Text == "Keeping safety copy of" {
			select {
			case <-firstObserved:
			case <-t.Context().Done():
			}
		}
	}
	r.mu.Unlock()
	defer release.Do(func() { close(firstObserved) })
	var phases []string
	var result coreprotocol.FileOperationResult
	err := c.CallCancellableWithProgress(t.Context(), attached.WorkspaceID, coreprotocol.FilesDelete, &coreprotocol.FilePathRequest{Path: path}, &result, func(phase string) {
		phases = append(phases, phase)
		if phase == "Keeping safety copy of" {
			release.Do(func() { close(firstObserved) })
		}
	})
	if err != nil || result.Error != nil {
		t.Fatalf("delete: %+v %v", result, err)
	}
	if len(phases) < 2 || phases[len(phases)-1] != "Deleting" {
		t.Fatalf("delete stages did not reach original request: %v", phases)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("final result preceded actual deletion")
	}
}

func fileBridge(t *testing.T, a *actor, method string, in any) coreprotocol.Response {
	t.Helper()
	raw, err := testPayload(in)
	if err != nil {
		t.Fatal(err)
	}
	run, known := a.prepareFiles(coreprotocol.Request{Method: method, Payload: raw})
	if !known {
		t.Fatal("unknown method", method)
	}
	return run(context.Background())
}

func TestFilesDeleteKeepsBytesWhenHistoryCannotOpen(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CRUDE_HOME", root) // History cannot keep a backup inside the project.
	ws := workspace.NewWorkspace(root, "", "tester", setting.Settings{}, coreTestLogger{})
	defer ws.Close()
	path := filepath.Join(root, "keep.txt")
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if ws.HistoryService != nil || !ws.EffectiveAppSettings().LocalHistory.EnabledValue() {
		t.Fatal("expected required but unavailable history")
	}
	a := &actor{ws: ws}
	result := fileBridge(t, a, coreprotocol.FilesDelete, coreprotocol.FilePathRequest{Path: path})
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "original" || result.Error == nil || !strings.Contains(strings.ToLower(result.Error.Message), "history") {
		t.Fatalf("required copy failed: delete=%+v file=%q read=%v", result.Error, got, err)
	}
	out := controlDelete(t, a, "", path)
	got, err = os.ReadFile(path)
	if out.State != control.Failed || out.Fault == nil || !strings.Contains(strings.ToLower(out.Fault.Message), "history") || err != nil || string(got) != "original" {
		t.Fatalf("semantic delete lost an unprotected file: %+v, file %q, read %v", out, got, err)
	}
}
func TestFilesChunksBoundedAndImmutable(t *testing.T) {
	root := t.TempDir()
	data := bytes.Repeat([]byte("abcdef"), 100000)
	path := filepath.Join(root, "data")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	first, err := readFileChunk(context.Background(), root, coreprotocol.FileReadRequest{Path: "data"})
	if err != nil {
		t.Fatal(err)
	}
	if !first.EOF || !bytes.Equal(first.Data, data) {
		t.Fatal("incomplete snapshot")
	}
	if _, err := readFileChunk(context.Background(), root, coreprotocol.FileReadRequest{Path: "data", Offset: first.NextOffset, Digest: first.Digest}); err == nil {
		t.Fatal("removed continuation accepted")
	}
	if err := os.WriteFile(path, bytes.Repeat([]byte("x"), len(data)), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readFileChunk(context.Background(), root, coreprotocol.FileReadRequest{Path: "data", Offset: first.NextOffset, Digest: first.Digest}); err == nil {
		t.Fatal("changed content accepted")
	}
	if _, err := readFileChunk(context.Background(), root, coreprotocol.FileReadRequest{Path: "../outside"}); err == nil {
		t.Fatal("escape accepted")
	}
	if _, err := readFileChunk(context.Background(), root, coreprotocol.FileReadRequest{Path: "data", Limit: coreprotocol.MaxFileChunk + 1}); err == nil {
		t.Fatal("oversized chunk accepted")
	}
	if err := os.Symlink(path, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	if _, err := readFileChunk(context.Background(), root, coreprotocol.FileReadRequest{Path: "link"}); err == nil {
		t.Fatal("symlink accepted")
	}
	f, err := os.Create(filepath.Join(root, "large"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(coreprotocol.MaxFileRead + 1); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := readFileChunk(context.Background(), root, coreprotocol.FileReadRequest{Path: "large"}); err == nil {
		t.Fatal("oversized file accepted")
	}
}
func TestFilesBridgeMutationsAndCapturedOwner(t *testing.T) {
	root := t.TempDir()
	ws := workspace.NewWorkspace(root, "", "tester", setting.Settings{}, coreTestLogger{})
	defer ws.Close()
	a := &actor{ws: ws}
	for _, method := range []string{coreprotocol.FilesCreateFolder, coreprotocol.FilesCreate} {
		path := "dir"
		if method == coreprotocol.FilesCreate {
			path = "dir/file"
		}
		got := fileBridge(t, a, method, coreprotocol.FilePathRequest{Path: path})
		if got.Error != nil {
			t.Fatal(got.Error)
		}
	}
	got := fileBridge(t, a, coreprotocol.FilesEdit, coreprotocol.FileEditsRequest{Edits: []fileops.Edit{{Path: "dir/file", OldContent: "", NewContent: "hello"}}})
	if got.Error != nil {
		t.Fatal(got.Error)
	}
	got = fileBridge(t, a, coreprotocol.FilesEdit, coreprotocol.FileEditsRequest{Edits: []fileops.Edit{{Path: "dir/file", OldContent: "wrong", NewContent: "overwrite"}}})
	var failed coreprotocol.FileOperationResult
	if err := coreprotocol.Decode(got.Payload, &failed); err != nil {
		t.Fatal(err)
	}
	if failed.Error == nil {
		t.Fatal("preimage mismatch accepted")
	}
	data, err := os.ReadFile(filepath.Join(root, "dir/file"))
	if err != nil || string(data) != "hello" {
		t.Fatal("failed edit changed bytes", err)
	}
	raw, _ := coreprotocol.Marshal(new(coreprotocol.FileReadRequest{Path: "dir/file"}))
	run, _ := a.prepareFiles(coreprotocol.Request{Method: coreprotocol.FilesRead, Payload: raw})
	ws.RootPath = t.TempDir()
	if result := run(context.Background()); result.Error != nil {
		t.Fatal("captured root lost", result.Error)
	}
	ws.RootPath = root
	if got := fileBridge(t, a, coreprotocol.FilesDelete, coreprotocol.FilePathRequest{Path: root}); got.Error == nil {
		t.Fatal("root deletion allowed")
	}
	if got := fileBridge(t, a, coreprotocol.FilesRename, coreprotocol.FilePathRequest{Path: "dir/file", NewPath: "dir/renamed"}); got.Error != nil {
		t.Fatal(got.Error)
	}
	if _, err := os.Stat(filepath.Join(root, "dir/renamed")); err != nil {
		t.Fatal(err)
	}
}
func TestFilesHistoryCaptureAndStalePreview(t *testing.T) {
	root := t.TempDir()
	ws := workspace.NewWorkspace(root, "", "tester", setting.Settings{}, coreTestLogger{})
	defer ws.Close()
	store, err := localhistory.Open(filepath.Join(t.TempDir(), "history"), root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ws.LocalHistory = store
	a := &actor{ws: ws}
	path := filepath.Join(root, "file")
	if err := os.WriteFile(path, []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}
	got := fileBridge(t, a, coreprotocol.HistoryCapture, coreprotocol.HistoryCaptureRequest{})
	if got.Error != nil {
		t.Fatal(got.Error)
	}
	var snapshot localhistory.Manifest
	if err := coreprotocol.Decode(got.Payload, &snapshot); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("after"), 0600); err != nil {
		t.Fatal(err)
	}
	got = fileBridge(t, a, coreprotocol.HistoryPlan, coreprotocol.HistoryPlanRequest{SnapshotID: snapshot.ID})
	if got.Error != nil {
		t.Fatal(got.Error)
	}
	var plan localhistory.RestorePlan
	if err := coreprotocol.Decode(got.Payload, &plan); err != nil {
		t.Fatal(err)
	}
	if len(plan.Changes) != 1 {
		t.Fatal("preview missing actual change")
	}
	if err := os.WriteFile(path, []byte("later"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ApplyRestore(context.Background(), plan.ID, []string{"file"}); err == nil {
		t.Fatal("stale preview applied")
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "later" {
		t.Fatal("stale preview lost later work")
	}
	if _, known := a.prepareFiles(coreprotocol.Request{Method: coreprotocol.HistoryApply}); known {
		t.Fatal("restore exposed through an unleased file worker instead of the actor admission owner")
	}
	ws.LocalHistory = nil
}

func TestFilesSearchCancellationDoesNotInvalidateNeighbor(t *testing.T) {
	root := t.TempDir()
	ws := workspace.NewWorkspace(root, "", "tester", setting.Settings{}, coreTestLogger{})
	defer ws.Close()
	if err := os.WriteFile(filepath.Join(root, "needle.txt"), []byte("needle in text"), 0600); err != nil {
		t.Fatal(err)
	}
	a := &actor{ws: ws}
	raw, err := coreprotocol.Marshal(new(coreprotocol.FileSearchRequest{Query: "needle"}))
	if err != nil {
		t.Fatal(err)
	}
	one, _ := a.prepareFiles(coreprotocol.Request{Method: coreprotocol.FilesSearch, Payload: raw})
	two, _ := a.prepareFiles(coreprotocol.Request{Method: coreprotocol.FilesSearch, Payload: raw})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := one(ctx); got.Error == nil {
		t.Fatal("cancelled request succeeded")
	}
	ws.CancelProjectSearch()
	got := two(context.Background())
	if got.Error != nil {
		t.Fatal("global search cancellation touched request-owned search", got.Error)
	}
	var out coreprotocol.FileSearchResult
	if err := coreprotocol.Decode(got.Payload, &out); err != nil {
		t.Fatal(err)
	}
	if matches, err := out.Matches(); err != nil || len(matches) == 0 || matches[0].RelativePath != "needle.txt" {
		t.Fatal("real search result missing", out)
	}
}

func TestFilesSearchMinifiedLineAndReplaceSelection(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "bundle.txt")
	line := strings.Repeat("αhit", 1000) + strings.Repeat("x", 256<<10)
	if err := os.WriteFile(path, []byte(line), 0600); err != nil {
		t.Fatal(err)
	}
	ws := workspace.NewWorkspace(root, "", "tester", setting.Settings{}, coreTestLogger{})
	defer ws.Close()
	a := &actor{ws: ws}
	result := fileBridge(t, a, coreprotocol.FilesSearch, coreprotocol.FileSearchRequest{Query: "hit"})
	if result.Error != nil || len(result.Payload) > 2*len(line) {
		t.Fatalf("search result: %d bytes, %v", len(result.Payload), result.Error)
	}
	var reply coreprotocol.FileSearchResult
	if err := coreprotocol.Decode(result.Payload, &reply); err != nil {
		t.Fatal(err)
	}
	hits, err := reply.Matches()
	if err != nil || len(hits) != 1000 || hits[999].LineText != line || hits[999].Column != 3997 {
		t.Fatalf("missing source or rune columns: %d hits, %v", len(hits), err)
	}
	selected := append(hits[:1:1], hits[999])
	payload, err := coreprotocol.Marshal(&coreprotocol.ProjectReplaceRequest{
		Search: coreprotocol.PackSearchMatches(selected), Query: "hit", Replacement: "done",
	})
	if err != nil {
		t.Fatal(err)
	}
	plan := func() coreprotocol.Response {
		run, ok := a.prepareProjectReplace(coreprotocol.Request{Method: coreprotocol.ProjectReplacePlan, Payload: payload})
		if !ok {
			t.Fatal("no replace planner")
		}
		return run(t.Context())
	}
	var preview coreprotocol.ProjectReplaceResult
	response := plan()
	if response.Error != nil || coreprotocol.Decode(response.Payload, &preview) != nil || len(preview.Edits) != 1 {
		t.Fatalf("missing replacement preview: %v", response.Error)
	}
	edit := preview.Edits[0]
	if edit.OldContent != line || edit.Count != 2 || edit.NewContent != "αdone"+strings.Repeat("αhit", 998)+"αdone"+strings.Repeat("x", 256<<10) {
		t.Fatal("replacement changed unselected text")
	}
	if err := os.WriteFile(path, []byte(line+"changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if plan().Error == nil {
		t.Fatal("a stale source line was accepted for replacement")
	}
}

func TestFilesReplaceChecksTheMultilineMatchOnBothTrips(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "span.txt")
	write := func(middle string) {
		t.Helper()
		if err := os.WriteFile(path, []byte("start\n"+middle+"\nend\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("red")
	ws := workspace.NewWorkspace(root, "", "tester", setting.Settings{}, coreTestLogger{})
	defer ws.Close()
	a := &actor{ws: ws}
	query := coreprotocol.FileSearchRequest{Query: `start\n([a-z]+)\nend`}
	query.Options.Regex = true
	result := fileBridge(t, a, coreprotocol.FilesSearch, query)
	var reply coreprotocol.FileSearchResult
	if result.Error != nil || coreprotocol.Decode(result.Payload, &reply) != nil || len(reply.Hits) != 1 {
		t.Fatalf("multiline search failed: %v, hits=%d", result.Error, len(reply.Hits))
	}
	payload, err := coreprotocol.Marshal(&coreprotocol.ProjectReplaceRequest{
		Search: reply, Query: query.Query, Replacement: "$1", Options: query.Options,
	})
	if err != nil {
		t.Fatal(err)
	}
	plan := func() coreprotocol.Response {
		run, ok := a.prepareProjectReplace(coreprotocol.Request{Method: coreprotocol.ProjectReplacePlan, Payload: payload})
		if !ok {
			t.Fatal("no replace planner")
		}
		return run(t.Context())
	}
	var preview coreprotocol.ProjectReplaceResult
	response := plan()
	if response.Error != nil || coreprotocol.Decode(response.Payload, &preview) != nil ||
		len(preview.Edits) != 1 || preview.Edits[0].NewContent != "red\n" {
		t.Fatalf("the search lost a valid multiline selection: %v", response.Error)
	}
	write("new")
	if plan().Error == nil {
		t.Fatal("Replace accepted a new middle line with the old coordinates")
	}
}
