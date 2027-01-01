package gitrepo

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"crude/internal/gitplatform"
)

// Worktree identifies one checkout registered with the selected repository.
type Worktree struct {
	Path, Head, Branch               string
	Bare, Detached, Locked, Prunable bool
}

// ListWorktrees reads linked worktrees of the selected repository without pruning them.
func (s *Service) ListWorktrees(ctx context.Context) ([]Worktree, error) {
	if err := s.lock(ctx); err != nil {
		return nil, err
	}
	defer s.unlock()
	root, err := s.gitNativeRoot(ctx)
	if err != nil {
		return nil, err
	}
	return listGitWorktrees(ctx, root)
}

func listGitWorktrees(ctx context.Context, root string) ([]Worktree, error) {
	out, err := gitNative(ctx, root, nil, nil, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, err
	}
	var result []Worktree
	var row Worktree
	for len(out) > 0 {
		var field []byte
		var ok bool
		field, out, ok = bytes.Cut(out, []byte{0})
		if !ok || len(field) == 0 && row.Path == "" {
			return nil, errors.New("incomplete Git worktree list")
		}
		if len(field) == 0 {
			result = append(result, row)
			row = Worktree{}
			continue
		}
		key, value, _ := strings.Cut(string(field), " ")
		if (row.Path == "") != (key == "worktree") {
			return nil, errors.New("incomplete Git worktree entry")
		}
		switch key {
		case "worktree":
			row.Path = filepath.FromSlash(value)
			if !filepath.IsAbs(row.Path) {
				return nil, errors.New("invalid Git worktree path")
			}
		case "HEAD":
			row.Head = value
		case "branch":
			row.Branch = strings.TrimPrefix(value, "refs/heads/")
		case "bare":
			row.Bare = true
		case "detached":
			row.Detached = true
		case "locked":
			row.Locked = true
		case "prunable":
			row.Prunable = true
		}
	}
	if row.Path != "" || len(result) == 0 {
		return nil, errors.New("incomplete Git worktree list")
	}
	return result, nil
}

// CreateWorktree checks out a new explicit branch from the selected HEAD.
// It does not run checkout hooks, filter drivers, or bootstrap scripts.
func (s *Service) CreateWorktree(ctx context.Context, branch, path string) (Worktree, error) {
	if err := s.lock(ctx); err != nil {
		return Worktree{}, err
	}
	defer s.unlock()
	return s.createWorktree(ctx, branch, path, "")
}

func (s *Service) createWorktree(ctx context.Context, branch, path, expected string) (Worktree, error) {
	root, oid, err := s.worktreeStart(ctx, branch, path)
	if err != nil {
		return Worktree{}, err
	}
	if expected != "" && expected != oid {
		return Worktree{}, ErrIncludeStale
	}
	filters, err := gitNativeFilters(ctx, root)
	if err != nil {
		return Worktree{}, err
	}
	if len(filters) != 0 {
		paths, err := gitNative(ctx, root, nil, nil, "ls-tree", "-r", "--name-only", "-z", oid)
		if err != nil {
			return Worktree{}, err
		}
		if err := rejectGitNativeFilters(ctx, root, oid, paths, filters); err != nil {
			return Worktree{}, err
		}
	}
	// Also turn drivers off in the effect command, regardless of earlier checks.
	// This closes the execution path if an external editor changes attributes.
	if _, err := gitNative(ctx, root, nil, disableGitNativeFilters(filters), "worktree", "add", "--no-track", "-b", branch, "--", path, oid); err != nil {
		return Worktree{}, fmt.Errorf("could not confirm worktree creation; check the worktree list before trying again: %w", err)
	}
	return Worktree{Path: path, Head: oid, Branch: branch}, nil
}

func (s *Service) worktreeStart(ctx context.Context, branch, path string) (string, string, error) {
	if branch == "" || branch == "HEAD" || strings.HasPrefix(branch, "-") || strings.HasPrefix(branch, "refs/") || strings.Contains(branch, "@{") {
		return "", "", errors.New("enter a new local branch name")
	}
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || !filepath.IsLocal(filepath.Base(path)) {
		return "", "", errors.New("enter an absolute path for a new worktree folder")
	}
	for part := range strings.SplitSeq(filepath.ToSlash(path), "/") {
		if strings.EqualFold(part, ".git") {
			return "", "", errors.New("the worktree folder cannot be in Git administration")
		}
	}
	root, err := s.gitNativeRoot(ctx)
	if err != nil {
		return "", "", err
	}
	if _, err := gitNative(ctx, root, nil, nil, "check-ref-format", "refs/heads/"+branch); err != nil {
		return "", "", err
	}
	parent := filepath.Dir(path)
	canonical, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return "", "", fmt.Errorf("open the worktree parent folder: %w", err)
	}
	if !gitSamePath(canonical, parent) {
		return "", "", errors.New("the worktree parent path contains a symbolic link; use the resolved path")
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return "", "", errors.New("the new worktree folder must not exist")
	}
	if err := checkGitAdministration(ctx, root, []string{path}); err != nil {
		return "", "", err
	}
	head, err := gitNative(ctx, root, nil, nil, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return "", "", err
	}
	oid := strings.TrimSpace(string(head))
	return root, oid, nil
}

func gitSamePath(a, b string) bool {
	if rel, err := filepath.Rel(a, b); err == nil {
		return rel == "."
	}
	return false
}

func (s *Service) gitNativeRoot(ctx context.Context) (string, error) {
	repo, root, err := s.open()
	if err != nil {
		return "", err
	}
	closeGitRepository(repo)
	actual, err := gitNative(ctx, root, nil, nil, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	actualRoot, err := filepath.EvalSymlinks(filepath.FromSlash(strings.TrimSuffix(string(actual), "\n")))
	if err != nil {
		return "", err
	}
	canonical, err := filepath.EvalSymlinks(root)
	if err != nil || !gitSamePath(canonical, actualRoot) {
		return "", errors.New("the selected Git worktree changed")
	}
	return canonical, nil
}

func checkGitAdministration(ctx context.Context, root string, paths []string) error {
	for _, option := range []string{"--absolute-git-dir", "--git-common-dir"} {
		out, err := gitNative(ctx, root, nil, nil, "rev-parse", "--path-format=absolute", option)
		if err != nil {
			return err
		}
		admin, err := filepath.EvalSymlinks(filepath.FromSlash(strings.TrimSuffix(string(out), "\n")))
		if err != nil {
			return err
		}
		for _, path := range paths {
			rel, err := filepath.Rel(admin, path)
			if err == nil && (rel == "." || filepath.IsLocal(rel)) {
				return errors.New("the path is in Git administration")
			}
		}
	}
	return nil
}

func gitNativeFilters(ctx context.Context, root string) ([]string, error) {
	out, err := gitNative(ctx, root, nil, nil, "config", "--null", "--name-only", "--get-regexp", `^filter\..*\.(clean|smudge|process|required)$`)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return nil, nil // No filter configuration.
	}
	if err != nil {
		return nil, err
	}
	var drivers []string
	for key := range strings.SplitSeq(strings.TrimSuffix(string(out), "\x00"), "\x00") {
		driver := key[len("filter."):strings.LastIndexByte(key, '.')]
		if driver != "" && !containsGitDriver(drivers, driver) {
			drivers = append(drivers, driver)
		}
	}
	return drivers, nil
}

func containsGitDriver(drivers []string, name string) bool {
	return slices.Contains(drivers, name)
}

func disableGitNativeFilters(drivers []string) []string {
	var config []string
	for _, name := range drivers {
		for _, setting := range []string{"clean=", "smudge=", "process=", "required=false"} {
			config = append(config, "filter."+name+"."+setting)
		}
	}
	return config
}

func rejectGitNativeFilters(ctx context.Context, root, source string, paths []byte, drivers []string) error {
	if len(paths) == 0 || len(drivers) == 0 {
		return nil
	}
	args := []string{"check-attr", "-z", "--stdin", "filter"}
	if source != "" {
		args = append(args, "--source="+source)
	}
	attrs, err := gitNative(ctx, root, paths, nil, args...)
	if err != nil {
		return err
	}
	fields := bytes.Split(attrs, []byte{0})
	if len(fields)%3 != 1 || len(fields[len(fields)-1]) != 0 {
		return errors.New("incomplete Git attribute list")
	}
	for i := 0; i+2 < len(fields); i += 3 {
		if containsGitDriver(drivers, string(fields[i+2])) {
			return fmt.Errorf("configured Git filter %q applies to %q; this action does not run filters", fields[i+2], fields[i])
		}
	}
	return nil
}

// New native operations must not inherit Git controls that retarget the repo or
// enable a network helper, external program, fsmonitor or checkout hook.
func gitNative(ctx context.Context, root string, input []byte, config []string, args ...string) ([]byte, error) {
	return gitNativeWithEnv(ctx, root, input, config, nil, args...)
}

// gitNativeWithEnv adds only caller-owned scratch paths after removing the
// inherited Git controls. Never accept environment values from a request.
func gitNativeWithEnv(ctx context.Context, root string, input []byte, config, env []string, args ...string) ([]byte, error) {
	defer observeGit(args, time.Now())
	argv := append(gitplatform.Args(), "--no-pager", "--no-optional-locks", "-C", root,
		"-c", "core.hooksPath="+os.DevNull, "-c", "core.fsmonitor=false", "-c", "submodule.recurse=false",
		"-c", "core.protectHFS=true", "-c", "core.protectNTFS=true", "-c", "core.splitIndex=false",
		"-c", "maintenance.auto=false", "-c", "gc.auto=0")
	for _, key := range config {
		argv = append(argv, "-c", key)
	}
	cmd := exec.CommandContext(ctx, "git", append(argv, args...)...)
	for _, variable := range os.Environ() {
		key, _, _ := strings.Cut(variable, "=")
		switch strings.ToUpper(key) {
		case "GIT_CONFIG_NOSYSTEM", "GIT_CONFIG_GLOBAL", "GIT_CONFIG_SYSTEM":
			cmd.Env = append(cmd.Env, variable)
		default:
			if !strings.HasPrefix(strings.ToUpper(key), "GIT_") {
				cmd.Env = append(cmd.Env, variable)
			}
		}
	}
	cmd.Env = append(cmd.Env, "GIT_TERMINAL_PROMPT=0", "GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=")
	cmd.Env = append(cmd.Env, env...)
	cmd.WaitDelay = time.Second
	cmd.Stdin = bytes.NewReader(input)
	stdout := gitBoundedOutput{limit: int(gitComparisonLimit)}
	stderr := gitBoundedOutput{limit: 64 << 10}
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, exec.ErrNotFound) {
			return nil, ErrNotInstalled
		}
		// merge-file reports the number of conflicting regions (capped at 127)
		// as its exit status. Only a complete stdout stream is usable.
		if exit, ok := errors.AsType[*exec.ExitError](err); !ok || args[0] != "merge-file" || exit.ExitCode() < 1 || exit.ExitCode() > 127 || stderr.Len() != 0 {
			return nil, fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
		}
	}
	if stdout.overflow {
		return nil, errors.New("native Git output exceeds the 64 MiB limit")
	}
	return stdout.Bytes(), nil
}
