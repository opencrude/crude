package gitrepo

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"crude/workspace/fileio"
)

// ErrRewriteStale indicates a change to the reviewed history, index or files.
var ErrRewriteStale = errors.New("the branch or its files changed in the meantime. Look at them, then try again")

// ErrRewriteState indicates a checkout that cannot be replayed safely.
var ErrRewriteState = errors.New("cannot change these commits now")

// BranchRebase names the destination and optional different exclusion tip.
// A missing Upstream means Onto itself, as in git rebase <onto>.
type BranchRebase struct {
	Onto, Upstream          string
	RebaseMerges, AutoStash bool
}

// RewriteCommit is one commit in parent-first order. Published refers only
// to the remote-tracking refs already fetched into this repository.
type RewriteCommit struct {
	Hash, Subject            string
	Merge, Published, Signed bool
}

// BranchRebasePreview binds resolved refs and checkout evidence to the input.
type BranchRebasePreview struct {
	RepositoryRoot, Branch, Head, Onto, Upstream, RecoveryBranch, Token string
	Request                                                             BranchRebase
	Commits                                                             []RewriteCommit
	Dirty                                                               bool
}

// A review is bound to the service, not just to its possibly reused path.
func (s *Service) reviewSeal(kind string, value any, evidence ...string) string {
	data, _ := json.Marshal(value) // Engine-owned strings, numbers, booleans and slices.
	h := hmac.New(sha256.New, gitRebasePlanKey)
	h.Write([]byte(gitReviewDigest(s.sourceID, kind, string(data), gitReviewDigest(evidence...))))
	return hex.EncodeToString(h.Sum(nil))
}

func (s *Service) lockRewrite(ctx context.Context) (func(), error) {
	if err := s.lockRemote(ctx, "rebase"); err != nil {
		return nil, err
	}
	release, err := fileio.LockMutationContext(ctx)
	if err != nil {
		s.unlockRemote()
		return nil, err
	}
	if err = s.lock(ctx); err != nil {
		release()
		s.unlockRemote()
		return nil, err
	}
	return func() { s.unlock(); release(); s.unlockRemote() }, nil
}

type rewriteState struct {
	root, branch, head, stamp string
	dirty                     bool
}

func rewriteID(ctx context.Context, root, ref string) (string, error) {
	if ref == "" || strings.HasPrefix(ref, "-") || strings.ContainsAny(ref, "\x00\r\n") {
		return "", ErrRewriteState
	}
	out, err := gitRebaseNative(ctx, root, nil, "rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
	if err != nil {
		return "", err
	}
	id := strings.TrimSpace(string(out))
	if !gitLogHash(id) {
		return "", ErrRewriteState
	}
	return id, nil
}

func (s *Service) rewriteState(ctx context.Context, checkout bool) (rewriteState, error) {
	var r rewriteState
	root, err := s.gitNativeRoot(ctx)
	if err != nil {
		return r, err
	}
	repo, _, err := s.open()
	if err != nil {
		return r, err
	}
	defer closeGitRepository(repo)
	if err := checkCommitOperation(repo); err != nil {
		return r, fmt.Errorf("%w: %w", ErrRewriteState, err)
	}
	// A revision walk with grafts would not describe the immutable parents
	// used by the object rewrite. Filters and signing are ordinary user settings.
	grafts, err := gitNative(ctx, root, nil, nil, "rev-parse", "--path-format=absolute", "--git-path", "info/grafts")
	if err != nil {
		return r, err
	}
	if _, err = os.Lstat(filepath.FromSlash(strings.TrimSuffix(string(grafts), "\n"))); !errors.Is(err, os.ErrNotExist) {
		return r, fmt.Errorf("%w. The repository uses grafts", ErrRewriteState)
	}
	out, err := gitRebaseNative(ctx, root, nil, "symbolic-ref", "--quiet", "HEAD")
	if err != nil {
		return r, fmt.Errorf("%w. Check out a branch first: %w", ErrRewriteState, err)
	}
	branch, ok := strings.CutPrefix(strings.TrimSuffix(string(out), "\n"), "refs/heads/")
	if !ok || !validGitRefActionName("refs/heads/", branch) {
		return r, ErrRewriteState
	}
	head, err := rewriteID(ctx, root, "HEAD")
	if err != nil {
		return r, err
	}
	admin, err := gitRebaseAdmin(ctx, root)
	if err != nil {
		return r, err
	}
	idx, err := gitRebaseNative(ctx, root, nil, "ls-files", "--stage", "-v", "-z")
	if err != nil {
		return r, err
	}
	for item := range strings.SplitSeq(string(idx), "\x00") {
		if item == "" {
			continue
		}
		header, _, ok := strings.Cut(item, "\t")
		if !ok || checkout && !strings.HasPrefix(header, "H ") || !strings.HasSuffix(header, " 0") {
			return r, fmt.Errorf("%w. Some files have conflicts or are left out of the checkout", ErrRewriteState)
		}
	}
	status, err := gitRebaseNative(ctx, root, nil, "status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=no", "--ignore-submodules=dirty")
	if err != nil {
		return r, err
	}
	var diff []byte
	if len(status) > 0 {
		diff, err = gitRebaseNative(ctx, root, nil, "diff", "--no-ext-diff", "--no-textconv", "--binary", "--full-index", "--ignore-submodules=dirty", "--")
		if err != nil {
			return r, err
		}
	}
	config, err := gitNative(ctx, root, nil, nil, "config", "--null", "--list", "--includes")
	if err != nil {
		return r, err
	}
	return rewriteState{root, branch, head, gitReviewDigest(admin, string(config), string(idx), string(status), string(diff)), len(status) > 0}, nil
}

// Two walks, not a contains query per commit. Keep the publication evidence
// even for a merge that a flat rebase will omit.
func rewriteRange(ctx context.Context, root, tip string, exclude []string) ([]RewriteCommit, error) {
	args := []string{"log", "--reverse", "--topo-order", "--no-notes", "--no-patch", "--no-show-signature", "--no-color", "--encoding=UTF-8", "-z", "--format=%H%x00%P%x00%s", fmt.Sprintf("--max-count=%d", rewordLimit+1), tip}
	args = append(args, exclude...)
	out, err := gitRebaseNative(ctx, root, nil, append(args, "--")...)
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, nil
	}
	fields := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	if len(fields)%3 != 0 || len(fields)/3 > rewordLimit {
		return nil, fmt.Errorf("%w. The range has more than %d commits", ErrRewriteState, rewordLimit)
	}
	args = append([]string{"rev-list", tip}, exclude...)
	out, err = gitRebaseNative(ctx, root, nil, append(args, "--not", "--remotes", "--")...)
	if err != nil {
		return nil, err
	}
	local := map[string]bool{}
	for id := range strings.FieldsSeq(string(out)) {
		local[id] = true
	}
	rows := make([]RewriteCommit, 0, len(fields)/3)
	var ids strings.Builder
	for i := 0; i < len(fields); i += 3 {
		if !gitLogHash(fields[i]) {
			return nil, ErrRewriteState
		}
		ids.WriteString(fields[i] + "\n")
		rows = append(rows, RewriteCommit{Hash: fields[i], Subject: fields[i+2], Merge: strings.Contains(fields[i+1], " "), Published: !local[fields[i]]})
	}
	// Inspect signature headers without verifying signatures, invoking key
	// agents, or starting a Git process per commit.
	raw, err := gitNative(ctx, root, []byte(ids.String()), nil, "--no-replace-objects", "cat-file", "--batch=%(objectsize)")
	if err != nil {
		return nil, err
	}
	for i := range rows {
		line, rest, ok := bytes.Cut(raw, []byte("\n"))
		size, e := strconv.Atoi(string(line))
		if !ok || e != nil || size < 0 || size >= len(rest) {
			return nil, ErrRewriteState
		}
		header, _, _ := bytes.Cut(rest[:size], []byte("\n\n"))
		rows[i].Signed = bytes.Contains(header, []byte("\ngpgsig"))
		raw = rest[size+1:]
	}
	return rows, nil
}

// A retry after Abort may already have protected this exact tip. A different
// tip or a symbolic ref must never be overwritten, including in the race
// between choosing a name and publishing the reviewed ref transaction.
func rewriteRecovery(ctx context.Context, root, kind, head, branch string) (string, string, error) {
	prefix := "recovery/" + kind + "-" + head[:12]
	raw, err := gitNative(ctx, root, nil, nil, "for-each-ref", "--format=%(refname:lstrip=2)%00%(objectname)%00%(symref)", "refs/heads/"+prefix+"*")
	if err != nil {
		return "", "", err
	}
	taken := map[string]string{}
	for line := range strings.SplitSeq(string(raw), "\n") {
		if line == "" {
			continue
		}
		f := strings.Split(line, "\x00")
		if len(f) != 3 {
			return "", "", ErrRewriteState
		}
		taken[f[0]] = f[1] + f[2]
	}
	for i := 0; ; i++ {
		name := prefix
		if i != 0 {
			name += "-" + strconv.Itoa(i)
		}
		if name == branch {
			continue
		}
		id, exists := taken[name]
		verb := "create"
		if exists {
			if id != head {
				continue
			}
			verb = "verify"
		}
		return name, verb + " refs/heads/" + name + "\x00" + head + "\x00", nil
	}
}

// RebaseObstruction lists untracked files that Git refused to replace.
type RebaseObstruction struct{ Paths []string }

func (e *RebaseObstruction) Error() string {
	return "new files are in the way: " + strings.Join(e.Paths, ", ") + ". Move or commit them, then try again"
}
func rebaseObstruction(out string) error {
	var paths []string
	collect := false
	for line := range strings.SplitSeq(out, "\n") {
		if strings.Contains(line, "untracked working tree files would be overwritten") || strings.Contains(line, "untracked working tree files would be removed") {
			collect = true
			continue
		}
		if collect {
			path, ok := strings.CutPrefix(line, "\t")
			if !ok {
				break
			}
			if value, err := strconv.Unquote(path); err == nil {
				path = value
			}
			paths = append(paths, path)
		}
	}
	if len(paths) == 0 {
		return nil
	}
	return &RebaseObstruction{Paths: paths}
}

// PreviewBranchRebase reviews the currently checked-out local branch.
func (s *Service) PreviewBranchRebase(ctx context.Context, in BranchRebase) (BranchRebasePreview, error) {
	if err := s.lock(ctx); err != nil {
		return BranchRebasePreview{}, err
	}
	defer s.unlock()
	return s.previewBranchRebase(ctx, in)
}
func (s *Service) previewBranchRebase(ctx context.Context, in BranchRebase) (BranchRebasePreview, error) {
	var p BranchRebasePreview
	r, err := s.rewriteState(ctx, true)
	if err != nil {
		return p, err
	}
	if r.dirty && !in.AutoStash {
		return p, fmt.Errorf("%w. Commit or set aside your changes first", ErrRewriteState)
	}
	onto, err := rewriteID(ctx, r.root, in.Onto)
	if err != nil {
		return p, err
	}
	up := onto
	if in.Upstream != "" {
		up, err = rewriteID(ctx, r.root, in.Upstream)
		if err != nil {
			return p, err
		}
	}
	if in.Upstream != "" {
		if _, err := gitRebaseNative(ctx, r.root, nil, "merge-base", "--is-ancestor", up, r.head); err != nil {
			return p, fmt.Errorf("%w. Select a commit on %s", ErrRewriteState, r.branch)
		}
	}
	rows, err := rewriteRange(ctx, r.root, r.head, []string{"^" + up, "^" + onto})
	if err != nil {
		return p, err
	}
	if !in.RebaseMerges {
		flat := rows[:0]
		for _, row := range rows {
			if !row.Merge {
				flat = append(flat, row)
			}
		}
		rows = flat
	}
	recovery, _, err := rewriteRecovery(ctx, r.root, "rebase", r.head, r.branch)
	if err != nil {
		return p, err
	}
	p = BranchRebasePreview{RepositoryRoot: r.root, Branch: r.branch, Head: r.head, Onto: onto, Upstream: up, RecoveryBranch: recovery, Request: in, Commits: rows, Dirty: r.dirty}
	p.Token = s.reviewSeal("rebase", p, r.stamp)
	return p, nil
}

// ApplyBranchRebase keeps the original tip before invoking Git. A stopped
// rebase stays in Git's normal state for the existing resolver and Abort.
func (s *Service) ApplyBranchRebase(ctx context.Context, in BranchRebase, token string) (SyncResult, error) {
	var result SyncResult
	release, err := s.lockRewrite(ctx)
	if err != nil {
		return result, err
	}
	defer release()
	p, err := s.previewBranchRebase(ctx, in)
	if err != nil {
		return result, err
	}
	if !hmac.Equal([]byte(token), []byte(p.Token)) {
		return result, ErrRewriteStale
	}
	name, backup, err := rewriteRecovery(ctx, p.RepositoryRoot, "rebase", p.Head, p.Branch)
	if err != nil {
		return result, err
	}
	if name != p.RecoveryBranch {
		return result, ErrRewriteStale
	}
	txn := "verify refs/heads/" + p.Branch + "\x00" + p.Head + "\x00" + backup
	if _, err = gitNative(ctx, p.RepositoryRoot, []byte(txn), nil, "update-ref", "--no-deref", "--stdin", "-z"); err != nil {
		return result, fmt.Errorf("%w: %w", ErrRewriteStale, err)
	}
	args := []string{"rebase", "--merge", "--no-fork-point", "--no-autosquash", "--no-update-refs", "--keep-empty", "--empty=keep", "--reapply-cherry-picks"}
	if in.AutoStash {
		args = append(args, "--autostash")
	} else {
		args = append(args, "--no-autostash")
	}
	if in.RebaseMerges {
		args = append(args, "--rebase-merges")
	} else {
		args = append(args, "--no-rebase-merges")
	}
	args = append(args, "--onto", p.Onto, "--", p.Upstream)
	admin, err := gitRebaseAdmin(ctx, p.RepositoryRoot)
	if err != nil {
		return result, err
	}
	env := []string{"GIT_DIR=" + admin, "GIT_WORK_TREE=" + p.RepositoryRoot, "GIT_INDEX_FILE=" + filepath.Join(admin, "index"), "GIT_EDITOR=true", "GIT_SEQUENCE_EDITOR=true", "LC_ALL=C", "GIT_NO_REPLACE_OBJECTS=1"}
	out, err := execRemoteAtRoot(ctx, p.RepositoryRoot, env, args...)
	if err != nil && ctx.Err() == nil {
		if blocked := rebaseObstruction(out); blocked != nil {
			return result, blocked
		}
	}
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	// Autostash application can conflict even when rebase itself exits zero.
	if err != nil || p.Dirty {
		paths, e := s.conflictedPaths(ctx)
		if e == nil && len(paths) > 0 {
			return SyncResult{Conflicts: paths}, nil
		}
		if err == nil {
			err = e
		}
	}
	return result, err
}
