package session

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"crude/workspace/tempfiles"
)

// A person restarts Crude to try a change and the agent goes on. Its files are
// still there, however old they are, and only an agent that nobody comes back
// to loses them.
func TestTemporaryFilesFollowTheUseOfTheSession(t *testing.T) {
	home, workspaceDir := t.TempDir(), t.TempDir()
	sessions := filepath.Join(workspaceDir, "sessions")
	s, err := NewWithSessionDir("", testConfig(), home, sessions)
	if err != nil {
		t.Fatal(err)
	}
	s.Retain()
	notes, path := filepath.Join(s.TempDir(), "notes.md"), s.dbPath
	if err := os.WriteFile(notes, []byte("patch for another agent"), 0o600); err != nil {
		t.Fatal(err)
	}
	month := time.Now().Add(-30 * 24 * time.Hour)
	for _, old := range []string{notes, s.TempDir(), filepath.Dir(s.TempDir()), s.dbPath, s.dbPath + "-wal"} {
		_ = os.Chtimes(old, month, month)
	}
	sweep := func(at time.Time, there bool, when string) {
		t.Helper()
		if _, err := tempfiles.Sweep(t.Context(), workspaceDir, at); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(notes); (err == nil) != there {
			t.Fatalf("%s: the notes are there = %t, want %t", when, err == nil, there)
		}
	}
	sweep(time.Now(), true, "while the session is open")
	s.Close()
	sweep(time.Now(), true, "after a restart")
	s, err = ResumeSessionWithDir(path, testConfig(), home, sessions)
	if err != nil {
		t.Fatal(err)
	}
	s.Retain()
	sweep(time.Now().Add(40*24*time.Hour), true, "in a session that stays open for weeks")
	s.Close()
	sweep(time.Now().Add(tempfiles.Life+time.Hour), false, "when nobody came back")
}
