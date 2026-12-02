package workspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"crude/workspace/fileio"
)

// GitIgnorePreview binds a literal untracked path to the exact ignore file reviewed.
type GitIgnorePreview struct {
	Root, Path, IgnoreFile, Rule, Token string
	Exists                              bool
}

func (s *GitService) inspectIgnore(ctx context.Context, name string) (GitIgnorePreview, []byte, os.FileMode, error) {
	var empty GitIgnorePreview
	root, err := s.repositoryRoot()
	if err != nil {
		return empty, nil, 0, err
	}
	name, err = gitReviewPath(root, name, "")
	if err != nil {
		return empty, nil, 0, err
	}
	if path.Base(name) == ".gitignore" || !utf8.ValidString(name) || strings.ContainsFunc(name, unicode.IsControl) {
		return empty, nil, 0, errors.New("select an untracked file with a name that fits on one line")
	}
	abs, err := integrationPath(root, name)
	if err != nil {
		return empty, nil, 0, err
	}
	info, err := os.Lstat(abs)
	if err != nil || !info.Mode().IsRegular() {
		return empty, nil, 0, errors.New("select an untracked regular file")
	}
	untracked, err := gitStdout(ctx, root, nil, "--literal-pathspecs", "ls-files", "--others", "--exclude-standard", "-z", "--", name)
	if err != nil {
		return empty, nil, 0, err
	}
	if string(untracked) != name+"\x00" {
		return empty, nil, 0, errors.New("the file is already ignored or tracked. Refresh Changes")
	}
	var data []byte
	var mode os.FileMode
	for dir := path.Dir(name); ; dir = path.Dir(dir) {
		key := path.Join(dir, ".gitignore")
		destination, err := integrationPath(root, key)
		if err != nil {
			return empty, nil, 0, err
		}
		stat, err := os.Lstat(destination)
		switch {
		case errors.Is(err, os.ErrNotExist):
			if dir != "." {
				continue
			}
		case err != nil:
			return empty, nil, 0, err
		default:
			data, err = fileio.ReadRegularNoFollow(ctx, destination, 1<<20)
			if err != nil {
				return empty, nil, 0, err
			}
			if bytes.ContainsRune(data, 0) || !utf8.Valid(data) {
				return empty, nil, 0, errors.New("edit this .gitignore in its original encoding")
			}
			mode = stat.Mode()
		}
		rel := strings.TrimPrefix(name, dir+"/")
		rule := "/" + strings.NewReplacer(`\`, `\\`, "*", `\*`, "?", `\?`, "[", `\[`, "]", `\]`, " ", `\ `).Replace(rel)
		token := gitReviewDigest(root, name, key, rule, fmt.Sprint(mode, stat != nil), string(data))
		return GitIgnorePreview{Root: root, Path: name, IgnoreFile: key, Rule: rule, Token: token, Exists: stat != nil}, data, mode, nil
	}
}

// PreviewIgnore reads the nearest .gitignore, or selects a new one at the root.
func (s *GitService) PreviewIgnore(ctx context.Context, name string) (GitIgnorePreview, error) {
	if err := s.lock(ctx); err != nil {
		return GitIgnorePreview{}, err
	}
	defer s.unlock()
	v, _, _, err := s.inspectIgnore(ctx, name)
	return v, err
}

// ApplyGitIgnore adds the reviewed rule without staging, deleting or changing
// the selected file. Check live documents and never overwrite a later edit.
func ApplyGitIgnore(ctx context.Context, s *GitService, docs *DocumentService, v GitIgnorePreview) error {
	if v.Token == "" {
		return ErrGitReviewStale
	}
	preview, err := s.PreviewIgnore(ctx, v.Path)
	if err != nil {
		return err
	}
	if preview != v {
		return ErrGitReviewStale
	}
	dst := filepath.Join(v.Root, filepath.FromSlash(v.IgnoreFile))
	run := func() error {
		unlock, err := fileio.LockMutationContext(ctx)
		if err != nil {
			return err
		}
		defer unlock()
		if err := s.lock(ctx); err != nil {
			return err
		}
		defer s.unlock()
		check, old, mode, err := s.inspectIgnore(ctx, v.Path)
		if err != nil {
			return err
		}
		if check != v {
			return ErrGitReviewStale
		}
		eol := []byte("\n")
		if bytes.Contains(old, []byte("\r\n")) {
			eol = []byte("\r\n")
		}
		data := bytes.Clone(old)
		if len(data) > 0 && data[len(data)-1] != '\n' {
			data = append(data, eol...)
		}
		data = append(data, v.Rule...)
		data = append(data, eol...)
		verify := func() error {
			now, _, _, err := s.inspectIgnore(ctx, v.Path)
			if err != nil {
				return err
			}
			if now != v {
				return ErrGitReviewStale
			}
			return nil
		}
		if !v.Exists {
			return fileio.WriteAtomicNewChecked(dst, data, 0644, verify)
		}
		return fileio.WriteAtomicChecked(dst, data, mode.Perm(), verify)
	}
	if docs != nil {
		return docs.WithHistoryMutation(ctx, []string{dst}, run)
	}
	return run()
}
