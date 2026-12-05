package fileio

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// ReviewedPath resolves a slash-separated non-Git path without symbolic links.
// Callers must still revalidate before a disk effect: this check is not atomic
// against another process renaming an ancestor.
func ReviewedPath(root, rel string) (string, error) {
	if rel == "" || filepath.IsAbs(rel) || filepath.ToSlash(filepath.Clean(rel)) != rel || strings.Contains(rel, "\\") {
		return "", errors.New("unsafe integration path")
	}
	p := root
	for _, part := range strings.Split(rel, "/") {
		if part == ".." || strings.EqualFold(part, ".git") {
			return "", errors.New("unsafe integration path")
		}
		p = filepath.Join(p, part)
		fi, err := os.Lstat(p)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return "", errors.New("integration symlink conflict")
		}
	}
	return p, nil
}
