package gitrepo

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"crude/internal/testgit"
	"crude/workspace/localhistory"
)

func TestSimpleConflictPreviewAndApply(t *testing.T) {
	for _, style := range []string{"merge", "diff3"} {
		t.Run(style, func(t *testing.T) {
			root := gitLogFixture(t)
			ctx := t.Context()
			run := func(args ...string) string { return gitLogRun(t, root, args...) }
			run("config", "merge.conflictStyle", style)
			run("config", "core.autocrlf", "false")
			gap := strings.Repeat("anchor\n", 15)
			save := func(line, overlap string) {
				for name, data := range map[string]string{"full": line, "partial": line + gap + overlap, "manual": overlap} {
					testgit.Write(t, filepath.Join(root, name), data)
				}
				run("add", ".")
				run("commit", "-m", overlap)
			}
			save("x=1 y=1\n", "base\n")
			run("branch", "other")
			save("x=2 y=1\n", "ours\n")
			run("switch", "other")
			save("x=1 y=2\n", "theirs\n")
			if testgit.Run(t, root, "merge", "main") == nil {
				t.Fatal("expected real conflicts")
			}
			read := func(name string) string {
				b, err := os.ReadFile(filepath.Join(root, name))
				if err != nil {
					t.Fatal(err)
				}
				return string(b)
			}
			old, index := read("partial"), read(".git/index")
			if !strings.Contains(old, "<<<<<<<") {
				t.Fatal("missing conflict markers")
			}
			s := New(root)
			plan, err := s.PreviewSimpleConflicts(ctx)
			if err != nil || len(plan.Files) != 3 || plan.Token == "" || read("partial") != old || read(".git/index") != index {
				t.Fatalf("preview changed files or failed: %+v %v", plan, err)
			}
			store, err := localhistory.Open(filepath.Join(t.TempDir(), "history"), root)
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			locked := func(context.Context, []string, func() error) error { return errors.New("dirty document") }
			denied, err := s.ApplySimpleConflicts(ctx, store, locked, plan)
			if err != nil || denied.Files[0].Status != "untouched" || read(".git/index") != index {
				t.Fatalf("guard: %+v %v", denied, err)
			}
			testgit.Write(t, filepath.Join(root, "partial"), old+"later\n")
			if _, err := s.ApplySimpleConflicts(ctx, store, nil, plan); err == nil || read(".git/index") != index || !strings.HasSuffix(read("partial"), "later\n") {
				t.Fatal("stale preview changed disk")
			}
			plan, err = s.PreviewSimpleConflicts(ctx)
			if err != nil {
				t.Fatal(err)
			}
			got, err := s.ApplySimpleConflicts(ctx, store, nil, plan)
			if err != nil {
				t.Fatal(err)
			}
			if len(got.Files) != 3 || got.Files[0].Status != "resolved" || got.Files[0].SafetyID == "" || got.Files[1].Status != "untouched" || got.Files[1].Reason == "" || got.Files[2].Status != "partial" || got.Files[2].Remaining != 1 || got.Files[2].SafetyID == "" {
				t.Fatalf("results: %+v", got)
			}
			if read("full") != "x=2 y=2\n" || !strings.HasPrefix(read("partial"), "x=2 y=2\n"+gap) || strings.Count(read("partial"), "<<<<<<<") != 1 || !strings.HasSuffix(read("partial"), "later\n") {
				t.Fatal("wrong merged bytes")
			}
			if got := run("diff", "--name-only", "--diff-filter=U"); got != "manual\npartial" {
				t.Fatalf("remaining conflicts: %s", got)
			}
			restore, err := store.PlanRestorePaths(ctx, got.Files[2].SafetyID, localhistory.SnapshotOptions{}, []string{"partial"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := store.ApplyRestore(ctx, restore.ID, []string{"partial"}); err != nil {
				t.Fatal(err)
			}
			if read("partial") != old+"later\n" || read("full") != "x=2 y=2\n" {
				t.Fatal("Local History did not recover exactly the selected preimage")
			}
		})
	}
}
