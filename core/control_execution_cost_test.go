package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"crude/agent/worktree"
	"crude/core/coreprotocol"
	"crude/types/control"
	"crude/workspace"
	"crude/workspace/livedoc"
)

// Use the ordinary persisted artifact, not a fake execution service. Loading
// its baseline is outside the admission measurement.
func executionCostFixture(t testing.TB, size int, removed bool) (*actor, control.Request, string) {
	t.Helper()
	root, store := t.TempDir(), t.TempDir()
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	id := "0123456789abcdef0123456789abcdef"
	data := bytes.Repeat([]byte("x"), size)
	sum := sha256.Sum256(data)
	c := worktree.Context{
		Version: worktree.FormatVersion, ID: id, LogicalRoot: root, Root: root,
		Mode: worktree.Shared, Owner: worktree.Owner{AgentID: "client:fixture", RunID: "epoch:1"},
		Ready: true, Removed: removed,
	}
	record := struct {
		worktree.Context
		Files string `json:"files_sha256,omitempty"`
	}{Context: c}
	if !removed {
		files, err := json.Marshal(map[string]any{"files": map[string]worktree.File{"source.txt": {
			Type: "file", Mode: 0644, Data: data, Hash: hex.EncodeToString(sum[:]),
		}}})
		if err != nil {
			t.Fatal(err)
		}
		saved := sha256.Sum256(files)
		record.Files = hex.EncodeToString(saved[:])
		if err := os.WriteFile(filepath.Join(store, id+".files"), files, 0600); err != nil {
			t.Fatal(err)
		}
	}
	encoded, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(store, id+".json"), encoded, 0600); err != nil {
		t.Fatal(err)
	}
	service, err := worktree.Open(root, store, worktree.Options{})
	if err != nil {
		t.Fatal(err)
	}
	a := &actor{ws: &workspace.Workspace{RootPath: root, Executions: &livedoc.ExecutionService{Service: service}}}
	request := control.Request{
		ID: "inspect", CommandID: "execution.inspect", Target: control.Target{ResourceID: id},
		Input: json.RawMessage(`{"id":"` + id + `"}`),
	}
	return a, request, store
}

func TestExecutionMetadataDoesNotReadArchivedContent(t *testing.T) {
	a, request, store := executionCostFixture(t, 0, true)
	if err := os.Mkdir(filepath.Join(store, "archive"), 0700); err != nil {
		t.Fatal(err)
	}
	// A metadata request has no reason to open source evidence. Full evidence
	// reads must still validate and refuse this deliberately damaged archive.
	if err := os.WriteFile(filepath.Join(store, "archive", request.Target.ResourceID+".json"), []byte("invalid archive"), 0600); err != nil {
		t.Fatal(err)
	}
	run, _, ok := a.prepareControlExecution(request, coreprotocol.Owner{ClientID: "fixture", Epoch: 1})
	if !ok {
		t.Fatal("inspection route unavailable")
	}
	result := run(t.Context())
	if result.Fault != nil {
		t.Fatalf("metadata inspection read source evidence: %+v", result.Fault)
	}
	var got worktree.Context
	if err := json.Unmarshal(result.Output, &got); err != nil {
		t.Fatal(err)
	}
	if got.ID != request.Target.ResourceID || !got.Removed || got.Baseline != nil {
		t.Fatalf("wrong metadata: %+v", got)
	}
	if _, err := a.ws.Executions.Inspect(got.ID); err == nil {
		t.Fatal("full evidence inspection accepted damaged source")
	}
}

func TestExecutionAdmissionDoesNotCopyBaseline(t *testing.T) {
	a, request, _ := executionCostFixture(t, 16<<20, false)
	owner := coreprotocol.Owner{ClientID: "fixture", Epoch: 1}
	a.prepareControlExecution(request, owner)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for range 4 {
		a.prepareControlExecution(request, owner)
	}
	runtime.ReadMemStats(&after)
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 1<<20 {
		t.Fatalf("serial admission copied source evidence: %d bytes", allocated)
	}
}
func BenchmarkExecutionControlAdmission(b *testing.B) {
	for _, size := range []int{0, 16 << 20} {
		name := "empty"
		if size != 0 {
			name = "16MiB"
		}
		b.Run(name, func(b *testing.B) {
			a, request, _ := executionCostFixture(b, size, false)
			owner := coreprotocol.Owner{ClientID: "fixture", Epoch: 1}
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				_, _, ok := a.prepareControlExecution(request, owner)
				if !ok {
					b.Fatal("inspection route unavailable")
				}
			}
		})
	}
}

func BenchmarkExecutionMetadataRead(b *testing.B) {
	a, request, _ := executionCostFixture(b, 16<<20, false)
	owner := coreprotocol.Owner{ClientID: "fixture", Epoch: 1}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		run, _, _ := a.prepareControlExecution(request, owner)
		if result := run(context.Background()); result.Fault != nil {
			b.Fatal(result.Fault)
		}
	}
}
