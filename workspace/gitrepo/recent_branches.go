package gitrepo

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/storage/filesystem"
)

const (
	// recentBranchLimit is how many branches the switcher offers as recent.
	recentBranchLimit = 5
	// recentLogTail is the end of the HEAD log that is read for them.
	recentLogTail = 64 << 10
)

// markRecentBranches ranks the branches that were checked out last in this
// worktree. Git records each switch in the log of HEAD. Without that log no
// branch is recent.
func markRecentBranches(repo *git.Repository, local []BranchSummary) {
	store, ok := repo.Storer.(*filesystem.Storage)
	if !ok {
		return
	}
	file, err := os.Open(filepath.Join(store.Filesystem().Root(), "logs", "HEAD"))
	if err != nil {
		return
	}
	defer file.Close()
	size, err := file.Seek(0, io.SeekEnd)
	if err != nil {
		return
	}
	if _, err := file.Seek(max(0, size-recentLogTail), io.SeekStart); err != nil {
		return
	}
	tail, err := io.ReadAll(io.LimitReader(file, recentLogTail))
	if err != nil {
		return
	}
	rows := make(map[string]int, len(local))
	for i, branch := range local {
		if !branch.Current {
			rows[branch.Name] = i
		}
	}
	rank := 0
	for len(tail) > 0 && rank < recentBranchLimit {
		at := bytes.LastIndexByte(bytes.TrimSuffix(tail, []byte("\n")), '\n') + 1
		_, message, _ := strings.Cut(string(tail[at:]), "\t")
		tail = tail[:at]
		names, switched := strings.CutPrefix(strings.TrimSpace(message), "checkout: moving from ")
		from, to, ok := strings.Cut(names, " to ")
		if !switched || !ok {
			continue
		}
		for _, name := range []string{to, from} {
			if i, known := rows[name]; known && rank < recentBranchLimit {
				rank++
				local[i].Recent = rank
				delete(rows, name)
			}
		}
	}
}
