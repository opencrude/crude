package fileio

import "os"

// SameFileStamp compares the identity, mode, size and time of two observations.
// It does not prove equal contents when a writer can preserve metadata.
func SameFileStamp(a, b os.FileInfo) bool {
	return a != nil && b != nil && os.SameFile(a, b) && a.Size() == b.Size() &&
		a.Mode() == b.Mode() && a.ModTime().Equal(b.ModTime())
}
