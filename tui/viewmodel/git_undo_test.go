package viewmodel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConnectedGitUndoAndRedo(t *testing.T) {
	j := newGitJourney(t, func(commit func(string, ...string)) { commit("Add the guide", "guide.txt=read me") })
	target := j.target()
	before := j.git("rev-parse", "HEAD~1")
	head := j.git("rev-parse", "HEAD")
	open := func() {
		j.run(j.app.openGitRecovery(target, false, false))
		j.until("completed actions", func() bool { return j.app.git.recovery != nil && !j.app.git.recovery.busy })
	}
	open()
	j.pick("What Git did", "commit: Add the guide")
	j.pick("Git action", "Undo…")
	j.shows("Leaves", "Add the guide", "recovery/")
	j.answer("Restore work at ", "Restore")
	j.until("undo", func() bool { return j.app.git.panel.Snapshot().Head == before })
	if _, err := os.Stat(filepath.Join(j.root, "guide.txt")); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if !strings.Contains(j.git("branch", "--list", "recovery/*"), "recovery/") {
		t.Fatal("no recovery branch")
	}
	open()
	j.pick("What Git did", "Undo to "+gitRefCommitDetail(before))
	j.pick("Git action", "Redo…")
	j.shows("Returns", "Add the guide")
	j.answer("Redo work at ", "Redo")
	j.until("redo", func() bool { return j.app.git.panel.Snapshot().Head == head })
	if data, err := os.ReadFile(filepath.Join(j.root, "guide.txt")); err != nil || string(data) != "read me\n" {
		t.Fatalf("%q: %v", data, err)
	}
}
