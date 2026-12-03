package core

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"

	"crude/workspace/fileio"
)

// coreWatchWalkFS lets the standard fs.WalkDir keep its ordering, error and
// skip semantics while opening directories with delete sharing. Go's ordinary
// Windows os.ReadDir does not share deletion and can block a build removing a
// directory while the watcher scans it.
type coreWatchWalkFS struct {
	root string
}

func (w coreWatchWalkFS) path(name string) (string, error) {
	local, err := filepath.Localize(name)
	if err != nil {
		return "", &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	return filepath.Join(w.root, local), nil
}

func (w coreWatchWalkFS) open(name string) (*os.File, error) {
	path, err := w.path(name)
	if err != nil {
		return nil, err
	}
	return fileio.OpenDirectorySharedDelete(path)
}

func (w coreWatchWalkFS) Open(name string) (fs.File, error) {
	return w.open(name)
}

func (w coreWatchWalkFS) Stat(name string) (fs.FileInfo, error) {
	path, err := w.path(name)
	if err != nil {
		return nil, err
	}
	// Match filepath.WalkDir: do not follow a root symlink.
	return os.Lstat(path)
}

func (w coreWatchWalkFS) ReadDir(name string) ([]fs.DirEntry, error) {
	file, err := w.open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	entries, err := file.ReadDir(-1)
	slices.SortFunc(entries, func(a, b fs.DirEntry) int {
		return strings.Compare(a.Name(), b.Name())
	})
	return entries, err
}

func walkCoreWatch(root string, visit fs.WalkDirFunc) error {
	return fs.WalkDir(coreWatchWalkFS{root: root}, ".", func(name string, entry fs.DirEntry, err error) error {
		return visit(filepath.Join(root, filepath.FromSlash(name)), entry, err)
	})
}

// Win32 maps STATUS_DELETE_PENDING to the same access error as a denied
// directory. Ask for the native status of that name under its parent before
// reporting a coverage gap. This extra lookup runs only on a failed lookup;
// it never admits an unreadable live branch or masks a backend overflow.
func watchEntryError(path string, err error) error {
	if errors.Is(err, windows.ERROR_DELETE_PENDING) {
		return fs.ErrNotExist
	}
	if !errors.Is(err, fs.ErrPermission) {
		return err
	}
	parent, openErr := fileio.OpenDirectorySharedDelete(filepath.Dir(path))
	if openErr != nil {
		if errors.Is(openErr, fs.ErrNotExist) {
			return fs.ErrNotExist
		}
		return err
	}
	defer parent.Close()
	name, nameErr := windows.NewNTUnicodeString(filepath.Base(path))
	if nameErr != nil {
		return err
	}
	attrs := windows.OBJECT_ATTRIBUTES{RootDirectory: windows.Handle(parent.Fd()), ObjectName: name, Attributes: windows.OBJ_CASE_INSENSITIVE}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	var h windows.Handle
	var ioStatus windows.IO_STATUS_BLOCK
	status := windows.NtCreateFile(&h, windows.FILE_READ_ATTRIBUTES, &attrs, &ioStatus, nil, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, windows.FILE_OPEN, windows.FILE_OPEN_REPARSE_POINT, 0, 0)
	switch status {
	case nil:
		_ = windows.CloseHandle(h)
	case windows.STATUS_DELETE_PENDING, windows.STATUS_OBJECT_NAME_NOT_FOUND, windows.STATUS_OBJECT_PATH_NOT_FOUND:
		return fs.ErrNotExist
	}
	return err
}
