package app

import (
	"slices"
	"strings"
	"testing"
)

// An update restart passes every open agent tab to the new window, the
// selected one last and as --resume, and the new window reads only session
// IDs back.
func TestUpdateRestartCarriesEveryOpenSession(t *testing.T) {
	got := restoreOrder(updateSessionsFromEnv("a, b,,a,-x,c/../d,b"), "b")
	if !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("restore order = %q", got)
	}
	if got := restoreOrder([]string{"b"}, "b"); !slices.Equal(got, []string{"b"}) {
		t.Fatalf("one session opens once: %q", got)
	}
	// A window without --resume still opens the one session it carried.
	if got := restoreOrder([]string{"a"}, ""); !slices.Equal(got, []string{"a"}) {
		t.Fatalf("a carried session without --resume must open: %q", got)
	}
	if got := restoreOrder(nil, ""); len(got) != 0 {
		t.Fatalf("nothing to open: %q", got)
	}
	args := relaunchArgs([]string{"--resume", "old"}, "b", CLIFlags{Workspace: "W"})
	if !slices.Equal(args, []string{"--workspace", "W", "--resume", "b"}) {
		t.Fatalf("relaunch args = %q", args)
	}
	t.Setenv(updateSessionsEnv, "stale")
	env := shellEnv(t.TempDir(), updateSessionsEnv+"=a,b")
	count := 0
	for _, value := range env {
		if strings.HasPrefix(strings.ToUpper(value), updateSessionsEnv+"=") {
			count++
			if value != updateSessionsEnv+"=a,b" {
				t.Fatalf("the window passed an old session list: %q", value)
			}
		}
	}
	if count != 1 {
		t.Fatalf("the session list appears %d times", count)
	}
}
