package app

import (
	"os"
	"path/filepath"
	"testing"
)

// The logs of the window and of the core were two stories. The report shows the
// action beside its answer, also when the clocks use another offset.
func TestReportTimelinePutsAnActionBesideItsAnswer(t *testing.T) {
	dir := t.TempDir()
	core, shell := filepath.Join(dir, "core.log"), filepath.Join(dir, "shell.log")
	for path, text := range map[string]string{
		core: "2026-12-19T13:12:31.300Z WARN [REQUEST] refused method=session.create message=\"database is locked\"\ngoroutine 1 [running]:\n",
		shell: "2026-12-19T16:42:31.250+03:30 INFO [ACTION] menu id=\"New agent\"\n" +
			"2026-12-19T16:42:31.320+03:30 WARN [SESSION] open_failed reason=\"database is locked\"\n",
	} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var timeline reportTimeline
	timeline.add("core", core)
	timeline.add("shell-7", shell)
	want := "2026-12-19T16:42:31.250+03:30 shell-7 INFO [ACTION] menu id=\"New agent\"\n" +
		"2026-12-19T13:12:31.300Z core WARN [REQUEST] refused method=session.create message=\"database is locked\"\n" +
		"2026-12-19T16:42:31.320+03:30 shell-7 WARN [SESSION] open_failed reason=\"database is locked\"\n"
	if got := timeline.text(); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}
