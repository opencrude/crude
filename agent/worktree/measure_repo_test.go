package worktree

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// TestMeasureExecutionStagesOnARealRepository times each stage of an
// execution's life on a real repository. Set CRUDE_MEASURE_REPO to a clone
// that the test may change.
func TestMeasureExecutionStagesOnARealRepository(t *testing.T) {
	root := os.Getenv("CRUDE_MEASURE_REPO")
	if root == "" {
		t.Skip("set CRUDE_MEASURE_REPO to a disposable clone")
	}
	s, err := Open(root, filepath.Join(t.TempDir(), "store"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	owner := Owner{AgentID: "measure", RunID: "run"}
	stage := func(name string, f func() error) {
		t.Helper()
		start := time.Now()
		if err := f(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		t.Logf("%-16s %v", name, time.Since(start).Round(time.Millisecond))
	}
	var c Context
	stage("create", func() (err error) { c, err = s.Create(ctx, Request{Owner: owner, Mode: Isolated}); return })
	stage("review clean", func() error { _, err := s.Review(ctx, c.ID); return err })
	var full Context
	stage(" load baseline", func() (err error) { full, err = s.loaded(s.contexts[c.ID]); return })
	stage(" capture", func() error {
		include := slices.Collect(maps.Keys(full.Baseline))
		_, err := s.capture(ctx, c.Root, c.CommonGitDir, nil, include, true)
		return err
	})
	stage(" git status", func() error {
		_, err := s.git(ctx, c.Root, "status", "--porcelain=v1", "--untracked-files=all")
		return err
	})
	stage(" git status 2", func() error {
		_, err := s.git(ctx, c.Root, "status", "--porcelain=v1", "--untracked-files=all")
		return err
	})
	if err := os.WriteFile(filepath.Join(c.Root, "measure.txt"), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stage("review change", func() error { _, err := s.Review(ctx, c.ID); return err })
	var plan PlanDelta
	stage("review discard", func() (err error) { plan, err = s.reviewDiscard(ctx, c.ID); return })
	stage("unpin", func() error { return s.Unpin(c.ID, owner) })
	stage("cleanup discard", func() error {
		return s.Cleanup(ctx, c.ID, owner, CleanupOptions{Discard: true, Digest: plan.DiscardDigest})
	})
}
