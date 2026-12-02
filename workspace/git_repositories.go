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

const gitDiscoveryDepth = 4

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
	err := scanGitRepositories(ctx, root, func(_, path string, _ *git.Repository) {
		roots = append(roots, path)
	})
	return roots, err
}

// GitRepositorySummary identifies a worktree and its checked-out branch.
type GitRepositorySummary struct {
	Root, Name, Path, Branch string
}

// ListGitRepositories reads only repository identity and HEAD, not status or history.
func ListGitRepositories(ctx context.Context, root string) ([]GitRepositorySummary, error) {
	var rows []GitRepositorySummary
	err := scanGitRepositories(ctx, root, func(workspaceRoot, path string, repo *git.Repository) {
		label, err := filepath.Rel(workspaceRoot, path)
		if err != nil || !filepath.IsLocal(label) {
			label = path
		}
		row := GitRepositorySummary{Root: path, Name: filepath.Base(path), Path: filepath.ToSlash(label)}
		if head, err := repo.Reference(plumbing.HEAD, false); err == nil {
			switch {
			case head.Type() == plumbing.SymbolicReference && head.Target().IsBranch():
				row.Branch = head.Target().Short()
			case head.Type() == plumbing.HashReference:
				row.Branch = "detached@" + shortGitHash(head.Hash().String())
			}
		}
		rows = append(rows, row)
	})
	return rows, err
}

func scanGitRepositories(ctx context.Context, root string, visit func(string, string, *git.Repository)) error {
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
	var containing string
	if repo, path, err := NewGitService(root).open(); err == nil {
		containing = path
		visit(root, path, repo)
		closeGitRepository(repo)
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
		if path != containing {
			if repo := openGitWorktree(path); repo != nil {
				visit(root, path, repo)
				closeGitRepository(repo)
			}
		}
		if path != root && strings.Count(strings.TrimPrefix(path[len(root):], string(filepath.Separator)), string(filepath.Separator))+1 >= gitDiscoveryDepth {
			return fs.SkipDir
		}
		return nil
	})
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
