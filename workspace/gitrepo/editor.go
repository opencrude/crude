package gitrepo

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"crude/text/textdiff"
	"crude/text/textencoding"
)

// BlameLine is porcelain blame for one 1-based file line.
type BlameLine struct {
	Line        int
	Hash        string
	ShortHash   string
	Author      string
	Email       string
	When        time.Time
	Subject     string
	Uncommitted bool
}

// FileAnnotation is the editor-local Git projection for one path.
type FileAnnotation struct {
	HeadContent           string
	Path                  string
	Blame                 []BlameLine
	Hunks                 []textdiff.Hunk
	Conflicted            bool
	IgnoreRevsFileSkipped bool
}

// AnnotateFile reads blame and HEAD-vs-content line edits for absPath.
// content is the editor buffer (unsaved text included). Results are
// presentation-neutral; the TUI owns gutter paint and hover.
func (s *Service) AnnotateFile(ctx context.Context, absPath, content string) (FileAnnotation, error) {
	return s.AnnotateFileWithOptions(ctx, absPath, content, BlameOptions{})
}

// AnnotateFileWithOptions reads the same buffer and hunks with optional blame flags.
func (s *Service) AnnotateFileWithOptions(ctx context.Context, absPath, content string, options BlameOptions) (FileAnnotation, error) {
	if s == nil {
		return FileAnnotation{}, errorsNewGitUnavailable()
	}
	if err := ctx.Err(); err != nil {
		return FileAnnotation{}, err
	}
	if err := s.lock(ctx); err != nil {
		return FileAnnotation{}, err
	}
	defer s.unlock()

	repo, root, err := s.open()
	if err != nil {
		return FileAnnotation{}, err
	}
	closeGitRepository(repo)
	rel, err := repoRelPath(root, absPath)
	if err != nil {
		return FileAnnotation{}, err
	}

	annotation := FileAnnotation{Path: absPath}
	attrs, err := gitLFSPaths(ctx, root, []string{rel})
	if err != nil {
		return FileAnnotation{}, err
	}
	if attrs[rel] {
		// A pointer is not a text baseline. Reading an annotation must never
		// download or expand a model/dataset through a smudge filter.
		return annotation, nil
	}
	// HEAD in the working-tree form Git checks out here; the buffer is in that
	// form too. Matching still ignores CRLF/LF so an LF buffer Git considers
	// clean under core.autocrlf is not marked changed either.
	head, headErr := gitCheckoutText(ctx, root, rel, "HEAD:"+rel)
	if headErr == nil {
		decoded, _, err := textencoding.DecodeText([]byte(head))
		head, headErr = string(decoded), err
	}
	if err := ctx.Err(); err != nil {
		return FileAnnotation{}, err
	}
	if errors.Is(headErr, ErrNotInstalled) {
		return FileAnnotation{}, headErr
	}
	if headErr == nil {
		annotation.HeadContent = head
		annotation.Hunks = textdiff.ContentHunks(head, content)
	} else if isUntrackedGitError(headErr) {
		annotation.Hunks = textdiff.ContentHunks("", content)
	} else if !s.hasHEAD(ctx, root) {
		annotation.Hunks = textdiff.ContentHunks("", content)
	} else {
		return FileAnnotation{}, headErr
	}
	annotation.Conflicted = s.isConflicted(ctx, root, rel)
	blame, blameErr := options.blameFile(ctx, root, rel, content)
	if blameErr != nil && !options.DisableIgnoreRevsFile && ctx.Err() == nil {
		if configured, err := gitStdout(ctx, root, nil, "config", "--get-all", "blame.ignoreRevsFile"); err == nil && len(bytes.TrimSpace(configured)) > 0 {
			options.DisableIgnoreRevsFile = true
			blame, blameErr = options.blameFile(ctx, root, rel, content)
			annotation.IgnoreRevsFileSkipped = blameErr == nil
		}
	}
	if blameErr == nil {
		annotation.Blame = blame
	}
	if err := ctx.Err(); err != nil {
		return FileAnnotation{}, err
	}
	return annotation, nil
}

func (s *Service) hasHEAD(ctx context.Context, root string) bool {
	_, err := gitStdout(ctx, root, nil, "rev-parse", "--verify", "HEAD")
	return err == nil
}

func (s *Service) isConflicted(ctx context.Context, root, rel string) bool {
	out, err := gitStdout(ctx, root, nil, "ls-files", "-u", "--", rel)
	return err == nil && strings.TrimSpace(string(out)) != ""
}

func errorsNewGitUnavailable() error {
	return fmt.Errorf("git service is unavailable")
}

func repoRelPath(root, absPath string) (string, error) {
	abs, err := filepath.Abs(absPath)
	if err != nil {
		return "", fmt.Errorf("resolve %q: %w", absPath, err)
	}
	rel, err := filepath.Rel(root, abs)
	if err != nil {
		return "", fmt.Errorf("path %q is outside the repository: %w", absPath, err)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path %q is outside the repository", absPath)
	}
	return filepath.ToSlash(rel), nil
}

func isUntrackedGitError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "exists on disk, but not in") ||
		strings.Contains(msg, "does not exist in") ||
		strings.Contains(msg, "bad revision") ||
		strings.Contains(msg, "unknown revision") ||
		strings.Contains(msg, "invalid object name") ||
		strings.Contains(msg, "ambiguous argument") ||
		strings.Contains(msg, "does not have any commits") ||
		strings.Contains(msg, "is outside repository")
}

func parseBlamePorcelain(text string) ([]BlameLine, error) {
	sc := bufio.NewScanner(strings.NewReader(text))
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	var (
		out      []BlameLine
		current  BlameLine
		haveMeta bool
	)
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "\t") {
			if current.Line > 0 {
				out = append(out, current)
			}
			continue
		}
		fields := strings.Fields(line)
		if len(fields) >= 3 && len(fields[0]) >= 8 && isHex(fields[0]) {
			final, err := strconv.Atoi(fields[2])
			if err != nil {
				continue
			}
			hash := fields[0]
			if !haveMeta || current.Hash != hash {
				current = BlameLine{Hash: hash, ShortHash: shortGitHash(hash)}
				haveMeta = true
			} else {
				current.Line = 0
			}
			current.Hash = hash
			current.ShortHash = shortGitHash(hash)
			current.Uncommitted = isZeroGitHash(hash)
			current.Line = final
			continue
		}
		switch {
		case strings.HasPrefix(line, "author "):
			current.Author = strings.TrimPrefix(line, "author ")
		case strings.HasPrefix(line, "author-mail "):
			current.Email = strings.Trim(strings.TrimPrefix(line, "author-mail "), "<>")
		case strings.HasPrefix(line, "author-time "):
			sec, err := strconv.ParseInt(strings.TrimPrefix(line, "author-time "), 10, 64)
			if err == nil {
				current.When = time.Unix(sec, 0)
			}
		case strings.HasPrefix(line, "summary "):
			current.Subject = strings.TrimPrefix(line, "summary ")
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func isHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return len(s) > 0
}

func isZeroGitHash(hash string) bool {
	if hash == "" {
		return true
	}
	for i := 0; i < len(hash); i++ {
		if hash[i] != '0' {
			return false
		}
	}
	return true
}
