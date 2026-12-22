package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"crude/tui/viewmodel"
)

func TestDesktopWindowClaimIsPrivateSingleUseAndAcknowledged(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	if err := restartPrivateDirs(home, DataDir(home)); err != nil {
		t.Fatal(err)
	}
	target := viewmodel.WindowTarget{Root: root, File: filepath.Join(root, "a; b & c.md"), Anchor: 4, Caret: 1}
	if err := os.WriteFile(target.File, []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := claimWindow(home, "../outside"); err == nil {
		t.Fatal("ticket accepted a path")
	}
	for _, accept := range []bool{false, true} {
		ctx, cancel := context.WithCancel(t.Context())
		var a *windowArrival
		err := launchWindow(ctx, home, target, func(_ context.Context, program, ticket string, env []string) error {
			if !slices.Contains(env, "CRUDE_HOME="+home) {
				t.Fatal("the new window would attach to another profile")
			}
			if got := relaunchArgs([]string{"--window-ticket", ticket}, "", CLIFlags{Workspace: root}); !slices.Equal(got, []string{"--workspace", root}) {
				t.Fatal("restart would replay the single-use ticket")
			}
			if !filepath.IsAbs(program) || len(ticket) != 32 {
				t.Fatal("not a literal executable and opaque ticket")
			}
			var err error
			a, err = claimWindow(home, ticket)
			if err != nil || a.Target != target {
				t.Fatal("wrong window target", err)
			}
			if _, err := claimWindow(home, ticket); err == nil {
				t.Fatal("another shell reused a claimed request")
			}
			if accept {
				return a.acknowledge()
			}
			cancel()
			return nil
		})
		cancel()
		if accept && err != nil || !accept && !errors.Is(err, context.Canceled) {
			t.Fatal("launch without confirmation, or missed confirmation", err)
		}
		if a.acknowledge() == nil {
			t.Fatal("late acknowledgement succeeded")
		}
		if entries, err := os.ReadDir(DataDir(home)); err != nil || len(entries) != 0 {
			t.Fatal("request not retired", entries, err)
		}
	}
}
