package worktree

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A file that grows while a capture reads it counts each new byte before it
// is kept. Before, the growth was counted only after the whole file was in
// memory, so every worker could hold a full file beyond the budget.
func TestCaptureCountsGrowthWhileReading(t *testing.T) {
	scan := &captureScan{folder: map[string]bool{}, limit: 100}
	if !scan.reserve("f", 10) {
		t.Fatal("the listed size fits")
	}
	var buf bytes.Buffer
	_, err := buf.ReadFrom(&growthReader{r: strings.NewReader(strings.Repeat("x", 1000)), scan: scan, path: "f", counted: 10})
	if !errors.Is(err, errBaselineBudget) {
		t.Fatalf("growth past the budget: err=%v, read %d bytes", err, buf.Len())
	}
	if buf.Len() > 100+bytes.MinRead {
		t.Fatalf("the read kept %d bytes before it stopped", buf.Len())
	}

	within := &captureScan{folder: map[string]bool{}, limit: 100}
	within.reserve("g", 10)
	buf.Reset()
	if _, err := buf.ReadFrom(&growthReader{r: strings.NewReader(strings.Repeat("y", 30)), scan: within, path: "g", counted: 10}); err != nil || buf.Len() != 30 {
		t.Fatalf("growth within the budget: %d bytes, %v", buf.Len(), err)
	}
	if used := within.used.Load(); used != 30 {
		t.Fatalf("counted %d bytes, want the 30 that were read", used)
	}
}

// A folder of a new checkout that is a link refuses the checkout before any
// file is written through it.
func TestWriteBaselineRefusesLinkedFolder(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "dir")); err != nil {
		t.Skipf("symbolic links unavailable: %v", err)
	}
	baseline := map[string]File{"dir/file.txt": {Type: "file", Mode: 0o644, Data: []byte("x"), Hash: hash([]byte("x"))}}
	if err := writeBaseline(context.Background(), root, baseline); err == nil {
		t.Fatal("a linked folder was accepted")
	}
	if _, err := os.Stat(filepath.Join(outside, "file.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a file was written outside the checkout: %v", err)
	}
}
