// Package testssh provides a local process fixture for system SSH clients.
package testssh

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// UseLocalRelay replaces SSH in the test PATH with an isolated local command relay.
func UseLocalRelay(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX SSH fixture")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte("#!/bin/sh\nfor arg do command=$arg; done\nexec sh -c \"$command\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("CRUDE_HOME", t.TempDir())
}
