// Package toolstoretest builds managed tool fixtures for tests of the code
// that leases tools from a store.
package toolstoretest

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"crude/agent/toolstore"
)

// ManagedFixture installs one finalized managed tool in a fresh store and
// returns the store and the tool.
func ManagedFixture(t *testing.T) (*toolstore.Store, toolstore.Tool) {
	t.Helper()
	root := t.TempDir()
	digest := strings.Repeat("a", 64)
	dir := filepath.Join(root, "fixture-server", "1-"+digest[:12])
	executable := filepath.Join(dir, "files", "server")
	if err := os.MkdirAll(filepath.Dir(executable), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(executable, []byte("fixture transport is supplied by lspclienttest.Runtime"), 0o644); err != nil {
		t.Fatal(err)
	}
	manifest := map[string]any{
		"id": "fixture-server/1-" + digest[:12], "package": "fixture-server", "version": "1",
		"sha256": digest, "digest_origin": "expected", "executable": "server",
		"installed_at": time.Now().UTC(), "installed_by": "user", "approval": "fixture-approval",
		"archive": "raw", "url": "https://example.invalid/tool",
	}
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	// These tests supply a transport, not an installer. Model an immutable,
	// finalized publication so delayed Windows creation metadata is not a
	// concurrent filesystem edit between the independent removal previews.
	var paths []string
	if err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		paths = append(paths, path)
		if !entry.IsDir() {
			return os.Chmod(path, 0444)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	stamp := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	for _, path := range slices.Backward(paths) {
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_ = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
			if err == nil && !entry.IsDir() {
				_ = os.Chmod(path, 0600)
			}
			return nil
		})
	})
	store, err := toolstore.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	tool, ok := store.Lookup("fixture-server", "1")
	if !ok {
		t.Fatal("managed fixture was not recognized")
	}
	return store, tool
}

// RequireRemovalBlocked fails the test unless the running tool cannot be removed.
func RequireRemovalBlocked(t *testing.T, store *toolstore.Store, tool toolstore.Tool) {
	t.Helper()
	preview, err := store.PreviewRemove(t.Context(), []string{tool.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Remove(t.Context(), preview, "user"); !errors.Is(err, toolstore.ErrExecutableInUse) {
		t.Fatalf("running exact executable was removable: %v", err)
	}
}

// RemoveFixture removes the tool and fails the test when that is refused.
func RemoveFixture(t *testing.T, store *toolstore.Store, tool toolstore.Tool) {
	t.Helper()
	preview, err := store.PreviewRemove(t.Context(), []string{tool.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Remove(t.Context(), preview, "user"); err != nil {
		t.Fatal(err)
	}
}
