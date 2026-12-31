package gitrepo

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func previewCommitTest(t *testing.T, service *Service, selection CommitSelection) CommitActionPreview {
	t.Helper()
	preview, err := service.PreviewCommitAction(t.Context(), selection)
	gitActionOK(t, err)
	if preview.Token == "" {
		t.Fatal("preview missing token")
	}
	return preview
}

func TestGitCommitActionsCherryPickAndRevert(t *testing.T) {
	root := gitLogFixture(t)
	base := gitLogCommit(t, root, "Alice", "2024-02-01", "base", "base.txt")
	gitLogRun(t, root, "switch", "-c", "topic")
	commit := gitLogCommit(t, root, "Alice", "2024-02-02", "feature", "feature.txt")
	gitLogRun(t, root, "switch", "main")
	service := New(root)
	pick := CommitSelection{Action: CommitCherryPick, Branch: "main", Commit: commit, Head: base}
	preview := previewCommitTest(t, service, pick)
	if gitLogRun(t, root, "rev-parse", "HEAD") != base {
		t.Fatal("preview changed HEAD")
	}
	_, err := service.ApplyCommitAction(t.Context(), pick, preview.Token, "")
	gitActionOK(t, err)
	picked := gitLogRun(t, root, "rev-parse", "HEAD")
	if gitLogRun(t, root, "rev-parse", "HEAD^") != base || gitLogRun(t, root, "rev-parse", "HEAD^{tree}") != gitLogRun(t, root, "rev-parse", "topic^{tree}") {
		t.Fatal("cherry-pick did not copy the selected change onto main")
	}
	revert := CommitSelection{Action: CommitRevert, Branch: "main", Commit: picked, Head: picked}
	preview = previewCommitTest(t, service, revert)
	_, err = service.ApplyCommitAction(t.Context(), revert, preview.Token, "")
	gitActionOK(t, err)
	if gitLogRun(t, root, "rev-parse", "HEAD^") != picked || gitLogRun(t, root, "rev-parse", "HEAD^{tree}") != gitLogRun(t, root, "rev-parse", base+"^{tree}") {
		t.Fatal("revert did not create an inverse commit")
	}
	if gitLogRun(t, root, "rev-parse", "topic") != commit {
		t.Fatal("commit actions changed the source branch")
	}
}

func TestGitCommitActionsGuardBranchCleanlinessAndIndex(t *testing.T) {
	root := gitLogFixture(t)
	head := gitLogCommit(t, root, "Alice", "2024-02-01", "base", "file.txt")
	service := New(root)
	revert := CommitSelection{Action: CommitRevert, Branch: "main", Commit: head, Head: head}
	preview := previewCommitTest(t, service, revert)
	gitLogRun(t, root, "switch", "-c", "same-head")
	if _, err := service.ApplyCommitAction(t.Context(), revert, preview.Token, ""); !errors.Is(err, ErrCommitActionStale) {
		t.Fatalf("allowed a different branch with the same HEAD: %v", err)
	}
	gitLogRun(t, root, "switch", "main")
	gitActionOK(t, os.WriteFile(filepath.Join(root, "file.txt"), []byte("first\n"), 0o600))
	if _, err := service.ApplyCommitAction(t.Context(), revert, preview.Token, ""); err == nil || !strings.Contains(err.Error(), "clean working files") {
		t.Fatalf("allowed new working changes: %v", err)
	}
	gitLogRun(t, root, "add", "file.txt")
	amend := CommitSelection{Action: CommitAmend, Branch: "main", Commit: head, Head: head}
	preview = previewCommitTest(t, service, amend)
	if preview.Staged != 1 || preview.Message != "base\n" {
		t.Fatalf("wrong amend preview: %+v", preview)
	}
	gitActionOK(t, os.WriteFile(filepath.Join(root, "file.txt"), []byte("second\n"), 0o600))
	gitLogRun(t, root, "add", "file.txt")
	if _, err := service.ApplyCommitAction(t.Context(), amend, preview.Token, "amended"); !errors.Is(err, ErrCommitActionStale) {
		t.Fatalf("allowed new staged content at the same path: %v", err)
	}
	if gitLogRun(t, root, "rev-parse", "HEAD") != head {
		t.Fatal("rejected action changed HEAD")
	}
	preview = previewCommitTest(t, service, amend)
	gitActionOK(t, os.WriteFile(filepath.Join(root, "file.txt"), []byte("unstaged\n"), 0o600))
	_, err := service.ApplyCommitAction(t.Context(), amend, preview.Token, "amended\n\nBody")
	gitActionOK(t, err)
	if gitLogRun(t, root, "show", "HEAD:file.txt") != "second" || gitLogRun(t, root, "log", "-1", "--format=%B") != "amended\n\nBody" || gitLogRun(t, root, "rev-list", "--count", "HEAD") != "1" {
		t.Fatal("amend did not replace HEAD with the reviewed index and message")
	}
	if actual, err := os.ReadFile(filepath.Join(root, "file.txt")); err != nil || string(actual) != "unstaged\n" {
		t.Fatalf("amend changed the unstaged file: %q, %v", actual, err)
	}
}

func TestGitCommitActionsConflictAndAbort(t *testing.T) {
	root := gitLogFixture(t)
	gitLogCommit(t, root, "Alice", "2024-02-01", "base", "file.txt")
	gitLogRun(t, root, "switch", "-c", "topic")
	commit := gitLogCommit(t, root, "Alice", "2024-02-02", "topic", "file.txt")
	gitLogRun(t, root, "switch", "main")
	head := gitLogCommit(t, root, "Alice", "2024-02-03", "main", "file.txt")
	service := New(root)
	pick := CommitSelection{Action: CommitCherryPick, Branch: "main", Commit: commit, Head: head}
	preview := previewCommitTest(t, service, pick)
	result, err := service.ApplyCommitAction(t.Context(), pick, preview.Token, "")
	gitActionOK(t, err)
	if len(result.Conflicts) != 1 || result.Conflicts[0] != "file.txt" {
		t.Fatalf("conflict is not surfaced: %+v", result)
	}
	if snapshot, err := service.Snapshot(t.Context()); err != nil || snapshot.Operation != OperationCherryPick {
		t.Fatalf("conflict recovery not available: %+v, %v", snapshot, err)
	}
	if _, err := service.PreviewCommitAction(t.Context(), pick); err == nil || !strings.Contains(err.Error(), "operation is in progress") {
		t.Fatalf("accepted concurrent Git operation: %v", err)
	}
	gitActionOK(t, service.AbortOperation(t.Context()))
	if gitLogRun(t, root, "status", "--porcelain") != "" || gitLogRun(t, root, "rev-parse", "HEAD") != head {
		t.Fatal("abort did not restore the clean destination")
	}
}

func TestGitCommitActionsRejectChangedIntentToAdd(t *testing.T) {
	root := gitLogFixture(t)
	head := gitLogCommit(t, root, "Alice", "2024-02-01", "base", "file.txt")
	service := New(root)
	amend := CommitSelection{Action: CommitAmend, Branch: "main", Commit: head, Head: head}
	gitActionOK(t, os.WriteFile(filepath.Join(root, "empty.txt"), nil, 0o600))
	gitLogRun(t, root, "add", "--intent-to-add", "empty.txt")
	preview := previewCommitTest(t, service, amend)
	if preview.Staged != 0 {
		t.Fatalf("intent to add is not a staged file: %+v", preview)
	}
	gitLogRun(t, root, "add", "empty.txt")
	if _, err := service.ApplyCommitAction(t.Context(), amend, preview.Token, "updated"); !errors.Is(err, ErrCommitActionStale) {
		t.Fatalf("accepted a newly staged empty file: %v", err)
	}
}

func TestGitCommitActionsAmendPreviewDoesNotWalkWorktree(t *testing.T) {
	root := gitLogFixture(t)
	head := gitLogCommit(t, root, "Alice", "2024-02-01", "base", "file.txt")
	gitLogRun(t, root, "mv", "file.txt", "renamed file.txt")
	trace := filepath.Join(t.TempDir(), "git-trace.log")
	t.Setenv("GIT_TRACE", filepath.ToSlash(trace))
	selection := CommitSelection{Action: CommitAmend, Branch: "main", Commit: head, Head: head}
	preview := previewCommitTest(t, New(root), selection)
	if preview.Staged != 2 || !strings.Contains(preview.Message, "base") {
		t.Fatalf("amend did not preview the staged removal and addition: %+v", preview)
	}
	data, err := os.ReadFile(trace)
	gitActionOK(t, err)
	if !strings.Contains(string(data), "ls-files --unmerged") || strings.Contains(string(data), " status ") {
		t.Fatalf("amend must check the index, not walk working files:\n%s", data)
	}
}

func TestGitCommitActionsOrderedSet(t *testing.T) {
	root := gitLogFixture(t)
	base := gitLogCommit(t, root, "Alice", "2024-01-01", "base", "file")
	gitLogRun(t, root, "switch", "-c", "topic")
	// Deliberately skew the dates: the dependency, not a local clock, wins.
	first := gitLogCommit(t, root, "Alice", "2024-01-04", "first", "file")
	gitLogCommit(t, root, "Alice", "2024-01-02", "unselected", "other")
	second := gitLogCommit(t, root, "Alice", "2024-01-03", "second", "file")
	third := gitLogCommit(t, root, "Alice", "2024-01-03", "third", "file")
	gitLogRun(t, root, "switch", "main")
	s := New(root)
	ctx := t.Context()
	selection := CommitSelection{Head: base, Branch: "main", Action: CommitCherryPick, Commits: []string{third, first, second}}
	preview := previewCommitTest(t, s, selection)
	if !slices.Equal(preview.Commits, []string{first, second, third}) || selection.Commits[0] != third || gitLogRun(t, root, "rev-parse", "HEAD") != base {
		t.Fatal(selection, preview)
	}
	selection.Commits[0] = base
	if preview.Commits[2] != third {
		t.Fatal("preview aliases input")
	}
	if _, err := s.ApplyCommitAction(ctx, selection, preview.Token, ""); !errors.Is(err, ErrCommitActionStale) {
		t.Fatal("changed set", err)
	}
	selection.Commits = []string{second, third, first}
	if previewCommitTest(t, s, selection).Token != preview.Token {
		t.Fatal("caller order changed the reviewed set")
	}
	result, err := s.ApplyCommitAction(ctx, selection, preview.Token, "")
	gitActionOK(t, err)
	if len(result.Conflicts) != 0 || gitLogRun(t, root, "log", "-3", "--format=%s") != "third\nsecond\nfirst" || gitLogRun(t, root, "show", "HEAD:file") != "third" || gitLogRun(t, root, "ls-files", "other") != "" {
		t.Fatal(result)
	}
	if _, err = s.ApplyCommitAction(ctx, selection, preview.Token, ""); !errors.Is(err, ErrCommitActionStale) {
		t.Fatal("replay", err)
	}
	hashes := strings.Fields(gitLogRun(t, root, "rev-list", "-3", "HEAD"))
	undo := CommitSelection{Head: hashes[0], Branch: "main", Action: CommitRevert, Commits: []string{hashes[2], hashes[0], hashes[1]}}
	preview = previewCommitTest(t, s, undo)
	if !slices.Equal(preview.Commits, hashes) {
		t.Fatal(preview)
	}
	result, err = s.ApplyCommitAction(ctx, undo, preview.Token, "")
	gitActionOK(t, err)
	if len(result.Conflicts) != 0 || gitLogRun(t, root, "rev-parse", "HEAD^{tree}") != gitLogRun(t, root, "rev-parse", base+"^{tree}") || gitLogRun(t, root, "rev-list", "--count", base+"..HEAD") != "6" {
		t.Fatal(result)
	}
}

func TestGitCommitActionsSecondConflict(t *testing.T) {
	root := gitLogFixture(t)
	ctx := t.Context()
	s := New(root)
	gitLogCommit(t, root, "Alice", "2024-01-01", "base", "shared")
	gitLogRun(t, root, "switch", "-c", "topic")
	first := gitLogCommit(t, root, "Alice", "2024-01-02", "first", "a")
	second := gitLogCommit(t, root, "Alice", "2024-01-03", "second", "shared")
	third := gitLogCommit(t, root, "Alice", "2024-01-04", "third", "b")
	gitLogRun(t, root, "switch", "main")
	head := gitLogCommit(t, root, "Alice", "2024-01-05", "ours", "shared")
	pick := CommitSelection{Head: head, Branch: "main", Action: CommitCherryPick, Commits: []string{second, third, first}}
	preview := previewCommitTest(t, s, pick)
	for _, abort := range []bool{true, false} {
		result, err := s.ApplyCommitAction(ctx, pick, preview.Token, "")
		gitActionOK(t, err)
		if !slices.Equal(result.Conflicts, []string{"shared"}) || gitLogRun(t, root, "rev-parse", "CHERRY_PICK_HEAD") != second || gitLogRun(t, root, "rev-parse", "HEAD^") != head || gitLogRun(t, root, "ls-files", "b") != "" {
			t.Fatal(result)
		}
		if _, err = s.PreviewCommitAction(ctx, pick); err == nil {
			t.Fatal("nested operation")
		}
		if abort {
			gitActionOK(t, s.AbortOperation(ctx))
			if gitLogRun(t, root, "rev-parse", "HEAD") != head || gitLogRun(t, root, "status", "--porcelain") != "" || gitLogRun(t, root, "show", "HEAD:shared") != "ours" {
				t.Fatal("abort lost the original state")
			}
		} else {
			gitActionOK(t, os.WriteFile(filepath.Join(root, "shared"), []byte("resolved\n"), 0600))
			gitLogRun(t, root, "add", "shared")
			gitActionOK(t, s.ContinueOperation(ctx))
			if gitLogRun(t, root, "show", "HEAD:b") != "third" || gitLogRun(t, root, "show", "HEAD:shared") != "resolved" || gitLogRun(t, root, "rev-parse", "HEAD~3") != head || gitLogRun(t, root, "status", "--porcelain") != "" {
				t.Fatal("continue lost the remaining commit")
			}
		}
	}
}

func TestGitCommitActionsRejectUnsafeSet(t *testing.T) {
	root := gitLogFixture(t)
	ctx := t.Context()
	s := New(root)
	head := gitLogCommit(t, root, "Alice", "2024-01-01", "base", "file")
	gitLogRun(t, root, "switch", "-c", "topic")
	first := gitLogCommit(t, root, "Alice", "2024-01-02", "first", "a")
	gitLogRun(t, root, "switch", "-c", "nested")
	second := gitLogCommit(t, root, "Alice", "2024-01-03", "second", "b")
	gitLogRun(t, root, "switch", "topic")
	gitLogRun(t, root, "merge", "--no-ff", "nested", "-m", "merge")
	merge := gitLogRun(t, root, "rev-parse", "HEAD")
	gitLogRun(t, root, "switch", "main")
	pick := CommitSelection{Head: head, Branch: "main", Action: CommitCherryPick, Commits: []string{first, second}}
	preview := previewCommitTest(t, s, pick)
	for _, batch := range [][]string{{first, merge}, {first, first}, {first, "--quit"}, {first, strings.Repeat("0", 40)}} {
		bad := pick
		bad.Commits = batch
		if _, err := s.PreviewCommitAction(ctx, bad); err == nil {
			t.Fatal("accepted", batch)
		}
	}
	mixed := pick
	mixed.Commit = first
	if _, err := s.PreviewCommitAction(ctx, mixed); err == nil {
		t.Fatal("accepted singular and plural")
	}
	mixed = pick
	mixed.Action = CommitReset
	if _, err := s.PreviewCommitAction(ctx, mixed); err == nil {
		t.Fatal("accepted unrelated action")
	}
	gitActionOK(t, os.WriteFile(filepath.Join(root, "dirty"), []byte("untracked"), 0600))
	if _, err := s.ApplyCommitAction(ctx, pick, preview.Token, ""); err == nil || gitLogRun(t, root, "rev-parse", "HEAD") != head {
		t.Fatal("dirty apply", err)
	}
}

func TestGitCommitActionsRevertSecondConflictAbort(t *testing.T) {
	root := gitLogFixture(t)
	ctx := t.Context()
	s := New(root)
	gitLogCommit(t, root, "Alice", "2024-01-01", "base", "shared")
	first := gitLogCommit(t, root, "Alice", "2024-01-02", "first", "a")
	second := gitLogCommit(t, root, "Alice", "2024-01-03", "second", "shared")
	third := gitLogCommit(t, root, "Alice", "2024-01-04", "third", "b")
	head := gitLogCommit(t, root, "Alice", "2024-01-05", "ours", "shared")
	revert := CommitSelection{Head: head, Branch: "main", Action: CommitRevert, Commits: []string{first, third, second}}
	preview := previewCommitTest(t, s, revert)
	result, err := s.ApplyCommitAction(ctx, revert, preview.Token, "")
	gitActionOK(t, err)
	if !slices.Equal(result.Conflicts, []string{"shared"}) || gitLogRun(t, root, "rev-parse", "REVERT_HEAD") != second || gitLogRun(t, root, "rev-parse", "HEAD^") != head || gitLogRun(t, root, "ls-files", "b") != "" {
		t.Fatal(result)
	}
	gitActionOK(t, s.AbortOperation(ctx))
	if gitLogRun(t, root, "rev-parse", "HEAD") != head || gitLogRun(t, root, "status", "--porcelain") != "" || gitLogRun(t, root, "show", "HEAD:b") != "third" {
		t.Fatal("revert abort did not restore original destination")
	}
}
