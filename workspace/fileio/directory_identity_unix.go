//go:build linux || darwin

package fileio

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

type nativeDirectoryIdentityHandle int

func openDirectoryMetadata(path string) (*os.File, error) {
	h, err := openDirectoryMetadataAt(unix.AT_FDCWD, path)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), path), nil
}

func openDirectoryIdentityRoot(root string) (directoryIdentityHandle, error) {
	return openDirectoryMetadataAt(unix.AT_FDCWD, root)
}

func openDirectoryMetadataAt(parent int, name string) (nativeDirectoryIdentityHandle, error) {
	fd, err := unix.Openat(parent, name, directoryIdentityAccess|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return 0, fmt.Errorf("open no-follow directory: %w", err)
	}
	return nativeDirectoryIdentityHandle(fd), nil
}

func (h nativeDirectoryIdentityHandle) openChild(name string) (directoryIdentityHandle, error) {
	return openDirectoryMetadataAt(int(h), name)
}

func (h nativeDirectoryIdentityHandle) close() error {
	return unix.Close(int(h))
}
