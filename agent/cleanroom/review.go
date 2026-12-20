package cleanroom

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"crude/text/unidiff"
)

// ReviewItem is one change of a clean room, checked against the host's
// workspace folder.
type ReviewItem struct {
	Change Change
	// Host is the file's absolute path on the host.
	Host string
	// Current is the host file's bytes now; nil when it does not exist.
	Current []byte
	// Conflict says why the change cannot come back; empty when it can.
	Conflict string
	// Sensitive says why the change needs a second look: the host runs or
	// reads the file by itself, for example an editor task or an environment
	// file. Empty for an ordinary file.
	Sensitive string
	// Diff is a unified diff of a text change; empty for binary files.
	Diff           string
	Added, Removed int
	Binary         bool
}

// Review is a change set checked against the host's workspace folder.
type Review struct {
	Items   []ReviewItem
	Skipped []Skipped
}

// Ready returns the changes that can come back.
func (r Review) Ready() []ReviewItem {
	var out []ReviewItem
	for _, item := range r.Items {
		if item.Conflict == "" {
			out = append(out, item)
		}
	}
	return out
}

// sensitiveReason returns why a change to a path needs a second look, from
// the pinned list, or nothing for an ordinary file.
func sensitiveReason(name string) string {
	lower := strings.ToLower(name)
	base := lower
	if _, after, ok := strings.CutLast(lower, "/"); ok {
		base = after
	}
	for _, entry := range secondLook {
		path := strings.ToLower(entry.Path)
		switch entry.Match {
		case "folder":
			if strings.HasPrefix(lower, path) || strings.Contains(lower, "/"+path) {
				return entry.Reason
			}
		case "name-and-variants":
			if base == path || strings.HasPrefix(base, path+".") {
				return entry.Reason
			}
		case "name":
			if base == path {
				return entry.Reason
			}
		}
	}
	return ""
}

// secondLook is the pinned list of files and folders that need a second look.
var secondLook = LoadPins().SecondLook

// ReviewChanges checks a validated change set against the host's workspace
// folder. A change conflicts when the host file changed after the clean
// room copied it, when a new file's name is taken, or when a folder on its
// path is a link: Crude never writes through a link.
func ReviewChanges(root string, set ChangeSet) (Review, error) {
	if err := set.Validate(); err != nil {
		return Review{}, err
	}
	review := Review{Skipped: append([]Skipped(nil), set.Skipped...)}
	for _, change := range set.Changes {
		item := ReviewItem{Change: change, Host: filepath.Join(root, filepath.FromSlash(change.Path))}
		item.Sensitive = sensitiveReason(change.Path)
		if reason := linkOnPath(root, change.Path); reason != "" {
			item.Conflict = reason
			review.Items = append(review.Items, item)
			continue
		}
		info, err := os.Lstat(item.Host)
		exists := err == nil
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return Review{}, err
		}
		if exists && !info.Mode().IsRegular() {
			item.Conflict = "on this computer this is not a regular file"
			review.Items = append(review.Items, item)
			continue
		}
		if exists {
			if item.Current, err = os.ReadFile(item.Host); err != nil {
				return Review{}, err
			}
		}
		switch change.Kind {
		case ChangeAdd:
			if exists && !bytes.Equal(item.Current, change.Data) {
				item.Conflict = "a file with this name was added on this computer after the clean room started"
			}
		case ChangeModify, ChangeDelete:
			switch {
			case !exists:
				item.Conflict = "the file was removed on this computer after the clean room copied it"
			case digest(item.Current) != change.Base:
				item.Conflict = "the file changed on this computer after the clean room copied it"
			}
		}
		item.Binary = !utf8.Valid(item.Current) || !utf8.Valid(change.Data) || bytes.IndexByte(change.Data, 0) >= 0 || bytes.IndexByte(item.Current, 0) >= 0
		if !item.Binary {
			item.Diff, item.Added, item.Removed = unidiff.GenerateDiff(string(item.Current), string(change.Data), change.Path)
		}
		review.Items = append(review.Items, item)
	}
	return review, nil
}

// linkOnPath reports a folder on a path that is a link or not a folder.
func linkOnPath(root, name string) string {
	parts := strings.Split(name, "/")
	current := root
	for _, part := range parts[:len(parts)-1] {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if errors.Is(err, fs.ErrNotExist) {
			return ""
		}
		if err != nil {
			return err.Error()
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return fmt.Sprintf("the folder %s is a link on this computer", filepath.ToSlash(strings.TrimPrefix(current, root+string(filepath.Separator))))
		}
		if !info.IsDir() {
			return fmt.Sprintf("%s is a file on this computer, not a folder", filepath.ToSlash(strings.TrimPrefix(current, root+string(filepath.Separator))))
		}
	}
	if info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(name))); err == nil && info.Mode()&fs.ModeSymlink != 0 {
		return "on this computer the file is a link"
	}
	return ""
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
