package gitrepo

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// gitRacyWindow is how long after its last write a working file may change
// again without a new modification time on some file systems. A file written
// inside the window gets a revision that never repeats, so a second write in
// the same clock tick is never mistaken for the first.
const gitRacyWindow = 2 * time.Second

// gitStatusEvidence maps a repository path to the modes and object names Git
// reported for it. With the working file's stamp it identifies the bytes a
// comparison of that path shows.
type gitStatusEvidence map[string]gitPathEvidence

type gitPathEvidence struct {
	staged   string // HEAD and index modes and objects, and a rename source
	worktree string // index mode and object, and the working-tree mode
	gitlink  bool   // the working-tree side is a submodule commit
}

// record keeps one porcelain v2 record's metadata fields. parts were split by
// parseGitStatusZ: "1 XY sub mH mI mW hH hI path", "2 XY sub mH mI mW hH hI
// Xscore path" and "u XY sub m1 m2 m3 mW h1 h2 h3 path".
func (e gitStatusEvidence) record(kind byte, parts [][]byte, source, name string) {
	field := func(i int) string { return string(parts[i]) }
	switch kind {
	case '1', '2':
		e[name] = gitPathEvidence{
			staged:   strings.Join([]string{field(3), field(6), field(4), field(7), source}, " "),
			worktree: strings.Join([]string{field(4), field(7), field(5)}, " "),
			gitlink:  field(5) == "160000",
		}
	case 'u':
		e[name] = gitPathEvidence{
			worktree: strings.Join([]string{field(3), field(4), field(5), field(6), field(7), field(8), field(9)}, " "),
			gitlink:  field(6) == "160000",
		}
	}
}

// stampGitChanges sets each change's Revision from the reported objects and
// the working file's size and modification time. Working files are only
// stated, never read; many are stated in parallel.
func stampGitChanges(root string, changes []Change, evidence gitStatusEvidence) {
	now := time.Now()
	nonce := strconv.FormatInt(now.UnixNano(), 36)
	conversion := gitConversionStamp(root, changes)
	disk := make([]string, len(changes))
	work := make([]int, 0, len(changes))
	for i, change := range changes {
		if change.Area != AreaStaged {
			work = append(work, i)
		}
	}
	stamp := func(i int) {
		change := changes[i]
		if evidence[change.Path].gitlink {
			disk[i] = gitLinkStamp(root, change.Path, nonce)
			return
		}
		disk[i] = gitDiskStamp(change.AbsolutePath, now, nonce)
	}
	const workers = 8
	if len(work) < 64 {
		for _, i := range work {
			stamp(i)
		}
	} else {
		var joined sync.WaitGroup
		for worker := range workers {
			joined.Go(func() {
				for j := worker; j < len(work); j += workers {
					stamp(work[j])
				}
			})
		}
		joined.Wait()
	}
	for i := range changes {
		change := &changes[i]
		facts := evidence[change.Path]
		var parts []string
		switch change.Area {
		case AreaStaged:
			parts = []string{"staged", facts.staged}
		case AreaWorking, AreaConflict:
			parts = []string{"working", facts.worktree, disk[i], conversion}
		default:
			parts = []string{"untracked", disk[i]}
		}
		change.Revision = gitRevisionDigest(append(parts, change.Code)...)
	}
}

func gitRevisionDigest(parts ...string) string {
	digest := sha256.New()
	for _, part := range parts {
		_, _ = io.WriteString(digest, strconv.Itoa(len(part)))
		_, _ = io.WriteString(digest, ":")
		_, _ = io.WriteString(digest, part)
	}
	return hex.EncodeToString(digest.Sum(nil)[:12])
}

// gitDiskStamp identifies a working file's bytes by its mode, size and
// modification time. A file still inside the racy window, or one that cannot
// be stated, gets the read's nonce: its revision never repeats.
func gitDiskStamp(abs string, now time.Time, nonce string) string {
	info, err := os.Lstat(abs)
	if errors.Is(err, os.ErrNotExist) {
		return "absent"
	}
	if err != nil {
		return "unknown " + nonce
	}
	modified := info.ModTime()
	stamp := info.Mode().String() + " " + strconv.FormatInt(info.Size(), 10) + " " + strconv.FormatInt(modified.UnixNano(), 10)
	if now.Sub(modified) < gitRacyWindow {
		stamp += " " + nonce
	}
	return stamp
}

// gitLinkStamp is the commit a submodule's worktree has checked out. A HEAD
// that only Git's resolver can read gets the read's nonce.
func gitLinkStamp(root, rel, nonce string) string {
	if head, ok := gitLinkHead(root, rel); ok {
		return "commit " + head
	}
	return "unknown " + nonce
}

// gitConversionStamp covers what decides the working-tree form of index
// blobs: attributes and repository configuration. Changing any of them
// changes every working-tree revision, so no comparison keeps an old
// conversion.
func gitConversionStamp(root string, changes []Change) string {
	files := []string{filepath.Join(root, ".gitattributes")}
	if dir, ok := gitWorktreeDir(root); ok {
		files = append(files, filepath.Join(dir, "info", "attributes"), filepath.Join(dir, "config"))
		if common, err := os.ReadFile(filepath.Join(dir, "commondir")); err == nil {
			shared := filepath.FromSlash(strings.TrimSpace(string(common)))
			if !filepath.IsAbs(shared) {
				shared = filepath.Join(dir, shared)
			}
			files = append(files, filepath.Join(shared, "info", "attributes"), filepath.Join(shared, "config"))
		}
	}
	for _, change := range changes {
		if path.Base(change.Path) == ".gitattributes" && !slices.Contains(files, change.AbsolutePath) {
			files = append(files, change.AbsolutePath)
		}
	}
	parts := make([]string, 0, len(files))
	for _, name := range files {
		info, err := os.Stat(name)
		if err != nil {
			parts = append(parts, "absent")
			continue
		}
		parts = append(parts, strconv.FormatInt(info.Size(), 10)+" "+strconv.FormatInt(info.ModTime().UnixNano(), 10))
	}
	return gitRevisionDigest(parts...)
}

// SameChangeList reports whether two change lists name the same paths, areas
// and states. It ignores Revision: a list read again after an edit inside the
// racy window still describes the same work.
func SameChangeList(a, b []Change) bool {
	return slices.EqualFunc(a, b, func(x, y Change) bool {
		x.Revision, y.Revision = "", ""
		return x == y
	})
}
