package workspace

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"

	"crude/workspace/fileio"
)

// GitRepositorySetup is one explicit Clone or Init request. Directory is
// relative to the workspace on the core host. Init preserves existing files.
type GitRepositorySetup struct {
	Clone             bool
	Directory, Source string
	Depth             int
	Submodules        bool
}

// CreateGitRepository prepares the new checkout privately. Publication never
// replaces an existing checkout, folder or .git file, even after a slow clone.
func (w *Workspace) CreateGitRepository(ctx context.Context, in GitRepositorySetup) (string, error) {
	rel := filepath.FromSlash(in.Directory)
	if !filepath.IsLocal(rel) || filepath.Clean(rel) != rel || filepath.ToSlash(rel) != in.Directory {
		return "", errors.New("enter a folder relative to this workspace")
	}
	dir := filepath.Join(w.RootPath, rel)
	parent, dest := dir, filepath.Join(dir, ".git")
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if in.Depth < 0 || in.Depth > 2147483647 {
		return "", errors.New("enter a valid clone depth")
	}
	if in.Clone {
		if err := ValidateGitCloneSource(in.Source); err != nil {
			return "", err
		}
		parent, dest = filepath.Dir(dir), dir
	} else if in.Source != "" || in.Depth != 0 || in.Submodules {
		return "", errors.New("use Clone repository to copy a repository")
	}
	check := func() (os.FileInfo, error) {
		if rel != "." || in.Clone {
			if _, err := w.gitWorktreeFolder(dir, in.Clone); err != nil {
				return nil, err
			}
		}
		resolved, err := filepath.EvalSymlinks(parent)
		if err != nil || !gitSamePath(resolved, parent) {
			return nil, errors.New("choose an existing folder without symbolic links")
		}
		if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
			return nil, errors.New("the destination already exists or is inaccessible. Choose another folder")
		}
		return os.Stat(parent)
	}
	original, err := check()
	if err != nil {
		return "", err
	}
	stage, err := os.MkdirTemp(parent, ".crude-git-setup-")
	if err != nil {
		return "", err
	}
	info, err := os.Lstat(stage)
	if err != nil {
		return "", err
	}
	defer func() {
		if now, err := os.Lstat(stage); err == nil && os.SameFile(now, info) {
			_ = os.RemoveAll(stage)
		}
	}()
	prepared := filepath.Join(stage, ".git")
	if in.Clone {
		prepared = stage
		args := []string{"-c", "core.hooksPath=" + os.DevNull, "-c", "protocol.ext.allow=never", "clone", "--no-local", "--template="}
		if in.Depth > 0 {
			args = append(args, "--depth="+strconv.Itoa(in.Depth))
		}
		if in.Submodules {
			args = append(args, "--recurse-submodules")
		}
		_, err = execRemoteAtRoot(ctx, stage, []string{"GIT_CEILING_DIRECTORIES=" + parent}, append(args, "--", in.Source, ".")...)
	} else {
		_, err = gitNative(ctx, stage, nil, nil, "init", "--", stage)
	}
	if err != nil {
		return "", err
	}
	unlock, err := fileio.LockMutationContext(ctx)
	if err != nil {
		return "", err
	}
	defer unlock()
	current, err := check()
	if err != nil {
		return "", err
	}
	if !os.SameFile(original, current) {
		return "", errors.New("the destination folder changed. Review it again")
	}
	stagedInfo, err := os.Lstat(stage)
	if err != nil || !os.SameFile(info, stagedInfo) || !gitWorktreeRoot(stage) {
		return "", errors.New("the prepared repository changed. Check the destination before trying again")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := fileio.MoveDirectoryNoReplace(prepared, dest); err != nil {
		return "", fmt.Errorf("could not confirm repository creation. Check the destination: %w", err)
	}
	return dir, nil
}

// ValidateGitCloneSource rejects embedded credentials before a URL appears
// in the Clone review. The core checks it again before launching Git.
func ValidateGitCloneSource(source string) error {
	if source != "" && strings.TrimSpace(source) == source && !strings.ContainsFunc(source, unicode.IsControl) {
		if filepath.IsAbs(source) && !strings.Contains(source, "::") {
			return nil
		}
		u, err := url.Parse(source)
		if err == nil && (u.Scheme == "https" || u.Scheme == "ssh") && u.Hostname() != "" && u.RawQuery == "" && u.Fragment == "" {
			if u.User == nil || u.Scheme == "ssh" && u.User.String() == u.User.Username() {
				return nil
			}
		}
	}
	return errors.New("enter an HTTPS URL, SSH URL or absolute folder path. Use a credential helper instead of a password")
}
