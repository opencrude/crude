package workspace

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"crude/workspace/fileio"
)

// CommitMessageSeed reads Git's pending merge message or the configured
// commit.template when the user opens a blank message editor. It never writes
// Git state. Repository-local config cannot select a file outside the worktree.
func (s *GitService) CommitMessageSeed(ctx context.Context) (string, error) {
	if err := s.lock(ctx); err != nil {
		return "", err
	}
	defer s.unlock()
	repo, root, err := s.open()
	if err != nil {
		return "", err
	}
	defer closeGitRepository(repo)
	snapshot := GitSnapshot{}
	snapshot.readOperation(repo)
	const maxBytes = 64 << 10
	var data []byte
	if snapshot.Operation != "" {
		dir, ok := gitWorktreeDir(root)
		if !ok {
			return "", ErrGitReviewStale
		}
		data, err = fileio.ReadRegularNoFollow(ctx, filepath.Join(dir, "MERGE_MSG"), maxBytes)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
	if data == nil {
		out, err := gitNative(ctx, root, nil, nil, "config", "--null", "--show-scope", "--path", "--get", "commit.template")
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		scope, name, ok := strings.Cut(strings.TrimSuffix(string(out), "\x00"), "\x00")
		if !ok || name == "" || strings.ContainsRune(name, 0) {
			return "", errors.New("check the path in commit.template")
		}
		name = filepath.FromSlash(name)
		if !filepath.IsAbs(name) {
			name = filepath.Join(root, name)
		}
		if scope == "global" || scope == "system" {
			data, err = fileio.ReadRegularNoFollow(ctx, name, maxBytes)
		} else {
			rel, err := filepath.Rel(root, name)
			if err != nil || !filepath.IsLocal(rel) {
				return "", errors.New("use a template inside this worktree or set commit.template in your global Git config")
			}
			r, err := os.OpenRoot(root)
			if err != nil {
				return "", err
			}
			defer r.Close()
			f, err := fileio.OpenRootRegular(ctx, r, rel)
			if err != nil {
				return "", err
			}
			defer f.Close()
			data, err = io.ReadAll(io.LimitReader(f, maxBytes+1))
			if err != nil {
				return "", err
			}
		}
		if err != nil {
			return "", err
		}
	}
	if len(data) > maxBytes || !utf8.Valid(data) || strings.ContainsRune(string(data), 0) {
		return "", errors.New("use a UTF-8 commit template no larger than 64 KiB")
	}
	return strings.ReplaceAll(string(data), "\r\n", "\n"), ctx.Err()
}
