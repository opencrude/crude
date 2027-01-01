package gitrepo

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"crude/workspace/localhistory"
)

func TestReviewedCommitExtract(t *testing.T) {
	for _, mode := range []ExtractMode{DropStaged, SplitAfter, DropFiles} {
		t.Run(string(mode), func(t *testing.T) {
			root := gitLogFixture(t)
			ctx := t.Context()
			const name = "été 1.txt"
			const orig = "old\ncontext\ntwo\n"
			const now = "one\ncontext\nnew\n"
			const want = "old\ncontext\nnew\n"
			gitLogRun(t, root, "config", "core.autocrlf", "false")
			writeGitLineHistoryFile(t, root, name, orig, "base")
			gitActionOK(t, os.WriteFile(filepath.Join(root, "added"), []byte("new file\n"), 0644))
			gitLogRun(t, root, "add", "added")
			commit := writeGitLineHistoryFile(t, root, name, now, "two changes")
			gitLogRun(t, root, "update-ref", "refs/remotes/origin/shared", commit)
			head := gitLogCommit(t, root, "A", "2024-01-03", "later", "another")
			write := func(path, text string) {
				t.Helper()
				gitActionOK(t, os.WriteFile(filepath.Join(root, path), []byte(text), 0644))
			}
			write("another", "staged\n")
			gitLogRun(t, root, "add", "another")
			write("another", "unstaged\n")
			s := New(root)
			in := CommitExtract{Mode: mode, Commit: commit, Files: []ExtractFile{{Path: name, Ranges: []HunkRange{{0, 1, 0, 1}}}, {Path: "added"}}}
			if mode == SplitAfter {
				in.Message = "split — 部分"
			}
			store, err := localhistory.Open(filepath.Join(t.TempDir(), "history"), root)
			gitActionOK(t, err)
			defer store.Close()
			v, err := s.PreviewCommitExtract(ctx, in)
			gitActionOK(t, err)
			if len(v.Commits) != 2 || !v.Commits[0].Published || v.Commits[1].Published {
				t.Fatalf("publication: %+v", v)
			}
			write("another", "newer\n")
			if _, err = s.ApplyCommitExtract(ctx, store, nil, in, v.Token); !errors.Is(err, ErrRewriteStale) {
				t.Fatalf("stale: %v", err)
			}
			write("another", "unstaged\n")
			idx := func() []byte { b, e := os.ReadFile(filepath.Join(root, ".git", "index")); gitActionOK(t, e); return b }
			old := idx()
			guarded := false
			result, err := s.ApplyCommitExtract(ctx, store, func(_ context.Context, paths []string, fn func() error) error { guarded = len(paths) == 2; return fn() }, in, v.Token)
			gitActionOK(t, err)
			if gitLogRun(t, root, "rev-parse", result.RecoveryBranch) != head || gitLogRun(t, root, "log", "-1", "--format=%s") != "later" || result.Head != gitLogRun(t, root, "rev-parse", "HEAD") {
				t.Fatal("wrong history")
			}
			if mode != DropFiles && !bytes.Equal(idx(), old) {
				t.Fatal("index bytes changed")
			}
			if gitLogRun(t, root, "show", ":another") != "staged" {
				t.Fatal("unrelated index changed")
			}
			disk, e := os.ReadFile(filepath.Join(root, "another"))
			gitActionOK(t, e)
			if string(disk) != "unstaged\n" {
				t.Fatal("unrelated file changed")
			}
			at := "HEAD^"
			if mode == SplitAfter {
				at = "HEAD~2"
				if gitLogRun(t, root, "rev-parse", "HEAD^{tree}") != gitLogRun(t, root, "rev-parse", head+"^{tree}") || gitLogRun(t, root, "log", "-1", "--format=%s", "HEAD^") != in.Message {
					t.Fatal("split lost bytes or message")
				}
			}
			if got := gitLogRun(t, root, "show", at+":"+name); got != "old\ncontext\nnew" {
				t.Fatalf("remaining %q", got)
			}
			disk, e = os.ReadFile(filepath.Join(root, name))
			gitActionOK(t, e)
			if mode == DropFiles {
				if string(disk) != want || !guarded || result.SafetyID == "" || gitLogRun(t, root, "status", "--porcelain", "--", name, "added") != "" {
					t.Fatalf("unsafe drop: %q %+v", disk, result)
				}
				plan, e := store.PlanRestorePaths(ctx, result.SafetyID, localhistory.SnapshotOptions{}, []string{name, "added"})
				gitActionOK(t, e)
				if len(plan.Changes) != 2 {
					t.Fatalf("recovery: %+v", plan)
				}
			} else if string(disk) != now {
				t.Fatal("working file changed")
			}
		})
	}
}
func TestReviewedCommitExtractRefusals(t *testing.T) {
	root := gitLogFixture(t)
	ctx := t.Context()
	s := New(root)
	const file = "work.txt"
	writeGitLineHistoryFile(t, root, file, "old\n", "base")
	commit := writeGitLineHistoryFile(t, root, file, "new\n", "selected")
	in := CommitExtract{Commit: commit, Files: []ExtractFile{{Path: file}}, Mode: DropFiles}
	gitActionOK(t, os.WriteFile(filepath.Join(root, file), []byte("dirty\n"), 0644))
	v, e := s.PreviewCommitExtract(ctx, in)
	if !errors.Is(e, ErrExtractDirty) || len(v.DirtyPaths) != 1 || v.DirtyPaths[0] != file {
		t.Fatalf("dirty: %+v %v", v, e)
	}
	head := writeGitLineHistoryFile(t, root, file, "conflict\n", "later")
	in.Mode = DropStaged
	v, e = s.PreviewCommitExtract(ctx, in)
	gitActionOK(t, e)
	if _, e = s.ApplyCommitExtract(ctx, nil, nil, in, v.Token); !errors.Is(e, ErrExtractConflict) || gitLogRun(t, root, "rev-parse", "HEAD") != head {
		t.Fatalf("non-atomic conflict: %v", e)
	}
	gitLogRun(t, root, "switch", "-c", "side", commit)
	gitLogCommit(t, root, "A", "2024-01-01", "side", "side")
	gitLogRun(t, root, "switch", "main")
	gitLogRun(t, root, "merge", "--no-edit", "side")
	v, e = s.PreviewCommitExtract(ctx, in)
	gitActionOK(t, e)
	if !v.HasMerges || v.Token != "" {
		t.Fatalf("unreported merge: %+v", v)
	}
}

func TestReviewedCommitExtractRenameAndSkip(t *testing.T) {
	root := gitLogFixture(t)
	ctx := t.Context()
	s := New(root)
	gitLogCommit(t, root, "A", "2024-01-01", "base", "a file")
	gitLogCommit(t, root, "A", "2024-01-02", "keep", "untouched")
	gitLogRun(t, root, "mv", "a file", "nouveau été")
	head := gitLogCommit(t, root, "A", "2024-01-03", "move", "local")
	gitLogRun(t, root, "update-index", "--skip-worktree", "untouched")
	backup := "recovery/extract-" + head[:12]
	gitLogRun(t, root, "branch", backup, head)
	in := CommitExtract{Commit: head, Mode: SplitAfter, Message: "move only", Files: []ExtractFile{{Path: "nouveau été", OriginalPath: "a file"}}}
	v, e := s.PreviewCommitExtract(ctx, in)
	gitActionOK(t, e)
	result, e := s.ApplyCommitExtract(ctx, nil, nil, in, v.Token)
	gitActionOK(t, e)
	if result.RecoveryBranch != backup || gitLogRun(t, root, "show", "HEAD^:a file") != "base" || gitLogRun(t, root, "show", "HEAD:nouveau été") != "base" || gitLogRun(t, root, "ls-files", "-v", "untouched") != "S untouched" {
		t.Fatal(result)
	}
}
func TestReviewedCommitExtractSigning(t *testing.T) {
	ssh, e := exec.LookPath("ssh-keygen")
	if e != nil {
		t.Skip("no ssh-keygen")
	}
	ctx := t.Context()
	root := gitLogFixture(t)
	key := filepath.Join(t.TempDir(), "signing")
	if out, e := exec.CommandContext(ctx, ssh, "-q", "-t", "ed25519", "-N", "", "-f", key).CombinedOutput(); e != nil {
		t.Fatal(e, string(out))
	}
	gitLogRun(t, root, "config", "gpg.format", "ssh")
	gitLogRun(t, root, "config", "user.signingkey", key)
	gitLogRun(t, root, "config", "commit.gpgsign", "true")
	head := gitLogCommit(t, root, "Ana", "2024-01-01", "signed", "name")
	gitLogCommit(t, root, "A", "2024-01-02", "later", "another")
	s := New(root)
	in := CommitExtract{Commit: head, Mode: SplitAfter, Message: "new", Files: []ExtractFile{{Path: "name"}}}
	p, e := s.PreviewCommitExtract(ctx, in)
	gitActionOK(t, e)
	if !p.Commits[0].Signed {
		t.Fatal("signature omitted")
	}
	_, e = s.ApplyCommitExtract(ctx, nil, nil, in, p.Token)
	gitActionOK(t, e)
	for _, rev := range []string{"HEAD", "HEAD^", "HEAD~2"} {
		if !strings.Contains(gitLogRun(t, root, "cat-file", "commit", rev), "\ngpgsig ") {
			t.Fatal("not signed", rev)
		}
	}
}

func TestReviewedCommitExtractPartialNewAndDeleted(t *testing.T) {
	root := gitLogFixture(t)
	ctx := t.Context()
	s := New(root)
	writeGitLineHistoryFile(t, root, "old", "a\nb\nc\n", "before")
	gitLogRun(t, root, "rm", "old")
	head := writeGitLineHistoryFile(t, root, "new", "x\ny\nz\n", "change")
	in := CommitExtract{Commit: head, Mode: SplitAfter, Message: "part", Files: []ExtractFile{{Path: "old", Ranges: []HunkRange{{1, 2, 0, 0}}}, {Path: "new", Ranges: []HunkRange{{0, 0, 1, 2}}}}}
	v, err := s.PreviewCommitExtract(ctx, in)
	gitActionOK(t, err)
	_, err = s.ApplyCommitExtract(ctx, nil, nil, in, v.Token)
	gitActionOK(t, err)
	if gitLogRun(t, root, "show", "HEAD^:old") != "b" || gitLogRun(t, root, "show", "HEAD^:new") != "x\nz" || gitLogRun(t, root, "rev-parse", "HEAD^{tree}") != gitLogRun(t, root, "rev-parse", head+"^{tree}") {
		t.Fatal("wrong line extraction")
	}
}
