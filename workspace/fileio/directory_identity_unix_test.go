//go:build linux || darwin

package fileio

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestDirectoryIdentityDoesNotRequireListing(t *testing.T) {
	dir := identityTestDirectory(t)
	child := filepath.Join(dir, "project")
	if err := os.Mkdir(child, 0700); err != nil {
		t.Fatal(err)
	}
	want := requireDirectoryIdentity(t, child)
	for _, path := range []string{dir, child} {
		if err := os.Chmod(path, 0100); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := os.Chmod(path, 0700); err != nil {
				t.Error(err)
			}
		})
		if _, err := os.ReadDir(path); err == nil && os.Geteuid() == 0 {
			t.Skip("root can list directories without read permission")
		} else if !errors.Is(err, fs.ErrPermission) {
			t.Fatalf("fixture did not block a directory listing: %v", err)
		}
	}
	if got := requireDirectoryIdentity(t, child); got != want {
		t.Fatalf("removing list permission changed the observed native identity: %q, want %q", got, want)
	}
}
