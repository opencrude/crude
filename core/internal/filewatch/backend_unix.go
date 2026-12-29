//go:build !windows

package filewatch

import (
	"path/filepath"

	"github.com/fsnotify/fsnotify"
)

const nativeSubtree = false

type nativeWatcher = fsnotify.Watcher

func (Feed) newNativeWatcher(_ watchRoot) (*fsnotify.Watcher, error) {
	return fsnotify.NewWatcher()
}

// PathKey normalizes a path for notification matching on this platform.
func PathKey(path string) string { return filepath.Clean(path) }

func addNativeParent(w *fsnotify.Watcher, root string) bool {
	parent := filepath.Dir(root)
	return parent == root || w.Add(parent) == nil
}
