//go:build !windows

package fileio

import (
	"io"
	"os"
)

// OpenReadSharedDelete opens a read handle; Unix permits concurrent renames.
func OpenReadSharedDelete(path string) (*os.File, error) {
	return os.Open(path)
}

// ReadFileSharedDelete reads a whole file; Unix permits concurrent renames.
func ReadFileSharedDelete(path string) ([]byte, error) {
	return os.ReadFile(path)
}

// OpenDirectorySharedDelete opens a directory; Unix permits concurrent renames.
func OpenDirectorySharedDelete(path string) (*os.File, error) {
	return os.Open(path)
}

// ReadPrefixSharedDelete fills buf up to EOF without blocking a rename.
func ReadPrefixSharedDelete(path string, buf []byte) (int, error) {
	f, err := OpenReadSharedDelete(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	n, err := io.ReadFull(f, buf)
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		err = nil
	}
	return n, err
}
