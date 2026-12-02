package workspace

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"crude/text/textencoding"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
)

// GitLineHistoryQuery identifies a saved, unchanged file and a one-based,
// inclusive line range. Later pages keep the first page's immutable commit.
type GitLineHistoryQuery struct {
	Path, Digest, Head  string
	First, Last, Offset int
}

// GitLineHistoryPage reports the commit used to anchor the range and its history.
type GitLineHistoryPage struct {
	Head string
	Page GitLogPage
}

// ErrGitLineHistoryChanged means the file cannot be mapped to the commit without
// guessing whether a selected line was changed, added, or moved.
var ErrGitLineHistoryChanged = errors.New("the file differs from the commit. Select lines in an unchanged file")

// GitLineHistoryDigest hashes canonical UTF-8 while ignoring CRLF versus LF.
func GitLineHistoryDigest(text string) string {
	hash := sha256.Sum256([]byte(strings.ReplaceAll(text, "\r\n", "\n")))
	return hex.EncodeToString(hash[:])
}

// LineHistory reads the history of exact editor lines using native Git. It
// refuses to map changed files and never searches other worktrees or refs.
func (s *GitService) LineHistory(ctx context.Context, query GitLineHistoryQuery) (GitLineHistoryPage, error) {
	if digest, err := hex.DecodeString(query.Digest); err != nil || len(digest) != sha256.Size ||
		query.First < 1 || query.Last < query.First || query.Offset < 0 || !filepath.IsAbs(query.Path) ||
		(query.Head == "" && query.Offset != 0) || (query.Head != "" && !gitLogHash(query.Head)) {
		return GitLineHistoryPage{}, errors.New("Select a valid range of saved lines")
	}
	if err := s.lock(ctx); err != nil {
		return GitLineHistoryPage{}, err
	}
	defer s.unlock()
	repo, root, err := s.open()
	if err != nil {
		return GitLineHistoryPage{}, err
	}
	defer closeGitRepository(repo)
	owner, err := s.RepositoryForPath(ctx, query.Path)
	if err != nil {
		return GitLineHistoryPage{}, err
	}
	if owner != root {
		return GitLineHistoryPage{}, errors.New("the file belongs to a different Git repository")
	}
	rel, err := gitReviewPath(root, "", query.Path)
	if err != nil {
		return GitLineHistoryPage{}, err
	}
	head := query.Head
	if head == "" {
		reference, err := repo.Head()
		if errors.Is(err, plumbing.ErrReferenceNotFound) {
			return GitLineHistoryPage{}, errors.New("Commit this file before you open line history")
		}
		if err != nil {
			return GitLineHistoryPage{}, err
		}
		head = reference.Hash().String()
	}
	commit, err := repo.CommitObject(plumbing.NewHash(head))
	if err != nil {
		return GitLineHistoryPage{}, err
	}
	tree, err := commit.Tree()
	if err != nil {
		return GitLineHistoryPage{}, err
	}
	state := gitReviewState{repo: repo}
	file, err := state.treeFile(ctx, tree, rel)
	if err != nil {
		return GitLineHistoryPage{}, err
	}
	if !file.present || file.metadataOnly || (file.mode != filemode.Regular && file.mode != filemode.Executable && file.mode != filemode.Deprecated) ||
		!utf8.ValidString(file.text) || strings.ContainsRune(file.text, '\x00') {
		return GitLineHistoryPage{}, errors.New("line history requires a committed text file")
	}
	// Git traces the LF line numbers of the original blob, not a smudged or
	// text-converted view. Check the same full text and actual blob line count.
	lines := strings.Count(file.text, "\n")
	if file.text != "" && !strings.HasSuffix(file.text, "\n") {
		lines++
	}
	if query.Last > lines || GitLineHistoryDigest(strings.TrimPrefix(file.text, "\ufeff")) != query.Digest {
		return GitLineHistoryPage{}, ErrGitLineHistoryChanged
	}
	disk, err := gitReviewDiskFileMode(ctx, root, rel, false, false)
	if err != nil {
		return GitLineHistoryPage{}, err
	}
	if !disk.present || disk.metadataOnly || (disk.mode != filemode.Regular && disk.mode != filemode.Executable) {
		return GitLineHistoryPage{}, ErrGitLineHistoryChanged
	}
	text, _, err := textencoding.DecodeText([]byte(disk.text))
	if err != nil || GitLineHistoryDigest(string(text)) != query.Digest {
		return GitLineHistoryPage{}, ErrGitLineHistoryChanged
	}
	const limit = 30
	entries, more, err := gitLogRead(ctx, root, limit, "--no-ext-diff", "--no-textconv", "--skip="+strconv.Itoa(query.Offset),
		"-L", fmt.Sprintf("%d,%d:%s", query.First, query.Last, rel), head)
	return GitLineHistoryPage{Head: head, Page: GitLogPage{RepositoryRoot: root, Entries: entries, HasMore: more}}, err
}
