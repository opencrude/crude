//go:build !windows

package app

import (
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
)

// Root that uses another account's profile continues as that account, with
// that account's name and without a runtime directory it cannot use.
func TestOwnerEnvironmentNamesTheProfileOwner(t *testing.T) {
	mine := t.TempDir()
	owner := profileAccount{uid: os.Geteuid(), gid: os.Getegid(), name: "owner"}
	env := ownerEnvironment([]string{"USER=root", "LOGNAME=root", "HOME=/home/owner", "XDG_RUNTIME_DIR=/nonexistent/run", "CRUDE_HOME=" + mine}, owner)
	for _, want := range []string{"USER=owner", "LOGNAME=owner", "HOME=/home/owner", "CRUDE_HOME=" + mine} {
		if !slices.Contains(env, want) {
			t.Errorf("environment lacks %q: %q", want, env)
		}
	}
	for _, unwanted := range []string{"USER=root", "LOGNAME=root", "XDG_RUNTIME_DIR=/nonexistent/run"} {
		if slices.Contains(env, unwanted) {
			t.Errorf("environment keeps %q", unwanted)
		}
	}
	kept := ownerEnvironment([]string{"XDG_RUNTIME_DIR=" + mine}, owner)
	if !slices.Contains(kept, "XDG_RUNTIME_DIR="+mine) {
		t.Errorf("the owner's own runtime directory was dropped: %q", kept)
	}
}

// A normal start never changes account, and the owner of a profile is read
// from the profile home itself.
func TestNormalStartKeepsItsAccount(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("runs as root")
	}
	if code, handled := PrepareProcess([]string{"--workspace", t.TempDir()}); handled {
		t.Fatalf("a normal start was handled with exit %d", code)
	}
	owner, ok := profileOwner(t.TempDir())
	if !ok || owner.uid != os.Geteuid() || len(owner.groups) == 0 {
		t.Fatalf("profile owner = %+v, %v", owner, ok)
	}
}

// Root gives the items it left in a user's profile back to that user. The
// walk stays inside the data folder: a link to a file outside is not changed.
func TestRepairProfileOwnershipStaysInsideTheProfile(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root to create root-owned items")
	}
	data := filepath.Join(t.TempDir(), ".crude")
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.MkdirAll(filepath.Join(data, "logs"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(data, "config.json"), filepath.Join(data, "logs", "core.log"), outside} {
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(data, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(outside, filepath.Join(data, "hard-link")); err != nil {
		t.Fatal(err)
	}
	owner := profileAccount{uid: 4242, gid: 4242}
	changed, err := repairProfileOwnership(data, owner)
	if err != nil || changed < 4 {
		t.Fatalf("changed %d items: %v", changed, err)
	}
	for _, path := range []string{data, filepath.Join(data, "config.json"), filepath.Join(data, "logs", "core.log")} {
		if uid := statUID(t, path, os.Stat); uid != 4242 {
			t.Errorf("%s still belongs to %d", path, uid)
		}
	}
	if uid := statUID(t, outside, os.Stat); uid != 0 {
		t.Errorf("the walk followed a link and changed %s to %d", outside, uid)
	}
}

func statUID(t *testing.T, path string, stat func(string) (os.FileInfo, error)) uint32 {
	t.Helper()
	info, err := stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Sys().(*syscall.Stat_t).Uid
}

func TestProfileDirectoryCannotSelectAnotherLogin(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("checks sudo caller as root")
	}
	t.Setenv("SUDO_UID", "1000")
	if (profileAccount{uid: 1001}).isCaller("/tmp/profile") {
		t.Fatal("changed to an unrelated account")
	}
	if !(profileAccount{uid: 1000}).isCaller("/tmp/profile") {
		t.Fatal("lost the sudo caller")
	}
}
