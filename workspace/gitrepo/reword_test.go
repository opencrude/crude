package gitrepo

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A new message for an old commit keeps the files, the authors, the dates, the
// merges and every uncommitted change. Only the IDs from that commit on change.
func TestRewordAnOldCommitKeepsEverythingElse(t *testing.T) {
	root := gitLogFixture(t)
	base := gitLogCommit(t, root, "Alice", "2024-02-01", "base", "base.txt")
	target := gitLogCommit(t, root, "Bob", "2024-02-02", "typo in the mesage", "a.txt")
	gitLogRun(t, root, "switch", "-c", "side")
	gitLogCommit(t, root, "Carol", "2024-02-03", "side work", "side.txt")
	gitLogRun(t, root, "switch", "main")
	gitLogCommit(t, root, "Dave", "2024-02-04", "more", "b.txt")
	gitLogRun(t, root, "merge", "--no-ff", "-m", "merge side", "side")
	head := gitLogRun(t, root, "rev-parse", "HEAD")
	gitActionOK(t, os.WriteFile(filepath.Join(root, "a.txt"), []byte("staged\n"), 0o600))
	gitLogRun(t, root, "add", "a.txt")
	gitActionOK(t, os.WriteFile(filepath.Join(root, "b.txt"), []byte("not staged\n"), 0o600))
	const facts = "--format=%T %an %ae %at %cn %ct"
	before, status := gitLogRun(t, root, "log", "--topo-order", facts), gitLogRun(t, root, "status", "--porcelain")

	service := New(root)
	selection := CommitSelection{Action: CommitReword, Branch: "main", Commit: target, Head: head}
	preview := previewCommitTest(t, service, selection)
	if strings.TrimSpace(preview.Message) != "typo in the mesage" || preview.Rewrites != 4 || preview.Published != "" {
		t.Fatalf("preview %+v", preview)
	}
	_, err := service.ApplyCommitAction(t.Context(), selection, preview.Token, "Fix the message\n\nWith a body.")
	gitActionOK(t, err)

	subjects := gitLogRun(t, root, "log", "--topo-order", "--format=%s")
	for _, want := range []string{"merge side", "side work", "more", "Fix the message", "base"} {
		if !strings.Contains(subjects, want) {
			t.Fatalf("history lost %q:\n%s", want, subjects)
		}
	}
	if strings.Contains(subjects, "mesage") || gitLogRun(t, root, "log", "-1", "--format=%B", ":/Fix the message") != "Fix the message\n\nWith a body." {
		t.Fatalf("message was not replaced:\n%s", subjects)
	}
	if after := gitLogRun(t, root, "log", "--topo-order", facts); after != before {
		t.Fatalf("files, people or dates changed:\n%s\nwant:\n%s", after, before)
	}
	if after := gitLogRun(t, root, "status", "--porcelain"); after != status {
		t.Fatalf("uncommitted changes became %q, want %q", after, status)
	}
	if parents := strings.Fields(gitLogRun(t, root, "log", "-1", "--format=%P")); len(parents) != 2 {
		t.Fatalf("the merge has parents %v", parents)
	}
	if gitLogRun(t, root, "merge-base", "--is-ancestor", base, "HEAD") != "" || gitLogRun(t, root, "fsck", "--no-dangling", "--no-progress") != "" {
		t.Fatal("the new history is not sound")
	}
	if gitLogRun(t, root, "rev-parse", "main@{1}") != head {
		t.Fatal("the old history is not in the reflog")
	}
}

func TestRewordNamesTheRemoteBranchAndRefusesOtherBranches(t *testing.T) {
	root := gitLogFixture(t)
	pushed := gitLogCommit(t, root, "Alice", "2024-02-01", "pushed", "a.txt")
	gitLogRun(t, root, "update-ref", "refs/remotes/origin/main", pushed)
	head := gitLogCommit(t, root, "Alice", "2024-02-02", "local", "b.txt")
	gitLogRun(t, root, "switch", "-c", "other", pushed)
	elsewhere := gitLogCommit(t, root, "Alice", "2024-02-03", "elsewhere", "c.txt")
	gitLogRun(t, root, "switch", "main")
	service := New(root)
	for commit, want := range map[string]string{pushed: "origin/main", head: ""} {
		preview := previewCommitTest(t, service, CommitSelection{Action: CommitReword, Branch: "main", Commit: commit, Head: head})
		if preview.Published != want {
			t.Fatalf("published on %q, want %q", preview.Published, want)
		}
	}
	if _, err := service.PreviewCommitAction(t.Context(), CommitSelection{Action: CommitReword, Branch: "main", Commit: elsewhere, Head: head}); err == nil || !strings.Contains(err.Error(), "not on main") {
		t.Fatalf("accepted a commit of another branch: %v", err)
	}
}

// Git does not count the difference to the upstream when it is asked not to,
// and says so with "+? -?". That is the usual state before a push.
func TestRevertWorksOnABranchAheadOfItsUpstream(t *testing.T) {
	root := gitLogFixture(t)
	base := gitLogCommit(t, root, "Alice", "2024-02-01", "base", "base.txt")
	gitLogRun(t, root, "config", "remote.origin.url", filepath.ToSlash(t.TempDir()))
	gitLogRun(t, root, "config", "remote.origin.fetch", "+refs/heads/*:refs/remotes/origin/*")
	gitLogRun(t, root, "update-ref", "refs/remotes/origin/main", base)
	gitLogRun(t, root, "branch", "--set-upstream-to=origin/main", "main")
	head := gitLogCommit(t, root, "Alice", "2024-02-02", "ahead", "file.txt")
	service := New(root)
	selection := CommitSelection{Action: CommitRevert, Branch: "main", Commit: head, Head: head}
	preview := previewCommitTest(t, service, selection)
	_, err := service.ApplyCommitAction(t.Context(), selection, preview.Token, "")
	gitActionOK(t, err)
	if gitLogRun(t, root, "rev-parse", "HEAD^{tree}") != gitLogRun(t, root, "rev-parse", base+"^{tree}") {
		t.Fatal("revert did not take the change back")
	}
}
