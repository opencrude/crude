package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crude/core/coreprotocol"
	"crude/internal/buildinfo"
)

// A window that an update restart reopens keeps its arguments and resumes
// its session; an older resume or handover is not passed on.
func TestRelaunchArgsResumeTheSession(t *testing.T) {
	got := relaunchArgs([]string{"--resume", "old", "-w", "/work", "--core-handover=abc", "--resume=x", "notes.md"}, "s-1", CLIFlags{})
	want := "--resume s-1 -w /work notes.md"
	if strings.Join(got, " ") != want {
		t.Fatalf("relaunchArgs = %q, want %q", strings.Join(got, " "), want)
	}
	if olderCoreWaitFor("work is running", false) != 0 || olderCoreWaitFor("the core is already closing", false) != olderCoreClosingWait ||
		olderCoreWaitFor("work is running", true) != olderCoreClosingWait || olderCoreClosingWait > 15*time.Second {
		t.Fatal("wrong wait for an older core")
	}
}

// The program that continues a window after an update restart, and a
// fallback shell, keep the window's profile. SelectHome removed CRUDE_HOME
// from this process, so the old environment reopened the default profile and
// attached the window to another core. The reopening markers do not leak.
func TestShellRelaunchKeepsTheWindowsProfile(t *testing.T) {
	home := filepath.Join(t.TempDir(), "profile")
	t.Setenv(buildinfo.HomeEnv, "")
	if err := os.Unsetenv(buildinfo.HomeEnv); err != nil {
		t.Fatal(err)
	}
	t.Setenv(fallbackShellEnv, "1")
	t.Setenv(updateRestartEnv, "1")
	t.Setenv(programEnv, `C:\old\crude.exe`)
	env := shellEnv(home, updateRestartEnv+"=1")
	var homes, restarts int
	for _, value := range env {
		key, val, _ := strings.Cut(value, "=")
		switch {
		case strings.EqualFold(key, buildinfo.HomeEnv):
			homes++
			if val != home {
				t.Errorf("profile = %q, want %q", val, home)
			}
		case strings.EqualFold(key, updateRestartEnv):
			restarts++
		case strings.EqualFold(key, fallbackShellEnv), strings.EqualFold(key, programEnv):
			t.Errorf("marker %s leaked into the reopened window", key)
		}
	}
	if homes != 1 || restarts != 1 {
		t.Fatalf("profile entries = %d, restart markers = %d, want 1 and 1", homes, restarts)
	}
}

// A window that an update restart opened meets a core that is closing, so it
// connects again for up to olderCoreWait. Other windows, a cancelled start,
// a data update, an access problem and an SSH window keep their own paths.
func TestRestartOpenedWindowConnectsAgainWhileTheOldCoreCloses(t *testing.T) {
	restart := CLIFlags{olderCoreRestarting: true}
	failed := fmt.Errorf("connect to existing core: %w", io.EOF)
	if !restartedForUpdate(t.Context(), restart, failed) || !restartedForUpdate(t.Context(), restart, &CoreHandoverError{errOwnerReleased}) {
		t.Fatal("a restart-opened window gave up on a closing core")
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, stop := context.WithTimeout(t.Context(), 0)
	defer stop()
	for name, retry := range map[string]bool{
		"ordinary window":   restartedForUpdate(t.Context(), CLIFlags{}, failed),
		"handover window":   restartedForUpdate(t.Context(), CLIFlags{olderCoreRestarting: true, CoreHandover: "/manifest"}, failed),
		"cancelled start":   restartedForUpdate(cancelled, restart, failed),
		"wait used up":      restartedForUpdate(expired, restart, failed),
		"access problem":    restartedForUpdate(t.Context(), restart, &os.PathError{Op: "open", Path: "x", Err: os.ErrPermission}),
		"data update shown": restartedForUpdate(t.Context(), restart, &coreprotocol.Fault{Code: coreprotocol.FaultCoreUpdating}),
		"damaged owner":     restartedForUpdate(t.Context(), restart, &CoreHandoverError{io.ErrUnexpectedEOF}),
		"uncertain stop":    restartedForUpdate(t.Context(), restart, &CoreHandoverError{&coreHelperFailure{io.EOF}}),
		"rejected login":    restartedForUpdate(t.Context(), restart, errors.New("forbidden")),
	} {
		if retry {
			t.Errorf("%s: connected again", name)
		}
	}
}

// Update leftovers go: the newest data backup stays two weeks, older ones
// go; core images of other builds go a day after their last use.
func TestPruneUpdateLeftovers(t *testing.T) {
	home := t.TempDir()
	now := time.Now()
	backups := filepath.Join(DataDir(home), "backups")
	for name, age := range map[string]time.Duration{
		"update-20261101T000000Z": 30 * 24 * time.Hour, "update-20261120T000000Z": 10 * 24 * time.Hour,
		"update-20261129T000000Z": 24 * time.Hour, "manual-keep": 60 * 24 * time.Hour,
	} {
		writeAged(t, filepath.Join(backups, name, "workspace.db"), "data", age)
		at := now.Add(-age)
		_ = os.Chtimes(filepath.Join(backups, name), at, at)
	}
	if count, size := pruneUpdateBackups(home, now); count != 2 || size != 8 {
		t.Fatalf("removed %d backups of %d bytes, want 2 of 8", count, size)
	}
	left, _ := os.ReadDir(backups)
	var names []string
	for _, entry := range left {
		names = append(names, entry.Name())
	}
	if strings.Join(names, " ") != "manual-keep update-20261129T000000Z" {
		t.Fatalf("left %v", names)
	}
	writeAged(t, filepath.Join(backups, "update-20261129T000000Z", "workspace.db"), "data", 15*24*time.Hour)
	_ = os.Chtimes(filepath.Join(backups, "update-20261129T000000Z"), now.Add(-15*24*time.Hour), now.Add(-15*24*time.Hour))
	if count, _ := pruneUpdateBackups(home, now); count != 1 {
		t.Fatal("the newest backup stayed beyond two weeks")
	}

}

func TestUpdateRestartKeepsTheCurrentWorkspaceAndComposerProfile(t *testing.T) {
	args := relaunchArgs([]string{"--workspace", "/original", "--resume=old", "--client-profile=old-profile", "--model", "custom", "/old/file.md"}, "new-session", CLIFlags{Workspace: "/current", ClientProfile: "stable-profile", Path: "/old/file.md"})
	want := "--workspace /current --client-profile stable-profile --resume new-session --model custom"
	if got := strings.Join(args, " "); got != want {
		t.Fatalf("restart entry = %q, want %q", got, want)
	}
}
