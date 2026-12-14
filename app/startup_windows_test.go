package app

import (
	"errors"
	"os"
	"testing"

	"crude/internal/elevation"
)

const standardRightsChildEnv = "CRUDE_TEST_STANDARD_RIGHTS_CHILD"

// An administrator window must open Crude, never refuse. With a standard
// token, Crude continues in the same console with standard rights, keeps the
// caller's environment (an explicit CRUDE_HOME) and returns the child's exit
// code. If Windows cannot supply one, it keeps its own rights.
func TestElevatedStartContinuesWithStandardRights(t *testing.T) {
	if !elevation.Elevated() {
		if code, handled := PrepareProcess([]string{"--workspace", t.TempDir()}); handled {
			t.Fatalf("a standard start was handled with exit %d", code)
		}
		t.Skip("the relaunch needs an elevated test process")
	}
	t.Setenv(standardRightsChildEnv, "kept")
	code, err := runWithStandardRights([]string{"-test.run=^TestStandardRightsChild$", "-test.count=1"})
	if errors.Is(err, elevation.ErrNoStandardToken) {
		if code, handled := PrepareProcess([]string{"--workspace", t.TempDir()}); handled {
			t.Fatalf("an administrator start without a standard token was refused with exit %d", code)
		}
		return
	}
	if err != nil {
		t.Fatalf("relaunch with standard rights: %v", err)
	}
	if code != standardRightsChildExit {
		t.Fatalf("child exit = %d, want %d (see the child's output above)", code, standardRightsChildExit)
	}
}

const standardRightsChildExit = 23

// TestStandardRightsChild is the process that the relaunch starts.
func TestStandardRightsChild(t *testing.T) {
	if os.Getenv(standardRightsChildEnv) == "" {
		t.Skip("started only by TestElevatedStartContinuesWithStandardRights")
	}
	if elevation.Elevated() {
		t.Fatal("the relaunched process still has administrator rights")
	}
	if got := os.Getenv(standardRightsChildEnv); got != "kept" {
		t.Fatalf("environment was not kept: %q", got)
	}
	os.Exit(standardRightsChildExit)
}

// Launch the real SSH relay journey through the administrator entry point,
// including the first core start and a second, simultaneous local attachment.
func TestElevatedRemoteFirstStartSharesTheDesktopCore(t *testing.T) {
	if !elevation.Elevated() {
		t.Skip("needs an elevated test process")
	}
	code, err := runWithStandardRights([]string{"-test.run=^TestCoreStdioRelaysFramedConnection$", "-test.count=1", "-test.v"})
	if errors.Is(err, elevation.ErrNoStandardToken) {
		t.Skip("no standard user token")
	}
	if err != nil || code != 0 {
		t.Fatalf("remote-first launch: status %d, %v", code, err)
	}
}
