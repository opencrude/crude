package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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
		olderCoreWaitFor("work is running", true) != olderCoreWait {
		t.Fatal("wrong wait for an older core")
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
