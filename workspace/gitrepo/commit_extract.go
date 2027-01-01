package gitrepo

import (
	"bytes"
	"context"
	"crypto/hmac"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"crude/text/textdiff"
	"crude/text/textencoding"
	"crude/workspace/fileio"
	"crude/workspace/localhistory"
)

// ExtractMode selects where the removed part of a commit goes.
type ExtractMode string

const (
	// DropStaged preserves the index and working files byte for byte.
	DropStaged ExtractMode = "staged"
	// DropFiles also changes the clean paths in the index and working tree.
	DropFiles ExtractMode = "files"
	// SplitAfter keeps the selected change in a separate following commit.
	SplitAfter ExtractMode = "split"
)

// ExtractFile uses the original comparison coordinates. No ranges means the whole path.
type ExtractFile struct {
	Path, OriginalPath string
	Ranges             []HunkRange
}

// CommitExtract names a complete commit ID on the checked-out branch.
type CommitExtract struct {
	Commit, Message string
	Mode            ExtractMode
	Files           []ExtractFile
}

// ExtractPreview lists the affected range. Merge commits are reported but not rewritten.
type ExtractPreview struct {
	// Review binds the checkout and history shared by all three choices.
	Review                                              string
	RepositoryRoot, Branch, Head, RecoveryBranch, Token string
	Commits                                             []RewriteCommit
	DirtyPaths                                          []string
	HasMerges                                           bool
}

// ExtractResult retains recovery evidence even when a later step fails.
type ExtractResult struct{ Head, RecoveryBranch, SafetyID string }

// ErrExtractConflict means a later change could not be replayed automatically.
var ErrExtractConflict = errors.New("a later commit changes the same lines, so Git cannot take the change out by itself")

// ErrExtractDirty marks local changes to paths that would be replaced.
var ErrExtractDirty = errors.New("these files have changes that are not committed")

type extractEntry struct {
	name, mode, id string
	content        []byte
}

func (in CommitExtract) paths() []ExtractFile {
	files := make([]ExtractFile, 0, len(in.Files))
	for _, f := range in.Files {
		if f.OriginalPath != "" {
			files = append(files, ExtractFile{Path: f.OriginalPath})
		}
		files = append(files, f)
	}
	return files
}

// PreviewCommitExtract never changes the index, checkout, refs or object store.
func (s *Service) PreviewCommitExtract(ctx context.Context, in CommitExtract) (ExtractPreview, error) {
	if err := s.lock(ctx); err != nil {
		return ExtractPreview{}, err
	}
	defer s.unlock()
	v, _, err := s.extractPlan(ctx, in)
	return v, err
}
func (s *Service) extractPlan(ctx context.Context, in CommitExtract) (ExtractPreview, []extractEntry, error) {
	var p ExtractPreview
	if !gitLogHash(in.Commit) || len(in.Files) == 0 || len(in.Files) > rewordLimit || (in.Mode != SplitAfter && in.Mode != DropFiles && in.Mode != DropStaged) || in.Mode == SplitAfter && (strings.TrimSpace(in.Message) == "" || !utf8.ValidString(in.Message) || strings.ContainsRune(in.Message, 0)) {
		return p, nil, ErrRewriteState
	}
	r, err := s.rewriteState(ctx, in.Mode == DropFiles)
	if err != nil {
		return p, nil, err
	}
	out, err := gitRebaseNative(ctx, r.root, nil, "rev-list", "--parents", "-1", in.Commit, "--")
	if err != nil {
		return p, nil, err
	}
	parents := strings.Fields(string(out))
	if len(parents) == 0 || parents[0] != in.Commit {
		return p, nil, ErrRewriteState
	}
	var exclude []string
	for _, id := range parents[1:] {
		exclude = append(exclude, "^"+id)
	}
	rows, err := rewriteRange(ctx, r.root, r.head, exclude)
	if err != nil {
		return p, nil, err
	}
	found := false
	for _, row := range rows {
		found = found || row.Hash == in.Commit
		p.HasMerges = p.HasMerges || row.Merge
	}
	if !found {
		return p, nil, ErrRewriteState
	}
	p.Commits = rows
	p.Head = r.head
	p.RepositoryRoot = r.root
	p.Branch = r.branch
	p.RecoveryBranch, _, err = rewriteRecovery(ctx, r.root, "extract", r.head, r.branch)
	if err != nil {
		return p, nil, err
	}
	if p.HasMerges {
		return p, nil, nil
	}
	out, err = gitRebaseNative(ctx, r.root, nil, "diff-tree", "--no-commit-id", "--root", "-r", "--no-renames", "--no-abbrev", "--raw", "-z", in.Commit, "--")
	if err != nil {
		return p, nil, err
	}
	fields := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	if len(fields)%2 != 0 {
		return p, nil, ErrRewriteState
	}
	changes := map[string][]string{}
	for i := 0; i < len(fields); i += 2 {
		changes[fields[i+1]] = strings.Fields(strings.TrimPrefix(fields[i], ":"))
	}
	var entries []extractEntry
	// A rename is represented by a deletion and an addition in the raw
	// no-renames comparison. Verify Git actually paired the requested paths.
	var renames map[string]string
	for _, f := range in.Files {
		if f.OriginalPath == "" {
			continue
		}
		if renames == nil {
			renamed, err := gitRebaseNative(ctx, r.root, nil, "diff-tree", "--no-commit-id", "--root", "-r", "-M", "--name-status", "-z", in.Commit, "--")
			if err != nil {
				return p, nil, err
			}
			renames = map[string]string{}
			for len(renamed) > 0 {
				code, rest, ok := bytes.Cut(renamed, []byte{0})
				if !ok {
					return p, nil, ErrRewriteState
				}
				old, rest, ok := bytes.Cut(rest, []byte{0})
				if !ok {
					return p, nil, ErrRewriteState
				}
				renamed = rest
				if bytes.HasPrefix(code, []byte("R")) {
					name, rest, ok := bytes.Cut(rest, []byte{0})
					if !ok {
						return p, nil, ErrRewriteState
					}
					renames[string(name)] = string(old)
					renamed = rest
				}
			}
		}
		if renames[f.Path] != f.OriginalPath || len(f.Ranges) != 0 {
			return p, nil, ErrRewriteState
		}
	}
	var evidence []string
	for _, f := range in.paths() {
		name, err := gitReviewPath(r.root, f.Path, "")
		if err != nil || name != f.Path {
			return p, nil, ErrRewriteState
		}
		a := changes[name]
		delete(changes, name)
		if len(a) != 5 || !gitLogHash(a[2]) || !gitLogHash(a[3]) {
			return p, nil, fmt.Errorf("%w. The commit has no change of %s", ErrRewriteState, name)
		}
		e := extractEntry{name: name, mode: a[0], id: a[2]}
		if len(f.Ranges) > 0 {
			if (a[0] != "000000" && !strings.HasPrefix(a[0], "100")) || (a[1] != "000000" && !strings.HasPrefix(a[1], "100")) {
				return p, nil, ErrRewriteState
			}
			if a[1] != "000000" {
				e.mode = a[1]
			}
			e.content, err = extractRanges(ctx, r.root, a[2], a[3], f.Ranges)
			if err != nil {
				return p, nil, err
			}
			if a[0] == "000000" && len(e.content) == 0 {
				e.mode = "000000"
				e.content = nil
			}
		}
		entries = append(entries, e)
		if in.Mode != DropFiles {
			continue
		}
		if (a[0] != "000000" && !strings.HasPrefix(a[0], "100")) || (a[1] != "000000" && !strings.HasPrefix(a[1], "100")) {
			return p, nil, ErrRewriteState
		}
		path, err := fileio.ReviewedPath(r.root, name)
		if err != nil {
			return p, nil, err
		}
		status, err := gitRebaseNative(ctx, r.root, nil, "--literal-pathspecs", "status", "--porcelain=v1", "-z", "--untracked-files=all", "--ignored=matching", "--", name)
		if err != nil {
			return p, nil, err
		}
		if len(status) > 0 {
			p.DirtyPaths = append(p.DirtyPaths, name)
			continue
		}
		if _, err = os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			evidence = append(evidence, "absent")
			continue
		}
		content, mode, err := readGitPatchFile(path)
		if err != nil {
			return p, nil, err
		}
		evidence = append(evidence, gitReviewDigest(mode.String(), string(content)))
	}
	if len(p.DirtyPaths) > 0 {
		return p, nil, fmt.Errorf("%w: %s. Commit them or set them aside first", ErrExtractDirty, strings.Join(p.DirtyPaths, ", "))
	}
	p.Review = s.reviewSeal("extract-review", p, r.stamp)
	p.Token = s.reviewSeal("extract", in, r.stamp, p.Branch, p.Head, gitReviewDigest(evidence...), s.reviewSeal("range", p))
	return p, entries, nil
}

func extractRanges(ctx context.Context, root, old, next string, ranges []HunkRange) ([]byte, error) {
	var c Comparison
	var err error
	if !isZeroGitHash(old) {
		c.Before, err = gitRebaseNative(ctx, root, nil, "cat-file", "blob", old)
		if err != nil {
			return nil, err
		}
	}
	if !isZeroGitHash(next) {
		c.After, err = gitRebaseNative(ctx, root, nil, "cat-file", "blob", next)
		if err != nil {
			return nil, err
		}
	}
	before, after, sourceEncoding, enc, err := c.TextVersions()
	if err != nil {
		return nil, err
	}
	if isZeroGitHash(next) {
		enc = sourceEncoding
	}
	oldLines, newLines := textdiff.Lines(before), textdiff.Lines(after)
	hunks := textdiff.ReviewHunks(before, after)
	var text strings.Builder
	oldEnd, newEnd, at := 0, 0, 0
	for _, r := range ranges {
		if r.validate(len(oldLines), len(newLines)) != nil || r.OldStart < oldEnd || r.NewStart < newEnd || r.OldStart == r.OldEnd && r.NewStart == r.NewEnd {
			return nil, ErrRewriteState
		}
		for at < len(hunks) && (hunks[at].OldStart+len(hunks[at].OldLines) < r.OldEnd || hunks[at].NewStart+len(hunks[at].NewLines) < r.NewEnd) {
			at++
		}
		if at == len(hunks) || r.OldStart < hunks[at].OldStart || r.NewStart < hunks[at].NewStart {
			return nil, ErrRewriteState
		}
		for _, line := range newLines[newEnd:r.NewStart] {
			text.WriteString(line)
		}
		for _, line := range oldLines[r.OldStart:r.OldEnd] {
			text.WriteString(line)
		}
		oldEnd, newEnd = r.OldEnd, r.NewEnd
	}
	for _, line := range newLines[newEnd:] {
		text.WriteString(line)
	}
	if text.String() == after {
		return nil, ErrRewriteState
	}
	return textencoding.EncodeText([]byte(text.String()), enc)
}

// Build the replacement tree in an isolated index, including for whole-file
// additions and deletions. The live index is never used as scratch space.
func extractTree(ctx context.Context, root, commit string, entries []extractEntry) (string, error) {
	dir, err := os.MkdirTemp("", "crude-extract-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	run := func(input []byte, args ...string) ([]byte, error) {
		return gitNativeWithEnv(ctx, root, input, nil, []string{"GIT_INDEX_FILE=" + filepath.Join(dir, "index"), "GIT_NO_REPLACE_OBJECTS=1"}, args...)
	}
	if _, err = run(nil, "read-tree", commit); err != nil {
		return "", err
	}
	var buf bytes.Buffer
	for _, e := range entries {
		if e.content != nil {
			out, err := run(e.content, "hash-object", "-w", "--stdin")
			if err != nil {
				return "", err
			}
			e.id = strings.TrimSpace(string(out))
		}
		fmt.Fprintf(&buf, "%s %s\t%s\x00", e.mode, e.id, e.name)
	}
	if _, err = run(buf.Bytes(), "update-index", "-z", "--index-info"); err != nil {
		return "", err
	}
	out, err := run(nil, "write-tree")
	return strings.TrimSpace(string(out)), err
}

func buildExtract(ctx context.Context, p ExtractPreview, in CommitExtract, entries []extractEntry) (string, error) {
	root := p.RepositoryRoot
	tree, err := extractTree(ctx, root, in.Commit, entries)
	if err != nil {
		return "", err
	}
	signing, err := gitNative(ctx, root, nil, nil, "config", "--type=bool", "--default=false", "--get", "commit.gpgsign")
	if err != nil {
		return "", err
	}
	sign := strings.TrimSpace(string(signing)) == "true"
	prev, next := "", ""
	for i, row := range p.Commits {
		raw, err := gitRebaseNative(ctx, root, nil, "cat-file", "commit", row.Hash)
		if err != nil {
			return "", err
		}
		first, _, ok := bytes.Cut(raw, []byte("\n"))
		original := strings.TrimPrefix(string(first), "tree ")
		if !ok || !gitLogHash(original) {
			return "", ErrRewriteState
		}
		if i > 0 {
			tree = original
			if in.Mode != SplitAfter {
				out, err := gitRebaseNative(ctx, root, nil, "merge-tree", "--write-tree", "--merge-base="+prev, next, row.Hash)
				if err != nil {
					return "", fmt.Errorf("%w. The commit is %s\n\n%w", ErrExtractConflict, row.Hash[:min(8, len(row.Hash))], err)
				}
				tree = strings.TrimSpace(string(out))
			}
		}
		if !gitLogHash(tree) || i == 0 && original == tree {
			return "", ErrRewriteState
		}
		rewritten := rewriteCommit(raw, map[string]string{prev: next}, nil)
		copy(rewritten[len("tree "):], tree)
		var out []byte
		if sign {
			out, err = signExtract(ctx, root, tree, rewritten)
		} else {
			out, err = gitNative(ctx, root, rewritten, nil, "hash-object", "-w", "-t", "commit", "--stdin")
		}
		if err != nil {
			return "", err
		}
		next = strings.TrimSpace(string(out))
		prev = row.Hash
		if i == 0 && in.Mode == SplitAfter {
			args := []string{"commit-tree", original, "-p", next, "-F", "-"}
			if sign {
				args = append(args, "-S")
			}
			out, err = gitNative(ctx, root, []byte(strings.TrimRight(in.Message, "\n")+"\n"), nil, args...)
			if err != nil {
				return "", err
			}
			next = strings.TrimSpace(string(out))
		}
		if !gitLogHash(next) {
			return "", ErrRewriteState
		}
	}
	return next, nil
}

// commit-tree signs the exact parents and message with the configured
// identity. Author metadata comes from the immutable original object.
func signExtract(ctx context.Context, root, tree string, raw []byte) ([]byte, error) {
	header, body, ok := bytes.Cut(raw, []byte("\n\n"))
	if !ok {
		return nil, ErrRewriteState
	}
	args := []string{"commit-tree", tree, "-S", "-F", "-"}
	var env []string
	for line := range strings.SplitSeq(string(header), "\n") {
		if id, ok := strings.CutPrefix(line, "parent "); ok {
			if !gitLogHash(id) {
				return nil, ErrRewriteState
			}
			args = append(args, "-p", id)
		}
		if value, ok := strings.CutPrefix(line, "author "); ok {
			name, rest, ok := strings.Cut(value, " <")
			if !ok {
				return nil, ErrRewriteState
			}
			email, date, ok := strings.Cut(rest, "> ")
			if !ok {
				return nil, ErrRewriteState
			}
			env = []string{"GIT_AUTHOR_NAME=" + name, "GIT_AUTHOR_EMAIL=" + email, "GIT_AUTHOR_DATE=@" + date}
		}
		if strings.HasPrefix(line, "encoding ") {
			return nil, ErrRewriteState
		}
	}
	if len(env) == 0 {
		return nil, ErrRewriteState
	}
	return gitNativeWithEnv(ctx, root, body, nil, env, args...)
}

// ApplyCommitExtract publishes only a completely replayed history. The guard
// belongs to the document owner. Removing from disk requires Local History.
func (s *Service) ApplyCommitExtract(ctx context.Context, store *localhistory.Store, guard FileMutation, in CommitExtract, token string) (ExtractResult, error) {
	var result ExtractResult
	if token == "" || len(in.Files) == 0 || len(in.Files) > rewordLimit {
		return result, ErrRewriteStale
	}
	var paths []string
	if in.Mode == DropFiles {
		if store == nil {
			return result, ErrRewriteState
		}
		review, err := s.PreviewCommitExtract(ctx, in)
		if err != nil {
			return result, err
		}
		if !hmac.Equal([]byte(token), []byte(review.Token)) {
			return result, ErrRewriteStale
		}
		root := review.RepositoryRoot
		for _, f := range in.paths() {
			path, err := fileio.ReviewedPath(root, f.Path)
			if err != nil {
				return result, err
			}
			paths = append(paths, path)
		}
	}
	apply := func() error {
		release, err := s.lockRewrite(ctx)
		if err != nil {
			return err
		}
		defer release()
		p, entries, err := s.extractPlan(ctx, in)
		if err != nil {
			return err
		}
		if !hmac.Equal([]byte(token), []byte(p.Token)) {
			return ErrRewriteStale
		}
		root := p.RepositoryRoot
		head, err := buildExtract(ctx, p, in, entries)
		if err != nil {
			return err
		}
		if in.Mode == DropFiles {
			// A replay involving a later rename may affect an unreviewed path.
			out, err := gitRebaseNative(ctx, root, nil, "diff-tree", "-r", "--no-renames", "--name-only", "-z", p.Head, head, "--")
			if err != nil {
				return err
			}
			allowed := map[string]bool{}
			var rel []string
			var present []string
			for i, e := range entries {
				if filepath.Join(root, filepath.FromSlash(e.name)) != paths[i] {
					return ErrRewriteStale
				}
				allowed[e.name] = true
				name, err := filepath.Rel(store.WorkspaceRoot(), paths[i])
				if err != nil || !filepath.IsLocal(name) {
					return ErrRewriteState
				}
				name = filepath.ToSlash(name)
				if _, err = fileio.ReviewedPath(store.WorkspaceRoot(), name); err != nil {
					return err
				}
				rel = append(rel, name)
				if _, err = os.Lstat(paths[i]); err == nil {
					present = append(present, name)
				} else if !errors.Is(err, os.ErrNotExist) {
					return err
				}
			}
			for name := range strings.SplitSeq(string(out), "\x00") {
				if name != "" && !allowed[name] {
					return fmt.Errorf("%w. Git would also change %s", ErrRewriteState, name)
				}
			}
			safety, err := store.Snapshot(ctx, localhistory.SnapshotOptions{Kind: "safety", Label: "Git: " + in.Commit, IncludePaths: rel, DisableGitIgnore: true, MaxFileSize: gitComparisonLimit})
			if err != nil {
				return err
			}
			result.SafetyID = safety.ID
			for _, name := range present {
				if safety.Entries[name].Type != localhistory.EntryFile {
					return fmt.Errorf("%w. Local History has no copy of %s", ErrRewriteState, name)
				}
			}
		}
		fresh, _, err := s.extractPlan(ctx, in)
		if err != nil {
			return err
		}
		if !hmac.Equal([]byte(token), []byte(fresh.Token)) {
			return ErrRewriteStale
		}
		name, backup, err := rewriteRecovery(ctx, root, "extract", p.Head, p.Branch)
		if err != nil {
			return err
		}
		if name != p.RecoveryBranch {
			return ErrRewriteStale
		}
		if in.Mode == DropFiles {
			if _, err = gitRebaseNative(ctx, root, nil, "read-tree", "-m", "-u", p.Head, head); err != nil {
				return err
			}
		}
		txn := backup + "update refs/heads/" + p.Branch + "\x00" + head + "\x00" + p.Head + "\x00"
		_, err = gitNative(ctx, root, []byte(txn), nil, "update-ref", "--no-deref", "--stdin", "-z")
		if err != nil {
			// A lost completion must not undo an update Git already committed.
			undo, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			observed, check := rewriteID(undo, root, "HEAD")
			if check != nil {
				return errors.Join(err, check)
			}
			if observed != head {
				if in.Mode == DropFiles && observed == p.Head {
					_, check = gitRebaseNative(undo, root, nil, "read-tree", "-m", "-u", head, p.Head)
				}
				return errors.Join(err, check)
			}
		}
		result.Head, result.RecoveryBranch = head, p.RecoveryBranch
		return nil
	}
	var err error
	if guard != nil && len(paths) > 0 {
		err = guard(ctx, paths, apply)
	} else {
		err = apply()
	}
	return result, err
}
