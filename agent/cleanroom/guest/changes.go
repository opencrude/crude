package guest

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/go-git/go-git/v5/plumbing/format/gitignore"

	"crude/agent/cleanroom"
)

// WriteChanges writes the clean room's changes as one ChangeSet in JSON.
func WriteChanges(layout Layout, out io.Writer) error {
	set, err := Changes(layout)
	if err != nil {
		return err
	}
	writer := bufio.NewWriter(out)
	if err := json.NewEncoder(writer).Encode(set); err != nil {
		return err
	}
	return writer.Flush()
}

// Changes compares the workspace with what the guest copied in. It follows
// the workspace's Git ignore rules, never reports Git's own folder, and
// skips symbolic links and files that are too large, with the reason.
func Changes(layout Layout) (cleanroom.ChangeSet, error) {
	set := cleanroom.ChangeSet{Version: cleanroom.RoomVersion, Changes: []cleanroom.Change{}}
	recorded, err := readBaseline(layout)
	if err != nil {
		return set, err
	}
	ignore := newIgnore(layout.Workspace)
	seen := make(map[string]bool, len(recorded))
	var total int64
	skip := func(key, reason string) {
		set.Skipped = append(set.Skipped, cleanroom.Skipped{Path: key, Reason: reason})
	}
	err = filepath.WalkDir(layout.Workspace, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(layout.Workspace, name)
		if err != nil {
			return err
		}
		if rel == "." {
			ignore.enter(name, nil)
			return nil
		}
		key := filepath.ToSlash(rel)
		parts := strings.Split(key, "/")
		if entry.IsDir() {
			if strings.EqualFold(entry.Name(), ".git") || ignore.match(parts, true) {
				return filepath.SkipDir
			}
			ignore.enter(name, parts)
			return nil
		}
		if ignore.match(parts, false) {
			// An ignored file that the guest copied in counts as unchanged.
			seen[key] = true
			return nil
		}
		seen[key] = true
		before, existed := recorded[key]
		info, err := entry.Info()
		if err != nil {
			return err
		}
		switch mode := info.Mode(); {
		case mode&fs.ModeSymlink != 0:
			link, err := os.Readlink(name)
			if err != nil {
				return err
			}
			if !existed || before.Link != link {
				skip(key, "a symbolic link is not brought back")
			}
			return nil
		case !mode.IsRegular():
			return nil
		}
		hash, err := fileHash(name)
		if err != nil {
			return err
		}
		executable := info.Mode().Perm()&0o111 != 0
		if existed && before.Link == "" && before.Hash == hash && before.Executable == executable {
			return nil
		}
		if info.Size() > cleanroom.MaxChangeFileBytes {
			skip(key, fmt.Sprintf("the file is larger than %d MiB", cleanroom.MaxChangeFileBytes>>20))
			return nil
		}
		if total+info.Size() > cleanroom.MaxChangeSetBytes/2 {
			skip(key, "the changes are too large to bring back at one time")
			return nil
		}
		data, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		total += int64(len(data))
		change := cleanroom.Change{Path: key, Kind: cleanroom.ChangeAdd, Data: data, Executable: executable}
		if existed {
			if before.Link != "" {
				skip(key, "a symbolic link became a file")
				return nil
			}
			change.Kind, change.Base = cleanroom.ChangeModify, before.Hash
		}
		set.Changes = append(set.Changes, change)
		return nil
	})
	if err != nil {
		return set, err
	}
	for key, before := range recorded {
		if seen[key] {
			continue
		}
		parts := strings.Split(key, "/")
		if slices.ContainsFunc(parts, func(part string) bool { return strings.EqualFold(part, ".git") }) || ignore.matchPath(parts) {
			continue
		}
		if before.Link != "" {
			skip(key, "a symbolic link is not brought back")
			continue
		}
		set.Changes = append(set.Changes, cleanroom.Change{Path: key, Kind: cleanroom.ChangeDelete, Base: before.Hash})
	}
	slices.SortFunc(set.Changes, func(a, b cleanroom.Change) int { return strings.Compare(a.Path, b.Path) })
	slices.SortFunc(set.Skipped, func(a, b cleanroom.Skipped) int { return strings.Compare(a.Path, b.Path) })
	return set, nil
}

func fileHash(name string) (string, error) {
	file, err := os.Open(name)
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	digest := sha256.New()
	if _, err := io.Copy(digest, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

// ignoreRules collects Git ignore patterns while a walk enters folders,
// parent before child, so a deeper file overrides its parents as in Git.
type ignoreRules struct {
	root     string
	patterns []gitignore.Pattern
	matcher  gitignore.Matcher
}

func newIgnore(root string) *ignoreRules {
	rules := &ignoreRules{root: root}
	rules.add(filepath.Join(root, ".git", "info", "exclude"), nil)
	return rules
}

func (r *ignoreRules) enter(dir string, domain []string) {
	r.add(filepath.Join(dir, ".gitignore"), domain)
}

func (r *ignoreRules) add(name string, domain []string) {
	file, err := os.Open(name)
	if err != nil {
		return
	}
	defer func() { _ = file.Close() }()
	scanner := bufio.NewScanner(file)
	var added []gitignore.Pattern
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "#") && strings.TrimSpace(line) != "" {
			added = append(added, gitignore.ParsePattern(line, domain))
		}
	}
	if scanner.Err() != nil || len(added) == 0 {
		return
	}
	r.patterns = append(r.patterns, added...)
	r.matcher = nil
}

func (r *ignoreRules) match(parts []string, dir bool) bool {
	if len(r.patterns) == 0 {
		return false
	}
	if r.matcher == nil {
		r.matcher = gitignore.NewMatcher(r.patterns)
	}
	return r.matcher.Match(parts, dir)
}

// matchPath reports whether a path that no longer exists, or any folder
// above it, is ignored.
func (r *ignoreRules) matchPath(parts []string) bool {
	for i := 1; i < len(parts); i++ {
		if r.match(parts[:i], true) {
			return true
		}
	}
	return r.match(parts, false)
}
