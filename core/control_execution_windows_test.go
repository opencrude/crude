package core

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"crude/agent/worktree"
	"crude/types/control"
)

// Git lists the contents of a directory junction. Including a build folder
// must create a private copy, not another live path to the original files.
func TestExecutionIgnoredFolderWithJunction(t *testing.T) {
	a := controlExecutionFixture(t)
	root := a.ws.RootPath
	outside := t.TempDir()
	dir := filepath.Join(root, "build")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{filepath.Join(root, ".gitignore"): "build/\n", filepath.Join(dir, "library"): "wanted", filepath.Join(outside, "other"): "outside"} {
		if err := os.WriteFile(name, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(dir, "alias")
	if b, err := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", link, outside).CombinedOutput(); err != nil {
		t.Fatalf("junction: %v %s", err, b)
	}
	t.Cleanup(func() { _ = os.Remove(link) })
	call := framedExecutionControl(t, a, t.Context())
	result := call("execution.create", "", map[string]any{"mode": "worktree", "include_ignored": []string{"build"}})
	var made worktree.Context
	if result.State != control.Committed || json.Unmarshal(result.Output, &made) != nil || made.ID == "" {
		t.Fatalf("unexpected creation outcome: %s %+v", result.State, result.Fault)
	}
	if b, err := os.ReadFile(filepath.Join(made.Root, "build", "library")); err != nil || string(b) != "wanted" {
		t.Fatalf("ignored library missing: %q %v", b, err)
	}
	copyPath := filepath.Join(made.Root, "build", "alias", "other")
	copyInfo, err := os.Stat(copyPath)
	if err != nil {
		t.Fatal(err)
	}
	original, err := os.Stat(filepath.Join(outside, "other"))
	if err != nil {
		t.Fatal(err)
	}
	if os.SameFile(original, copyInfo) {
		t.Fatal("the copy still points to the original file")
	}
	if b, err := os.ReadFile(copyPath); err != nil || string(b) != "outside" {
		t.Fatalf("missing copy: %q, %v", b, err)
	}
	if out := call("execution.cleanup", made.ID, map[string]any{"id": made.ID}); out.Fault != nil {
		t.Fatal(out.Fault)
	}
	if b, err := os.ReadFile(filepath.Join(outside, "other")); err != nil || string(b) != "outside" {
		t.Fatal("junction target changed")
	}
}
