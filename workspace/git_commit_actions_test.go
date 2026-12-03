package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func previewCommitTest(t *testing.T, service *GitService, selection GitCommitSelection) GitCommitActionPreview {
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
	service := NewGitService(root)
	pick := GitCommitSelection{Action: GitCommitCherryPick, Branch: "main", Commit: commit, Head: base}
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
	revert := GitCommitSelection{Action: GitCommitRevert, Branch: "main", Commit: picked, Head: picked}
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
	service := NewGitService(root)
	revert := GitCommitSelection{Action: GitCommitRevert, Branch: "main", Commit: head, Head: head}
	preview := previewCommitTest(t, service, revert)
	gitLogRun(t, root, "switch", "-c", "same-head")
	if _, err := service.ApplyCommitAction(t.Context(), revert, preview.Token, ""); !errors.Is(err, ErrGitCommitActionStale) {
		t.Fatalf("allowed a different branch with the same HEAD: %v", err)
	}
	gitLogRun(t, root, "switch", "main")
	gitActionOK(t, os.WriteFile(filepath.Join(root, "file.txt"), []byte("first\n"), 0o600))
	if _, err := service.ApplyCommitAction(t.Context(), revert, preview.Token, ""); err == nil || !strings.Contains(err.Error(), "clean working files") {
		t.Fatalf("allowed new working changes: %v", err)
	}
	gitLogRun(t, root, "add", "file.txt")
	amend := GitCommitSelection{Action: GitCommitAmend, Branch: "main", Commit: head, Head: head}
	preview = previewCommitTest(t, service, amend)
	if preview.Staged != 1 || preview.Message != "base\n" {
		t.Fatalf("wrong amend preview: %+v", preview)
	}
	gitActionOK(t, os.WriteFile(filepath.Join(root, "file.txt"), []byte("second\n"), 0o600))
	gitLogRun(t, root, "add", "file.txt")
	if _, err := service.ApplyCommitAction(t.Context(), amend, preview.Token, "amended"); !errors.Is(err, ErrGitCommitActionStale) {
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
	service := NewGitService(root)
	pick := GitCommitSelection{Action: GitCommitCherryPick, Branch: "main", Commit: commit, Head: head}
	preview := previewCommitTest(t, service, pick)
	result, err := service.ApplyCommitAction(t.Context(), pick, preview.Token, "")
	gitActionOK(t, err)
	if len(result.Conflicts) != 1 || result.Conflicts[0] != "file.txt" {
		t.Fatalf("conflict is not surfaced: %+v", result)
	}
	if snapshot, err := service.Snapshot(t.Context()); err != nil || snapshot.Operation != GitOperationCherryPick {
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
	service := NewGitService(root)
	amend := GitCommitSelection{Action: GitCommitAmend, Branch: "main", Commit: head, Head: head}
	gitActionOK(t, os.WriteFile(filepath.Join(root, "empty.txt"), nil, 0o600))
	gitLogRun(t, root, "add", "--intent-to-add", "empty.txt")
	preview := previewCommitTest(t, service, amend)
	if preview.Staged != 0 {
		t.Fatalf("intent to add is not a staged file: %+v", preview)
	}
	gitLogRun(t, root, "add", "empty.txt")
	if _, err := service.ApplyCommitAction(t.Context(), amend, preview.Token, "updated"); !errors.Is(err, ErrGitCommitActionStale) {
		t.Fatalf("accepted a newly staged empty file: %v", err)
	}
}

func TestGitCommitActionsAmendPreviewDoesNotWalkWorktree(t *testing.T) {
	root := gitLogFixture(t)
	head := gitLogCommit(t, root, "Alice", "2024-02-01", "base", "file.txt")
	gitLogRun(t, root, "mv", "file.txt", "renamed file.txt")
	trace := filepath.Join(t.TempDir(), "git-trace.log")
	t.Setenv("GIT_TRACE", filepath.ToSlash(trace))
	selection := GitCommitSelection{Action: GitCommitAmend, Branch: "main", Commit: head, Head: head}
	preview := previewCommitTest(t, NewGitService(root), selection)
	if preview.Staged != 2 || !strings.Contains(preview.Message, "base") {
		t.Fatalf("amend did not preview the staged removal and addition: %+v", preview)
	}
	data, err := os.ReadFile(trace)
	gitActionOK(t, err)
	if !strings.Contains(string(data), "ls-files --unmerged") || strings.Contains(string(data), " status ") {
		t.Fatalf("amend must check the index, not walk working files:\n%s", data)
	}
}
