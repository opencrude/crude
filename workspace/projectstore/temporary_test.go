package projectstore

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A restart deleted the patches that one agent had made for another. Scratch
// files now survive it, and old or too many of them still go.
func TestOldTemporaryFilesGoAndRecentOnesStay(t *testing.T) {
	dir, now := t.TempDir(), time.Now()
	add := func(session string, age time.Duration, size int64) string {
		t.Helper()
		path := filepath.Join(dir, "sessions", session, "tmp", "agent", "handoff.md")
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		file, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := file.Truncate(size); err != nil { // a sparse file uses no space
			t.Fatal(err)
		}
		_ = file.Close()
		for p := path; filepath.Base(p) != session; p = filepath.Dir(p) {
			if err := os.Chtimes(p, now.Add(-age), now.Add(-age)); err != nil {
				t.Fatal(err)
			}
		}
		return path
	}
	exists := func(path string) bool { _, err := os.Stat(path); return err == nil }
	const day = 24 * time.Hour
	today, week, old := add("today", time.Hour, 10), add("week", 5*day, 10), add("old", 9*day, 10)
	opened := add("opened", 9*day, 10)
	if err := os.WriteFile(filepath.Join(dir, "sessions", "opened.db"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := RemoveOldTemporaryFiles(t.Context(), dir, now); err != nil {
		t.Fatal(err)
	}
	if !exists(today) || !exists(week) || !exists(opened) || exists(old) {
		t.Fatal("want only the folder that nobody used for a week to go")
	}
	huge := add("huge", 3*day, temporaryBudget)
	hugeToday := add("huge-today", time.Hour, temporaryBudget)
	if _, err := RemoveOldTemporaryFiles(t.Context(), dir, now); err != nil {
		t.Fatal(err)
	}
	if exists(week) || exists(huge) || !exists(today) || !exists(hugeToday) {
		t.Fatal("over the budget the oldest go first, and work of the last day stays")
	}
}
