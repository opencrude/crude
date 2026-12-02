package workspace

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
)

const (
	gitDiscoveryDepth = 4
	gitModulesFile    = ".gitmodules"
)

// GitRepositoryTopologyPath reports a changed path that can alter the worktree list.
func GitRepositoryTopologyPath(base string) bool {
	return base == ".git" || base == gitModulesFile
}

// RepositoryForPath resolves the exact owner of an existing workspace path,
// including a worktree root selected as a directory. It does not scan siblings.
func (s *GitService) RepositoryForPath(ctx context.Context, path string) (string, error) {
	if s == nil || !filepath.IsAbs(path) {
		return "", errors.New("select an absolute path in the workspace")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	path = filepath.Clean(path)
	if rel, err := filepath.Rel(s.root, path); err != nil || !filepath.IsLocal(rel) {
		return "", errors.New("the path is outside this workspace")
	}
	info, err := os.Lstat(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	dir := path
	if info == nil || !info.IsDir() {
		dir = filepath.Dir(path)
	}
	if rel, err := filepath.Rel(s.root, dir); err != nil || !filepath.IsLocal(rel) {
		return "", errors.New("the path is outside this workspace")
	}
	root, err := filepath.EvalSymlinks(s.root)
	if err != nil {
		return "", err
	}
	canonical, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	if rel, err := filepath.Rel(root, canonical); err != nil || !filepath.IsLocal(rel) {
		return "", errors.New("the path is outside this workspace")
	}
	for dir := canonical; ; dir = filepath.Dir(dir) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		_, err := os.Lstat(filepath.Join(dir, ".git"))
		if err == nil {
			if !gitWorktreeRoot(dir) {
				return "", errors.New("the Git worktree at this path is unavailable")
			}
			return dir, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		if dir == root {
			return s.repositoryRoot()
		}
	}
}

// RepositoryForFile finds the deepest worktree that owns a workspace file.
// It resolves only the file's directory chain, not the repository inventory.
func (s *GitService) RepositoryForFile(path string) (*GitService, error) {
	if s == nil || !filepath.IsAbs(path) {
		return nil, errors.New("select an absolute file path in the workspace")
	}
	root, err := filepath.EvalSymlinks(s.root)
	if err != nil {
		return nil, err
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	dir := filepath.Dir(filepath.Clean(path))
	if rel, err := filepath.Rel(s.root, dir); err != nil || !filepath.IsLocal(rel) {
		return nil, errors.New("the file is outside this workspace")
	}
	dir, err = filepath.EvalSymlinks(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	rel, err := filepath.Rel(root, dir)
	if err != nil || !filepath.IsLocal(rel) {
		return nil, errors.New("the file is outside this workspace")
	}
	for ; dir != root; dir = filepath.Dir(dir) {
		if gitWorktreeRoot(dir) {
			return s.Repository(dir)
		}
	}
	return s, nil
}

// Repositories discovers worktrees for the workspace that owns the service.
func (s *GitService) Repositories(ctx context.Context) ([]string, error) {
	return FindGitRepositories(ctx, s.root)
}

// Repository returns a stable service for an exact worktree in the workspace
// or for its containing worktree. It never changes the default service.
func (s *GitService) Repository(path string) (*GitService, error) {
	if s == nil {
		return nil, errors.New("git service is unavailable")
	}
	root, err := filepath.Abs(s.root)
	if err != nil {
		return nil, err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(path) {
		return nil, errors.New("select an absolute Git repository path")
	}
	path, err = filepath.EvalSymlinks(path)
	if err != nil {
		return nil, err
	}
	rel, err := filepath.Rel(root, path)
	repo, containing, _ := s.open()
	closeGitRepository(repo)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		if containing != path {
			return nil, errors.New("the Git repository is outside this workspace")
		}
	}
	if !gitWorktreeRoot(path) {
		return nil, errors.New("the Git repository is no longer available")
	}
	return s.exactRepository(path, path == containing), nil
}

func (s *GitService) exactRepository(path string, containing bool) *GitService {
	if service, ok := s.worktrees.Load(path); ok {
		return service.(*GitService)
	}
	service := NewGitService(path)
	service.exact = true
	if containing {
		// Default and explicit operations on the containing worktree must
		// still serialize against each other (including background fetch).
		service.gate, service.remote = s.gate, s.remote
	}
	actual, _ := s.worktrees.LoadOrStore(path, service)
	return actual.(*GitService)
}

// FindGitRepositories returns the containing worktree, when present, and Git
// worktree roots inside the workspace. It does not follow directory symlinks.
// Paths are absolute and the containing worktree sorts first.
func FindGitRepositories(ctx context.Context, root string) ([]string, error) {
	var roots []string
	err := scanGitRepositories(ctx, root, func(_, path, _, _ string) {
		roots = append(roots, path)
	})
	return roots, err
}

// GitRepositorySummary identifies a worktree and its checked-out branch.
type GitRepositorySummary struct {
	Root, Name, Path, Branch string
	GitDir                   string // metadata directory when separate from the worktree
}

// ListGitRepositories reads only repository identity and HEAD, not status or history.
func ListGitRepositories(ctx context.Context, root string) ([]GitRepositorySummary, error) {
	var rows []GitRepositorySummary
	err := scanGitRepositories(ctx, root, func(workspaceRoot, path, branch, gitDir string) {
		label, err := filepath.Rel(workspaceRoot, path)
		if err != nil || !filepath.IsLocal(label) {
			label = path
		}
		row := GitRepositorySummary{Root: path, Name: filepath.Base(path), Path: filepath.ToSlash(label), Branch: branch}
		if gitDir != "" && gitDir != filepath.Join(path, ".git") {
			row.GitDir = filepath.Clean(gitDir)
		}
		rows = append(rows, row)
	})
	return rows, err
}

// scanGitRepositories finds the worktree that contains root, worktrees up to
// gitDiscoveryDepth below root, and every registered submodule at any depth.
// It walks the workspace folder and the containing worktree, but not the
// inside of other repositories: their nested repositories are submodules.
// That keeps a folder of thousands of projects to a few file reads per
// project. Each candidate costs reads of .git and HEAD, never a Git process.
func scanGitRepositories(ctx context.Context, root string, visit func(workspaceRoot, path, branch, gitDir string)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	seen := make(map[string]bool)
	var containing string
	if repo, path, err := NewGitService(root).open(); err == nil {
		containing = path
		seen[path] = true
		gitDir, _ := gitWorktreeDir(path)
		visit(root, path, gitHeadBranch(repo), gitDir)
		closeGitRepository(repo)
	}
	// submodules records the registered submodules of a repository, then
	// those of each submodule, so nesting depth does not limit them.
	var submodules func(repo string) error
	submodules = func(repo string) error {
		for _, rel := range gitSubmodulePaths(repo) {
			if err := ctx.Err(); err != nil {
				return err
			}
			path := filepath.Join(repo, filepath.FromSlash(rel))
			if inside, err := filepath.Rel(root, path); err != nil || !filepath.IsLocal(inside) || seen[path] {
				continue
			}
			if branch, gitDir, ok := readGitWorktreeBranch(path); ok {
				seen[path] = true
				visit(root, path, branch, gitDir)
				if err := submodules(path); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if containing != "" {
		if err := submodules(containing); err != nil {
			return err
		}
	}
	return filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			if path != root && (errors.Is(walkErr, fs.ErrPermission) || errors.Is(walkErr, fs.ErrNotExist)) {
				return fs.SkipDir
			}
			return walkErr
		}
		if !entry.IsDir() {
			return nil
		}
		if path != root {
			switch entry.Name() {
			case ".git", "node_modules", "target", "build":
				return fs.SkipDir
			}
		}
		if path != containing && path != root {
			if seen[path] {
				return fs.SkipDir
			}
			if branch, gitDir, ok := readGitWorktreeBranch(path); ok {
				seen[path] = true
				visit(root, path, branch, gitDir)
				if err := submodules(path); err != nil {
					return err
				}
				return fs.SkipDir
			}
		}
		if path != root && strings.Count(strings.TrimPrefix(path[len(root):], string(filepath.Separator)), string(filepath.Separator))+1 >= gitDiscoveryDepth {
			return fs.SkipDir
		}
		return nil
	})
}

// gitHeadBranch names the checked-out branch, or the detached commit.
func gitHeadBranch(repo *git.Repository) string {
	head, err := repo.Reference(plumbing.HEAD, false)
	if err != nil {
		return ""
	}
	switch {
	case head.Type() == plumbing.SymbolicReference && head.Target().IsBranch():
		return head.Target().Short()
	case head.Type() == plumbing.HashReference:
		return "detached@" + shortGitHash(head.Hash().String())
	}
	return ""
}

// readGitWorktreeBranch reports whether path is a worktree root (a .git
// directory, or a .git file naming its Git directory) and reads its HEAD.
func readGitWorktreeBranch(path string) (string, string, bool) {
	gitDir, ok := gitWorktreeDir(path)
	if !ok {
		return "", "", false
	}
	head, err := os.ReadFile(filepath.Join(gitDir, "HEAD"))
	if err != nil {
		return "", "", false
	}
	text := strings.TrimSpace(string(head))
	if ref, ok := strings.CutPrefix(text, "ref:"); ok {
		ref = strings.TrimSpace(ref)
		if branch, ok := strings.CutPrefix(ref, "refs/heads/"); ok {
			return branch, gitDir, true
		}
		return strings.TrimPrefix(ref, "refs/"), gitDir, true
	}
	if len(text) >= 40 && strings.Trim(text, "0123456789abcdef") == "" {
		return "detached@" + shortGitHash(text), gitDir, true
	}
	return "", gitDir, true
}

func gitWorktreeDir(path string) (string, bool) {
	dot := filepath.Join(path, ".git")
	info, err := os.Lstat(dot)
	if err != nil {
		return "", false
	}
	gitDir := dot
	switch {
	case info.IsDir():
	case info.Mode().IsRegular() && info.Size() <= 4096:
		raw, err := os.ReadFile(dot)
		if err != nil {
			return "", false
		}
		target, ok := strings.CutPrefix(strings.TrimSpace(string(raw)), "gitdir:")
		if !ok {
			return "", false
		}
		gitDir = filepath.FromSlash(strings.TrimSpace(target))
		if !filepath.IsAbs(gitDir) {
			gitDir = filepath.Join(path, gitDir)
		}
	default:
		return "", false
	}
	return gitDir, true
}

// gitSubmodulePaths lists the submodule paths .gitmodules registers.
func gitSubmodulePaths(repo string) []string {
	raw, err := os.ReadFile(filepath.Join(repo, gitModulesFile))
	if err != nil {
		return nil
	}
	var paths []string
	for line := range strings.Lines(string(raw)) {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok || strings.TrimSpace(key) != "path" {
			continue
		}
		value = strings.Trim(strings.TrimSpace(value), "\"")
		if value != "" && filepath.IsLocal(filepath.FromSlash(value)) {
			paths = append(paths, value)
		}
	}
	return paths
}

func gitWorktreeRoot(path string) bool {
	repo := openGitWorktree(path)
	if repo == nil {
		return false
	}
	closeGitRepository(repo)
	return true
}

func openGitWorktree(path string) *git.Repository {
	info, err := os.Lstat(filepath.Join(path, ".git"))
	if err != nil || (!info.IsDir() && !info.Mode().IsRegular()) {
		return nil
	}
	repo, root, err := NewGitService(path).open()
	if err != nil {
		return nil
	}
	if root != path {
		closeGitRepository(repo)
		return nil
	}
	return repo
}
