package workspace

import (
	"os"
	"path/filepath"
	"testing"
)

func TestGitMergeAndPullOptionsHonorReviewedCommitMode(t *testing.T) {
	for _, pull := range []bool{false, true} {
		for _, strategy := range []GitPullStrategy{GitMergeAlways, GitMergeReview, GitMergeSquash, GitPullFastForward} {
			name := "merge"
			if pull {
				name = "pull"
			}
			t.Run(name+"/"+string(strategy), func(t *testing.T) {
				root := gitLogFixture(t)
				base := gitLogCommit(t, root, "A", "2024-01-01", "base", "base")
				gitLogRun(t, root, "switch", "-c", "topic")
				tip := gitLogCommit(t, root, "A", "2024-01-02", "change", "added")
				gitLogRun(t, root, "switch", "main")
				service := NewGitService(root)
				var err error
				if pull {
					gitLogRun(t, root, "remote", "add", "test", root)
					_, err = service.PullRemote(t.Context(), "test", "topic", strategy)
				} else {
					_, err = service.MergeWithStrategy(t.Context(), tip, strategy)
				}
				if err != nil {
					t.Fatal(err)
				}
				head := gitLogRun(t, root, "rev-parse", "HEAD")
				switch strategy {
				case GitMergeAlways:
					if head == base || head == tip || gitLogRun(t, root, "rev-parse", "HEAD^2") != tip {
						t.Fatalf("expected two-parent merge, got %s", head)
					}
				case GitPullFastForward:
					if head != tip {
						t.Fatalf("not fast-forwarded: %s", head)
					}
				default:
					if head != base || gitLogRun(t, root, "diff", "--cached", "--name-only") != "added" {
						t.Fatal("expected staged changes without a new commit")
					}
					_, err = os.Stat(filepath.Join(root, ".git", "MERGE_HEAD"))
					if (err == nil) != (strategy == GitMergeReview) {
						t.Fatalf("unexpected merge state: %v", err)
					}
				}
			})
		}
	}
}
