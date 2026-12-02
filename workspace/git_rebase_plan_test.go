package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func rebasePlanTest(t *testing.T, service *GitService, selection GitRebaseSelection, steps []GitRebaseStep) GitRebasePlan {
	t.Helper()
	plan, err := service.PreviewRebasePlan(t.Context(), selection, steps)
	gitActionOK(t, err)
	return plan
}

func TestGitRebaseCombinesCommitsWithReviewedMessagePolicy(t *testing.T) {
	for _, action := range []GitRebaseAction{GitRebaseFixup, GitRebaseSquash} {
		t.Run(string(action), func(t *testing.T) {
			root := gitLogFixture(t)
			base := gitLogCommit(t, root, "A", "2024-01-01", "base", "base")
			feature := gitLogCommit(t, root, "A", "2024-01-02", "Add feature", "feature")
			head := gitLogCommit(t, root, "A", "2024-01-03", "Handle edge case", "edge")
			tree := gitLogRun(t, root, "rev-parse", "HEAD^{tree}")
			s := NewGitService(root)
			pick := GitRebaseSelection{Base: base, Head: head, Branch: "main"}
			if _, err := s.PreviewRebasePlan(t.Context(), pick, []GitRebaseStep{{Commit: feature, Action: action}, {Commit: head}}); err == nil {
				t.Fatal("combined first commit without a predecessor")
			}
			steps := []GitRebaseStep{{Commit: feature}, {Commit: head, Action: action}}
			v := rebasePlanTest(t, s, pick, steps)
			_, err := s.ApplyRebasePlan(t.Context(), pick, steps, v.Token)
			gitActionOK(t, err)
			msg := gitLogRun(t, root, "log", "-1", "--format=%B")
			if gitLogRun(t, root, "rev-parse", "HEAD^") != base || gitLogRun(t, root, "rev-parse", "HEAD^{tree}") != tree || !strings.Contains(msg, "Add feature") || strings.Contains(msg, "Handle edge case") != (action == GitRebaseSquash) {
				t.Fatalf("wrong combined content or message: %s", msg)
			}
		})
	}
}

func TestGitRebasePlanReorderDropAndStale(t *testing.T) {
	root := gitLogFixture(t)
	base := gitLogCommit(t, root, "Alice", "2024-02-01", "base", "base.txt")
	first := gitLogCommit(t, root, "Alice", "2024-02-02", "first", "first.txt")
	second := gitLogCommit(t, root, "Alice", "2024-02-03", "second", "second.txt")
	head := gitLogCommit(t, root, "Alice", "2024-02-04", "third", "third.txt")
	gitLogRun(t, root, "branch", "keep", second)
	gitLogRun(t, root, "config", "rebase.updateRefs", "true")
	gitLogRun(t, root, "config", "sequence.editor", "false")
	service := NewGitService(root)
	selection := GitRebaseSelection{Branch: "main", Base: base, Head: head}
	original := rebasePlanTest(t, service, selection, nil)
	if original.Changed || len(original.Rows) != 3 || original.Rows[0].Step.Commit != first || original.Rows[1].Step.Commit != second || original.Rows[2].Step.Commit != head {
		t.Fatalf("did not preview the original order: %+v", original)
	}
	steps := []GitRebaseStep{{Commit: second}, {Commit: head, Action: GitRebaseDrop}, {Commit: first}}
	review := rebasePlanTest(t, service, selection, steps)
	if !review.Changed || review.Token == original.Token || review.Rows[1].Subject != "third" {
		t.Fatalf("did not review the final plan: %+v", review)
	}
	if gitLogRun(t, root, "rev-parse", "HEAD") != head {
		t.Fatal("preview changed HEAD")
	}
	changed := []GitRebaseStep{{Commit: second}, {Commit: head}, {Commit: first}}
	if _, err := service.ApplyRebasePlan(t.Context(), selection, changed, review.Token); !errors.Is(err, ErrGitRebasePlanStale) {
		t.Fatalf("allowed a different plan: %v", err)
	}
	for _, bad := range [][]GitRebaseStep{
		{{Commit: second}, {Commit: head}},
		{{Commit: second}, {Commit: head}, {Commit: head}},
		{{Commit: second}, {Commit: head}, {Commit: "exec false"}},
	} {
		if _, err := service.PreviewRebasePlan(t.Context(), selection, bad); !errors.Is(err, ErrGitRebasePlanStale) {
			t.Fatalf("accepted invalid plan %v: %v", bad, err)
		}
	}
	gitLogRun(t, root, "switch", "-c", "same-head")
	if _, err := service.ApplyRebasePlan(t.Context(), selection, steps, review.Token); !errors.Is(err, ErrGitRebasePlanStale) {
		t.Fatalf("allowed a different branch with the same HEAD: %v", err)
	}
	gitLogRun(t, root, "switch", "main")
	if err := os.WriteFile(filepath.Join(root, "first.txt"), []byte("modified\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := service.ApplyRebasePlan(t.Context(), selection, steps, review.Token); err == nil || !strings.Contains(err.Error(), "clean working files") {
		t.Fatalf("allowed modified working files: %v", err)
	}
	originalFile := gitLogRun(t, root, "show", "HEAD:first.txt")
	gitActionOK(t, os.WriteFile(filepath.Join(root, "first.txt"), []byte(originalFile+"\n"), 0o600))
	if gitLogRun(t, root, "rev-parse", "HEAD") != head {
		t.Fatal("rejected action changed HEAD")
	}
	result, err := service.ApplyRebasePlan(t.Context(), selection, steps, review.Token)
	gitActionOK(t, err)
	if len(result.Conflicts) != 0 || gitLogRun(t, root, "log", "--format=%s", "--reverse", base+"..HEAD") != "second\nfirst" || gitLogRun(t, root, "rev-parse", "keep") != second {
		t.Fatalf("wrong history after rebase: %+v", result)
	}
	if _, err := os.Stat(filepath.Join(root, "third.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the dropped commit still affects the working tree: %v", err)
	}
}

func TestGitRebasePlanConflictRecovery(t *testing.T) {
	for _, abort := range []bool{false, true} {
		name := "continue"
		if abort {
			name = "abort"
		}
		t.Run(name, func(t *testing.T) {
			root := gitLogFixture(t)
			base := gitLogCommit(t, root, "Alice", "2024-02-01", "base", "file.txt")
			first := gitLogCommit(t, root, "Alice", "2024-02-02", "first", "file.txt")
			second := gitLogCommit(t, root, "Alice", "2024-02-03", "second", "file.txt")
			head := gitLogCommit(t, root, "Alice", "2024-02-04", "third", "third.txt")
			selection := GitRebaseSelection{Branch: "main", Base: base, Head: head}
			steps := []GitRebaseStep{{Commit: second}, {Commit: first, Action: GitRebaseDrop}, {Commit: head}}
			service := NewGitService(root)
			plan := rebasePlanTest(t, service, selection, steps)
			result, err := service.ApplyRebasePlan(t.Context(), selection, steps, plan.Token)
			gitActionOK(t, err)
			if len(result.Conflicts) != 1 || result.Conflicts[0] != "file.txt" {
				t.Fatalf("did not stop at conflict: %+v", result)
			}
			snapshot, err := service.Snapshot(t.Context())
			gitActionOK(t, err)
			if snapshot.Operation != GitOperationRebase {
				t.Fatal("rebase does not offer normal operation recovery")
			}
			service = NewGitService(root) // Recover from Git's files, not memory.
			if abort {
				gitActionOK(t, service.AbortOperation(t.Context()))
				if gitLogRun(t, root, "rev-parse", "HEAD") != head {
					t.Fatal("abort did not restore the original branch")
				}
			} else {
				gitActionOK(t, os.WriteFile(filepath.Join(root, "file.txt"), []byte("resolved\n"), 0o600))
				gitLogRun(t, root, "add", "file.txt")
				todo := filepath.Join(root, ".git", "rebase-merge", "git-rebase-todo")
				original, err := os.ReadFile(todo)
				gitActionOK(t, err)
				gitActionOK(t, os.WriteFile(todo, append(append([]byte(nil), original...), []byte("exec false\n")...), 0o600))
				if err := service.ContinueOperation(t.Context()); err == nil || !strings.Contains(err.Error(), "instructions changed") {
					t.Fatalf("continue accepted changed instructions: %v", err)
				}
				gitActionOK(t, os.WriteFile(todo, original, 0o600))
				gitActionOK(t, service.ContinueOperation(t.Context()))
				if gitLogRun(t, root, "log", "--format=%s", "--reverse", base+"..HEAD") != "second\nthird" || gitLogRun(t, root, "show", "HEAD:file.txt") != "resolved" {
					t.Fatal("continue did not keep the resolution and finish the reviewed plan")
				}
			}
			if gitLogRun(t, root, "status", "--porcelain") != "" || gitLogRun(t, root, "branch", "--show-current") != "main" {
				t.Fatal("recovery left the wrong state")
			}
		})
	}
}

func TestGitRebasePlanExactWorktreeAndLinearRange(t *testing.T) {
	root := gitLogFixture(t)
	base := gitLogCommit(t, root, "Alice", "2024-02-01", "base", "base.txt")
	first := gitLogCommit(t, root, "Alice", "2024-02-02", "first", "first.txt")
	head := gitLogCommit(t, root, "Alice", "2024-02-03", "second", "second.txt")
	linked := filepath.Join(t.TempDir(), "linked with spaces")
	gitLogRun(t, root, "worktree", "add", "-b", "topic'quoted", linked, head)
	steps := []GitRebaseStep{{Commit: head}, {Commit: first}}
	selection := GitRebaseSelection{Branch: "topic'quoted", Base: base, Head: head}
	plan := rebasePlanTest(t, NewGitService(linked), selection, steps)
	main := NewGitService(root)
	mainSelection := GitRebaseSelection{Branch: "main", Base: base, Head: head}
	if _, err := main.ApplyRebasePlan(t.Context(), mainSelection, steps, plan.Token); !errors.Is(err, ErrGitRebasePlanStale) {
		t.Fatalf("reused a token in another worktree: %v", err)
	}
	_, err := NewGitService(linked).ApplyRebasePlan(t.Context(), selection, steps, plan.Token)
	gitActionOK(t, err)
	if gitLogRun(t, root, "rev-parse", "HEAD") != head || gitLogRun(t, linked, "log", "--format=%s", "--reverse", base+"..HEAD") != "second\nfirst" {
		t.Fatal("rebase did not limit its effects to the selected worktree")
	}
	gitLogRun(t, root, "merge", "--no-ff", "topic'quoted", "-m", "merge")
	mainSelection.Head = gitLogRun(t, root, "rev-parse", "HEAD")
	if _, err := main.PreviewRebasePlan(t.Context(), mainSelection, nil); err == nil || !strings.Contains(err.Error(), "no merges") {
		t.Fatalf("review accepted a merge in the plan: %v", err)
	}
}
