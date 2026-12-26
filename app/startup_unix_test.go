//go:build !windows

package app

import (
	"os"
	"path/filepath"
	"testing"

	"crude/internal/buildinfo"
)

func TestStartKeepsItsAccount(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv(buildinfo.HomeEnv, home)
	uid := os.Geteuid()
	if code, handled := PrepareProcess(nil); handled || os.Geteuid() != uid || os.Getenv(buildinfo.HomeEnv) != home {
		t.Fatalf("changed account or private home: %d", code)
	}
}

func TestRootProfileCannotSelectAnotherLogin(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires root")
	}
	home := t.TempDir()
	foreign := filepath.Join(home, "foreign")
	if err := os.Mkdir(foreign, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(foreign, 4242, 4242); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", foreign)
	t.Setenv(buildinfo.HomeEnv, foreign)
	if code, handled := PrepareProcess(nil); handled || os.Geteuid() != 0 || os.Getenv("HOME") == foreign || os.Getenv(buildinfo.HomeEnv) != "" {
		t.Fatalf("used foreign profile: %d", code)
	}
	if rootOwnedHome(foreign) || rootOwnedHome(filepath.Join(foreign, "child")) {
		t.Fatal("changed another account's ownership")
	}
}
