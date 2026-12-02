package workspace

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"crude/workspace/fileio"
	"crude/workspace/localhistory"
)

// Match the existing exact-file Local History capture limits.
const (
	gitPatchMaxFiles       = 200
	gitPatchMaxFile        = 2 << 20
	gitPatchMaxBytes       = 16 << 20
	gitPatchCleanupTimeout = 5 * time.Second
)

// ExportPatch returns a Git-format binary-capable diff for one area of the
// selected worktree. Untracked files are not included.
func (s *GitService) ExportPatch(ctx context.Context, area GitChangeArea) ([]byte, error) {
	if area != GitAreaStaged && area != GitAreaWorking {
		return nil, errors.New("export a patch from Staged or Working changes")
	}
	if err := s.lock(ctx); err != nil {
		return nil, err
	}
	defer s.unlock()
	root, err := s.gitNativeRoot(ctx)
	if err != nil {
		return nil, err
	}
	if out, err := gitNative(ctx, root, nil, nil, "ls-files", "--unmerged", "-z"); err != nil {
		return nil, err
	} else if len(out) != 0 {
		return nil, errors.New("resolve Git conflicts before exporting a patch")
	}
	args := []string{"diff", "--binary", "--full-index", "--no-color", "--no-ext-diff", "--no-textconv", "--no-renames",
		"--src-prefix=a/", "--dst-prefix=b/", "--submodule=short", "--ignore-submodules=dirty", "--unified=3",
		"--output-indicator-new=+", "--output-indicator-old=-", "--output-indicator-context= "}
	var config []string
	if area == GitAreaStaged {
		args = append(args, "--cached")
	} else {
		filters, err := gitNativeFilters(ctx, root)
		if err != nil {
			return nil, err
		}
		if len(filters) != 0 {
			paths, err := gitNative(ctx, root, nil, nil, "ls-files", "-z")
			if err != nil {
				return nil, err
			}
			if err := rejectGitNativeFilters(ctx, root, "", paths, filters); err != nil {
				return nil, err
			}
		}
		config = disableGitNativeFilters(filters)
	}
	return gitNative(ctx, root, nil, config, append(args, "--")...)
}

// CheckPatch verifies whether the selected working tree accepts a patch without
// touching the files or index. Apply checks again under the mutation lease.
func (s *GitService) CheckPatch(ctx context.Context, patch []byte) error {
	_, err := s.CheckPatchPaths(ctx, patch)
	return err
}

// CheckPatchPaths returns the reviewed worktree-relative paths without changing files.
func (s *GitService) CheckPatchPaths(ctx context.Context, patch []byte) ([]string, error) {
	if err := s.lock(ctx); err != nil {
		return nil, err
	}
	defer s.unlock()
	root, err := s.gitNativeRoot(ctx)
	if err != nil {
		return nil, err
	}
	plan, err := inspectGitPatch(ctx, root, patch)
	if err != nil {
		return nil, err
	}
	if err = plan.check(ctx, patch); err != nil {
		return nil, err
	}
	return plan.names, nil
}

// CheckPatchFilePath refuses patch input or output in the selected repository's
// Git administration. The caller still owns file and workspace path checks.
func (s *GitService) CheckPatchFilePath(ctx context.Context, absolutePath string) error {
	if !filepath.IsAbs(absolutePath) || filepath.Clean(absolutePath) != absolutePath {
		return errors.New("select an absolute patch file path")
	}
	for _, part := range strings.Split(filepath.ToSlash(absolutePath), "/") {
		if strings.EqualFold(part, ".git") {
			return errors.New("the path is in Git administration")
		}
	}
	if err := s.lock(ctx); err != nil {
		return err
	}
	defer s.unlock()
	root, err := s.gitNativeRoot(ctx)
	if err != nil {
		return err
	}
	return checkGitAdministration(ctx, root, []string{absolutePath})
}

// ApplyGitPatchAt applies changes to existing regular files in the selected
// working tree. It preserves the index, uses the retained document owner, and
// records an exact selected-file safety snapshot before changing the disk.
func ApplyGitPatchAt(ctx context.Context, s *GitService, store *localhistory.Store, documents *DocumentService, patch []byte) (string, error) {
	if store == nil || s == nil {
		return "", errors.New("applying a patch requires Local History")
	}
	root, err := s.gitNativeRoot(ctx)
	if err != nil {
		return "", err
	}
	plan, err := inspectGitPatch(ctx, root, patch)
	if err != nil {
		return "", err
	}
	var safetyID string
	mutate := func() error {
		var err error
		safetyID, err = applyGitPatchDisk(ctx, s, store, plan, patch)
		return err
	}
	if documents == nil {
		err = mutate()
	} else {
		err = documents.WithHistoryMutation(ctx, plan.paths, mutate)
	}
	return safetyID, err
}

type gitPatchPlan struct {
	names  []string
	root   string
	paths  []string
	config []string
}

var gitPatchSpecialChange = regexp.MustCompile(`(?m)^(?:rename (?:from|to) |copy (?:from|to) |(?:new file|deleted file) mode |(?:---|\+\+\+) /dev/null(?:\s|$)|(?:old|new) mode (?:120000|160000)\r?$|index [^\n]* (?:120000|160000)\r?$)`)

func inspectGitPatch(ctx context.Context, root string, patch []byte) (gitPatchPlan, error) {
	if len(patch) == 0 || len(patch) > gitPatchMaxBytes || bytes.ContainsRune(patch, '\x00') {
		return gitPatchPlan{}, errors.New("select a nonempty Git patch of at most 16 MiB")
	}
	if gitPatchSpecialChange.Match(patch) {
		return gitPatchPlan{}, errors.New("a patch can change existing regular files only")
	}
	if summary, err := gitNative(ctx, root, patch, nil, "apply", "--summary", "-"); err != nil {
		return gitPatchPlan{}, err
	} else if len(summary) != 0 {
		return gitPatchPlan{}, errors.New("a patch can change file content only, not file modes or names")
	}
	// Git parses the actual hunk paths. The two directions expose both sides
	// even for non-diff --git inputs and prevent rename/copy paths being missed.
	paths, err := gitPatchPaths(ctx, root, patch, false)
	if err != nil {
		return gitPatchPlan{}, err
	}
	reverse, err := gitPatchPaths(ctx, root, patch, true)
	if err != nil {
		return gitPatchPlan{}, err
	}
	if !slices.Equal(paths, reverse) {
		return gitPatchPlan{}, errors.New("a patch cannot move or copy files")
	}
	plan := gitPatchPlan{root: root, names: paths, paths: make([]string, len(paths))}
	for i, path := range paths {
		absolute, err := regularGitPatchPath(root, path)
		if err != nil {
			return gitPatchPlan{}, err
		}
		plan.paths[i] = absolute
	}
	if err := checkGitAdministration(ctx, root, plan.paths); err != nil {
		return gitPatchPlan{}, err
	}
	filters, err := gitNativeFilters(ctx, root)
	if err != nil {
		return gitPatchPlan{}, err
	}
	if err := rejectGitNativeFilters(ctx, root, "", []byte(strings.Join(paths, "\x00")+"\x00"), filters); err != nil {
		return gitPatchPlan{}, err
	}
	plan.config = append(disableGitNativeFilters(filters), "apply.ignoreWhitespace=no")
	return plan, nil
}

func gitPatchPaths(ctx context.Context, root string, patch []byte, reverse bool) ([]string, error) {
	args := []string{"apply", "--numstat", "-z"}
	if reverse {
		args = append(args, "--reverse")
	}
	out, err := gitNative(ctx, root, patch, nil, append(args, "-")...)
	if err != nil {
		return nil, err
	}
	var paths []string
	seen := make(map[string]bool)
	for len(out) != 0 {
		var record []byte
		var complete bool
		record, out, complete = bytes.Cut(out, []byte{0})
		fields := bytes.SplitN(record, []byte{'\t'}, 3)
		if !complete || len(fields) != 3 || len(fields[2]) == 0 {
			return nil, errors.New("cannot identify all patch paths")
		}
		path := string(fields[2])
		// Reject aliases on case-insensitive filesystems, and duplicate records
		// that could otherwise hide a rename or a create followed by a delete.
		key := strings.ToLower(path)
		if seen[key] || len(paths) == gitPatchMaxFiles {
			return nil, errors.New("a patch must change at most 200 distinct files once each")
		}
		seen[key] = true
		paths = append(paths, path)
	}
	if len(paths) == 0 {
		return nil, errors.New("the patch has no file changes")
	}
	return paths, nil
}

func regularGitPatchPath(root, path string) (string, error) {
	if path == "." || !utf8.ValidString(path) || strings.ContainsAny(path, `\:`) || strings.IndexFunc(path, unicode.IsControl) >= 0 || !filepath.IsLocal(filepath.FromSlash(path)) {
		return "", errors.New("the patch contains an unsafe file path")
	}
	absolute, err := integrationPath(root, path)
	if err != nil {
		return "", err
	}
	for parent := filepath.Dir(absolute); !gitSamePath(parent, root); parent = filepath.Dir(parent) {
		if _, err := os.Lstat(filepath.Join(parent, ".git")); !errors.Is(err, os.ErrNotExist) {
			return "", errors.New("the patch touches another Git worktree")
		}
	}
	info, err := os.Lstat(absolute)
	if err != nil || !info.Mode().IsRegular() || info.Size() > gitPatchMaxFile {
		return "", fmt.Errorf("the patch must change an existing regular file of at most 2 MiB: %q", path)
	}
	return absolute, nil
}

func (p gitPatchPlan) check(ctx context.Context, patch []byte) error {
	_, err := gitNative(ctx, p.root, patch, p.config, "apply", "--check", "--whitespace=nowarn", "-")
	return err
}

func applyGitPatchDisk(ctx context.Context, s *GitService, store *localhistory.Store, plan gitPatchPlan, patch []byte) (string, error) {
	unlock, err := fileio.LockMutationContext(ctx)
	if err != nil {
		return "", err
	}
	defer unlock()
	if err := s.lock(ctx); err != nil {
		return "", err
	}
	defer s.unlock()
	root, err := s.gitNativeRoot(ctx)
	if err != nil || !gitSamePath(root, plan.root) {
		return "", errors.New("the selected Git worktree changed")
	}
	current, err := inspectGitPatch(ctx, root, patch)
	if err != nil {
		return "", err
	}
	if !slices.Equal(current.paths, plan.paths) {
		return "", ErrGitReviewStale
	}
	if err := current.check(ctx, patch); err != nil {
		return "", err
	}
	before, err := gitPatchPreimages(ctx, store.WorkspaceRoot(), current.paths)
	if err != nil {
		return "", err
	}
	reference := "git-patch-" + rand.Text()
	safety, err := store.SnapshotRetainedFiles(ctx, reference, "Before Git patch", before)
	if err != nil {
		return "", err
	}
	finish := func(err error) (string, error) {
		releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), gitPatchCleanupTimeout)
		defer cancel()
		if releaseErr := store.ReleaseRetainedSnapshot(releaseCtx, reference); releaseErr != nil && err == nil {
			return safety.ID, fmt.Errorf("patch applied, but its Local History copy remains protected: %w", releaseErr)
		}
		return safety.ID, err
	}
	verify, err := gitPatchPreimages(ctx, store.WorkspaceRoot(), current.paths)
	if err != nil {
		return finish(err)
	}
	if !slices.EqualFunc(before, verify, func(a, b localhistory.RetainedFile) bool {
		return a.Path == b.Path && a.Mode == b.Mode && bytes.Equal(a.Data, b.Data)
	}) {
		return finish(ErrGitReviewStale)
	}
	if _, err := gitNative(ctx, root, patch, current.config, "apply", "--whitespace=nowarn", "-"); err != nil {
		// An interrupted or failing write can leave some paths changed. Do not
		// replay or silently roll back an external edit; keep the exact copy.
		return safety.ID, fmt.Errorf("could not confirm patch application; check the files and Local History before trying again: %w", err)
	}
	return finish(nil)
}

func gitPatchPreimages(ctx context.Context, historyRoot string, paths []string) ([]localhistory.RetainedFile, error) {
	before := make([]localhistory.RetainedFile, 0, len(paths))
	total := 0
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		rel, err := filepath.Rel(historyRoot, path)
		if err != nil || !filepath.IsLocal(rel) {
			return nil, errors.New("the patch touches files outside this Local History checkout")
		}
		key := filepath.ToSlash(rel)
		if _, err := integrationPath(historyRoot, key); err != nil {
			return nil, err
		}
		data, mode, err := readGitPatchFile(path)
		if err != nil {
			return nil, err
		}
		total += len(data)
		if total > gitPatchMaxBytes {
			return nil, errors.New("the patch recovery copy exceeds 16 MiB")
		}
		before = append(before, localhistory.RetainedFile{Path: key, Mode: uint32(fileio.MutationFileMode(mode)), Data: data})
	}
	return before, nil
}

func readGitPatchFile(path string) ([]byte, os.FileMode, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, 0, ErrGitReviewStale
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(info, actual) || actual.Size() > gitPatchMaxFile {
		return nil, 0, ErrGitReviewStale
	}
	data, err := io.ReadAll(io.LimitReader(f, gitPatchMaxFile+1))
	if err != nil {
		return nil, 0, err
	}
	if len(data) > gitPatchMaxFile {
		return nil, 0, ErrGitReviewStale
	}
	return data, actual.Mode(), nil
}
