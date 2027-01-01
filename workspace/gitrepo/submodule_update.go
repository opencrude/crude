package gitrepo

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"crude/workspace/fileio"
	"github.com/go-git/go-git/v5/plumbing"
)

// SubmoduleState distinguishes a checkout that can move from one to leave alone.
type SubmoduleState string

const (
	// SubmoduleReady is a clean detached checkout with the target locally available.
	SubmoduleReady SubmoduleState = "ready"
	// SubmoduleDirty includes untracked files and incomplete operations.
	SubmoduleDirty SubmoduleState = "dirty"
	// SubmoduleBranch protects any symbolic HEAD.
	SubmoduleBranch SubmoduleState = "branch"
	// SubmoduleMissing covers an absent checkout or an unavailable target commit.
	SubmoduleMissing SubmoduleState = "missing"
	// SubmoduleUpdated records a completed native checkout.
	SubmoduleUpdated SubmoduleState = "updated"
	// SubmoduleFailed records a failed checkout or a changed preimage.
	SubmoduleFailed SubmoduleState = "failed"
)

// SubmoduleUpdate describes a child that does not match the parent's index.
type SubmoduleUpdate struct {
	Path, Head, Pinned, Branch string
	State                      SubmoduleState
}

// SubmodulePlan lists mismatches only. Entries retain index order.
type SubmodulePlan struct {
	RepositoryRoot, Head, Token string
	Entries                     []SubmoduleUpdate
}

// ErrSubmoduleStale marks a changed parent or child checkout.
var ErrSubmoduleStale = errors.New("the submodules changed in the meantime. Look at them again")

// PreviewSubmoduleUpdate reads the parent index in one call. HEAD checks and
// dirty checks do not start a child process per submodule or fetch objects.
func (s *Service) PreviewSubmoduleUpdate(ctx context.Context) (SubmodulePlan, error) {
	if err := s.lock(ctx); err != nil {
		return SubmodulePlan{}, err
	}
	defer s.unlock()
	return s.submodulePlan(ctx)
}
func (s *Service) submodulePlan(ctx context.Context) (SubmodulePlan, error) {
	var p SubmodulePlan
	root, err := s.gitNativeRoot(ctx)
	if err != nil {
		return p, err
	}
	p.RepositoryRoot = root
	p.Head, err = rewriteID(ctx, root, "HEAD")
	if err != nil {
		return p, err
	}
	out, err := gitNative(ctx, root, nil, nil, "ls-files", "--stage", "-z")
	if err != nil {
		return p, err
	}
	var rows []SubmoduleUpdate
	for row := range strings.SplitSeq(string(out), "\x00") {
		if !strings.HasPrefix(row, "160000 ") {
			continue
		}
		meta, name, ok := strings.Cut(row, "\t")
		f := strings.Fields(meta)
		if !ok || len(f) != 3 || f[2] != "0" || !gitLogHash(f[1]) {
			return p, ErrSubmoduleStale
		}
		rows = append(rows, SubmoduleUpdate{Path: name, Pinned: f[1]})
	}
	admin, err := gitRebaseAdmin(ctx, root)
	if err != nil {
		return p, err
	}
	var wg sync.WaitGroup
	for start := range min(8, len(rows)) {
		wg.Go(func() {
			for i := start; i < len(rows) && ctx.Err() == nil; i += 8 {
				rows[i] = inspectModule(root, admin, rows[i])
			}
		})
	}
	wg.Wait()
	if err = ctx.Err(); err != nil {
		return SubmodulePlan{}, err
	}
	for _, row := range rows {
		if row.Head != row.Pinned {
			p.Entries = append(p.Entries, row)
		}
	}
	p.Token = s.reviewSeal("submodules", p, admin, string(out))
	return p, nil
}

func inspectModule(root, admin string, link SubmoduleUpdate) SubmoduleUpdate {
	row := SubmoduleUpdate{Path: link.Path, Pinned: link.Pinned, State: SubmoduleMissing}
	if !filepath.IsLocal(filepath.FromSlash(row.Path)) || row.Path == "." {
		return row
	}
	path, err := fileio.ReviewedPath(root, row.Path)
	if err != nil {
		return row
	}
	dir, ok := gitWorktreeDir(path)
	if !ok {
		return row
	}
	// Never let a forged gitfile turn a child's checkout into a mutation
	// of its parent or an unrelated repository.
	if !gitSamePath(dir, filepath.Join(path, ".git")) {
		relative, err := filepath.Rel(filepath.Join(admin, "modules"), dir)
		if err != nil || !filepath.IsLocal(relative) || relative == "." {
			return row
		}
		if _, err = fileio.ReviewedPath(admin, "modules/"+filepath.ToSlash(relative)); err != nil {
			return row
		}
	}
	info, err := os.Lstat(filepath.Join(dir, "HEAD"))
	if err != nil || !info.Mode().IsRegular() || info.Size() > 4096 {
		return row
	}
	data, err := os.ReadFile(filepath.Join(dir, "HEAD"))
	if err != nil {
		return row
	}
	ref := strings.TrimSpace(string(data))
	if name, ok := strings.CutPrefix(ref, "ref: "); ok {
		row.Branch = strings.TrimPrefix(name, "refs/heads/")
		row.State = SubmoduleBranch
		if head, ok := gitLinkHead(root, row.Path); ok {
			row.Head = head
		} else if repo := openGitWorktree(path); repo != nil {
			if tip, e := repo.Head(); e == nil {
				row.Head = tip.Hash().String()
			}
			closeGitRepository(repo)
		}
		return row
	}
	if !gitLogHash(ref) {
		return row
	}
	row.Head = ref
	if ref == row.Pinned {
		return row
	}
	repo := openGitWorktree(path)
	if repo == nil {
		return row
	}
	defer closeGitRepository(repo)
	if _, err = repo.CommitObject(plumbing.NewHash(row.Pinned)); err != nil {
		return row
	}
	wt, err := repo.Worktree()
	if err != nil {
		return row
	}
	row.State = SubmoduleDirty
	if checkCommitOperation(repo) != nil {
		return row
	}
	// Conservative preflight only. Never stage a child or replace local edits;
	// Git performs checkout without force and protects ignored obstructions.
	status, err := wt.Status()
	if err != nil || !status.IsClean() {
		return row
	}
	row.State = SubmoduleReady
	return row
}

// ApplySubmoduleUpdate returns per-path outcomes. A cancellation or failure
// after a checkout returns the completed entries; no forced rollback discards
// later edits. No missing child is cloned or fetched.
func (s *Service) ApplySubmoduleUpdate(ctx context.Context, guard FileMutation, review SubmodulePlan) (SubmodulePlan, error) {
	var result SubmodulePlan
	if review.Token == "" {
		return result, ErrSubmoduleStale
	}
	verified, err := s.PreviewSubmoduleUpdate(ctx)
	if err != nil {
		return result, err
	}
	if verified.Token != review.Token {
		return result, ErrSubmoduleStale
	}
	var paths []string
	for _, entry := range verified.Entries {
		if entry.State == SubmoduleReady {
			paths = append(paths, filepath.Join(verified.RepositoryRoot, filepath.FromSlash(entry.Path)))
		}
	}
	if len(paths) == 0 {
		return verified, nil
	}
	apply := func() error {
		release, err := fileio.LockMutationContext(ctx)
		if err != nil {
			return err
		}
		defer release()
		if err = s.lock(ctx); err != nil {
			return err
		}
		defer s.unlock()
		result, err = s.submodulePlan(ctx)
		if err != nil {
			return err
		}
		if result.Token != verified.Token {
			return ErrSubmoduleStale
		}
		result.Token = ""
		root := result.RepositoryRoot
		admin, err := gitRebaseAdmin(ctx, root)
		if err != nil {
			return err
		}
		var errs []error
		for i := range result.Entries {
			row := &result.Entries[i]
			if row.State != SubmoduleReady {
				continue
			}
			if err := ctx.Err(); err != nil {
				return errors.Join(append(errs, err)...)
			}
			if fresh := inspectModule(root, admin, *row); fresh != *row {
				row.State = SubmoduleFailed
				errs = append(errs, fmt.Errorf("%s: %w", row.Path, ErrSubmoduleStale))
				continue
			}
			path := filepath.Join(root, filepath.FromSlash(row.Path))
			// Do not allow Git discovery to fall back to the parent if the
			// child registration disappears between recheck and checkout.
			if _, err := gitNativeWithEnv(ctx, path, nil, nil, []string{"GIT_DIR=" + filepath.Join(path, ".git"), "GIT_WORK_TREE=" + path}, "checkout", "--detach", "--no-overwrite-ignore", "--no-recurse-submodules", row.Pinned, "--"); err != nil {
				row.State = SubmoduleFailed
				errs = append(errs, fmt.Errorf("%s: %w", row.Path, err))
				continue
			}
			if id, ok := gitLinkHead(root, row.Path); !ok || id != row.Pinned {
				row.State = SubmoduleFailed
				errs = append(errs, fmt.Errorf("%s: %w", row.Path, ErrSubmoduleStale))
				continue
			}
			row.State = SubmoduleUpdated
		}
		return errors.Join(errs...)
	}
	if guard != nil {
		err = guard(ctx, paths, apply)
	} else {
		err = apply()
	}
	return result, err
}
