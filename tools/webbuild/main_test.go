package main

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The whole shell must build with the paths of the core: an import that Go
// refuses shows here before a release has no page for a phone.
func TestShellImportsTheCorePaths(t *testing.T) {
	t.Chdir(filepath.Join("..", ".."))
	overlay, err := corePaths(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	list := exec.Command("go", "list", "-deps", "-overlay", overlay, clientPackage, shellPackage)
	list.Env = browserEnv()
	packages, err := list.CombinedOutput()
	if err != nil {
		t.Fatalf("list the shell: %v\n%s", err, packages)
	}
	if !strings.Contains(string(packages), "\ncrude/internal/corepath\n") {
		t.Fatal("the shell has the path rules of the browser")
	}
}
