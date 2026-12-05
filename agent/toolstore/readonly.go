package toolstore

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
)

// sealTree makes every file and directory below dir read-only, children
// before their parents, then syncs their metadata and directory entries. dir
// itself is not made read-only. Links are not followed.
func sealTree(dir string) error {
	type item struct {
		path string
		mode fs.FileMode
	}
	var items []item
	err := filepath.WalkDir(dir, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if name == dir {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		items = append(items, item{path: name, mode: info.Mode()})
		return nil
	})
	if err != nil {
		return err
	}
	for _, item := range slices.Backward(items) {
		switch {
		case item.mode.IsDir():
			if err := sealDir(item.path); err != nil {
				return err
			}
			if err := syncDir(item.path); err != nil {
				return err
			}
		case item.mode.IsRegular():
			if err := sealFile(item.path, item.mode&0o111 != 0); err != nil {
				return err
			}
			if err := syncFile(item.path); err != nil {
				return err
			}
		}
	}
	return syncDir(dir)
}

// unsealTree restores write permission on dir and everything below it,
// parents before their children. Links are not followed, so nothing outside
// dir changes.
func unsealTree(dir string) error {
	return filepath.WalkDir(dir, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		switch {
		case entry.IsDir():
			if err := unsealDir(name); err != nil {
				return err
			}
		case entry.Type().IsRegular():
			if err := unsealFile(name); err != nil {
				return err
			}
		}
		return nil
	})
}

// removeTree deletes a tree that the store owns, after it restores write
// permission inside it.
func removeTree(dir string) error {
	info, err := os.Lstat(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.IsDir() {
		if err := unsealTree(dir); err != nil {
			return err
		}
	}
	return os.RemoveAll(dir)
}
