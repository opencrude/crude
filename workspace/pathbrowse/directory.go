package pathbrowse

import (
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// DirectoryEntry is presentation-neutral metadata for one browser row.
// ModTime and Size are zero when the entry's metadata cannot be read;
// folders have no size.
type DirectoryEntry struct {
	Name    string
	Path    string
	IsDir   bool
	ModTime time.Time
	Size    int64
}

// DirectoryListing is a canonical directory path and its immediate children.
type DirectoryListing struct {
	Path    string
	Entries []DirectoryEntry
}

// ReadDirectory enumerates an explicit path without retaining a
// Workspace. Async UI requests use it so an unresponsive filesystem call
// cannot keep an obsolete workspace graph alive after a project switch.
func ReadDirectory(path string) (DirectoryListing, error) {
	return readDirectory(path, os.ReadDir)
}

func readDirectory(
	path string,
	readDir func(string) ([]os.DirEntry, error),
) (DirectoryListing, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return DirectoryListing{}, fmt.Errorf("resolve directory %q: %w", path, err)
	}
	abs = filepath.Clean(abs)
	entries, err := readDir(abs)
	if err != nil {
		return DirectoryListing{Path: abs}, fmt.Errorf("read directory %q: %w", abs, err)
	}
	listing := DirectoryListing{Path: abs, Entries: make([]DirectoryEntry, 0, len(entries))}
	for _, entry := range entries {
		item := DirectoryEntry{Name: entry.Name(), Path: filepath.Join(abs, entry.Name()), IsDir: entry.IsDir()}
		// Sorting by date or size needs the metadata; a vanished entry
		// keeps its name and sorts as unknown.
		if info, err := entry.Info(); err == nil {
			item.ModTime = info.ModTime()
			if !item.IsDir {
				item.Size = info.Size()
			}
		}
		listing.Entries = append(listing.Entries, item)
	}
	return listing, nil
}
