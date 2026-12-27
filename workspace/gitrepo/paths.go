package gitrepo

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"github.com/go-git/go-git/v5"
)

// mutatePaths sends one exact selection through stdin, not the process command
// line, whose size is limited on Windows. NUL framing preserves whitespace and
// newlines; literal pathspecs prevent filenames from becoming Git patterns.
func (s *Service) mutatePaths(ctx context.Context, command string, paths []string) error {
	for _, path := range paths {
		if strings.ContainsRune(path, '\x00') {
			return errors.New("cannot change the Git index: a file path contains a null character. Refresh the file list and try again")
		}
	}
	clean := cleanGitPaths(paths)
	if len(clean) == 0 {
		return nil
	}
	if err := s.lock(ctx); err != nil {
		return err
	}
	defer s.unlock()
	if command == "reset" {
		// A staged move is one row with the new name. Its other half, the
		// deletion of the old name, leaves the index together with it.
		repo, root, err := s.open()
		if err != nil {
			return err
		}
		closeGitRepository(repo)
		status, err := ReadStatus(ctx, root)
		if err != nil {
			return err
		}
		clean = cleanGitPaths(append(clean, renameSources(status, clean)...))
	}
	input := strings.NewReader(strings.Join(clean, "\x00") + "\x00")
	return s.runInput(ctx, input, "--literal-pathspecs", command, "--pathspec-from-file=-", "--pathspec-file-nul")
}

// renameSources lists the old names of the files in paths that are staged as
// moved.
func renameSources(status git.Status, paths []string) []string {
	var sources []string
	for _, path := range paths {
		if file := status[path]; file != nil && file.Staging == git.Renamed && file.Extra != "" {
			sources = append(sources, file.Extra)
		}
	}
	return sources
}

func cleanGitPaths(paths []string) []string {
	out := make([]string, 0, len(paths))
	seen := make(map[string]struct{}, len(paths))
	for _, path := range paths {
		path = filepath.ToSlash(filepath.Clean(path))
		if path == "" || path == "." {
			continue
		}
		if _, ok := seen[path]; ok {
			continue
		}
		seen[path] = struct{}{}
		out = append(out, path)
	}
	return out
}
