package fileio

import (
	"fmt"
	"os"
)

// SameFileStamp compares the identity, mode, size and time of two observations.
// It does not prove equal contents when a writer can preserve metadata.
func SameFileStamp(a, b os.FileInfo) bool {
	return a != nil && b != nil && os.SameFile(a, b) && a.Size() == b.Size() &&
		a.Mode() == b.Mode() && a.ModTime().Equal(b.ModTime())
}

// FileStamp is a metadata observation for detecting lost file events. It
// includes the filesystem's change time, not only the editable write time.
type FileStamp struct {
	info    os.FileInfo
	changed int64
}

// ReadFileStamp observes an existing regular file without reading its contents.
func ReadFileStamp(path string) (FileStamp, error) {
	info, changed, err := statFileChangeTime(path)
	if err != nil {
		return FileStamp{}, err
	}
	if !info.Mode().IsRegular() {
		return FileStamp{}, fmt.Errorf("not a regular file: %s", path)
	}
	return FileStamp{info, changed}, nil
}

// SameObservation reports whether both observations name the same file with
// the same metadata. It is not a byte-level comparison.
func (s FileStamp) SameObservation(other FileStamp) bool {
	return s.changed == other.changed && SameFileStamp(s.info, other.info)
}
