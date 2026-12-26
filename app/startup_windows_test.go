package app

import (
	"errors"
	"os"
	"testing"

	"crude/internal/elevation"
)

const standardRightsChildEnv = "CRUDE_TEST_STANDARD_RIGHTS_CHILD"

func TestElevatedStartKeepsRights(t *testing.T) {
	if code, handled := PrepareProcess([]string{"--workspace", t.TempDir()}); handled {
		t.Fatalf("shell was relaunched or refused: %d", code)
	}
}

func TestInstallerStandardRights(t *testing.T) {
	if !elevation.Elevated() {
		t.Skip("the installer relaunch needs an elevated test process")
	}
	t.Setenv(standardRightsChildEnv, "kept")
	code, err := runWithStandardRights([]string{"-test.run=^TestStandardRightsChild$", "-test.count=1"})
	if errors.Is(err, elevation.ErrNoStandardToken) {
		t.Skip("no standard user token")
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
		t.Skip("started only by TestInstallerStandardRights")
	}
	if elevation.Elevated() {
		t.Fatal("the relaunched process still has administrator rights")
	}
	if got := os.Getenv(standardRightsChildEnv); got != "kept" {
		t.Fatalf("environment was not kept: %q", got)
	}
	os.Exit(standardRightsChildExit)
}

// Launch the first core start and a second, simultaneous local attachment
// through the administrator entry point.
func TestElevatedRemoteFirstStartSharesTheDesktopCore(t *testing.T) {
	if !elevation.Elevated() {
		t.Skip("needs an elevated test process")
	}
	if code, handled := PrepareProcess(nil); handled {
		t.Fatalf("unexpected relaunch: %d", code)
	}
	TestFirstCoreStartSharesTheWorkspaceWithASecondShell(t)
}
