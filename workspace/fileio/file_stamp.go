package fileio

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"time"
)

// SameFileStamp compares the identity, mode, size and time of two observations.
// It does not prove equal contents when a writer can preserve metadata.
func SameFileStamp(a, b os.FileInfo) bool {
	return a != nil && b != nil && os.SameFile(a, b) && a.Size() == b.Size() &&
		a.Mode() == b.Mode() && a.ModTime().Equal(b.ModTime())
}

// FileChangeVersion returns a metadata token for a paged reader. Include
// the filesystem change clock, which a rewrite can leave out of the mtime.
// Never hash a multi-gigabyte file on every page request.
func FileChangeVersion(path string, expected os.FileInfo) (string, error) {
	info, changed, err := statFileChangeTime(path)
	if err != nil {
		return "", err
	}
	if !SameFileStamp(expected, info) {
		return "", fmt.Errorf("file changed while reading %s", path)
	}
	return fmt.Sprintf("%x.%x.%x.%x", info.Size(), info.ModTime().UnixNano(), uint32(info.Mode()), changed), nil
}

// FileStamp is a file observation for recovering lost watch events. A fresh
// timestamp can still collide with another write in the same filesystem tick.
type FileStamp struct {
	info    os.FileInfo
	changed int64
	digest  *[sha256.Size]byte
}

// ReadFileStamp reads metadata only for settled files. For an observation
// inside the change clock's resolution window it also retains a digest.
func ReadFileStamp(path string) (FileStamp, error) {
	started := time.Now()
	info, changed, err := statFileChangeTime(path)
	if err != nil {
		return FileStamp{}, err
	}
	if !info.Mode().IsRegular() {
		return FileStamp{}, fmt.Errorf("not a regular file: %s", path)
	}
	stamp := FileStamp{info: info, changed: changed}
	clock := changed
	if clock == 0 {
		clock = info.ModTime().UnixNano()
	}
	if started.Sub(time.Unix(0, clock)) < 2*time.Second {
		sum, err := stampDigest(path, info)
		if err != nil {
			return FileStamp{}, err
		}
		stamp.digest = &sum
	}
	return stamp, nil
}

// MatchesFile compares a known observation with disk. It is the original
// observation's age that matters, even when the gap ends much later.
func (s FileStamp) MatchesFile(path string) (bool, error) {
	info, changed, err := statFileChangeTime(path)
	if err != nil || changed != s.changed || !SameFileStamp(s.info, info) {
		return false, err
	}
	if s.digest == nil {
		return true, nil
	}
	sum, err := stampDigest(path, info)
	return err == nil && sum == *s.digest, err
}

func stampDigest(path string, expected os.FileInfo) ([sha256.Size]byte, error) {
	var sum [sha256.Size]byte
	f, err := OpenReadSharedDelete(path)
	if err != nil {
		return sum, err
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil {
		return sum, err
	} else if !SameFileStamp(expected, info) {
		return sum, fmt.Errorf("file changed while reading %s", path)
	}
	h := sha256.New()
	if _, err := io.CopyN(h, f, expected.Size()); err != nil {
		return sum, err
	}
	h.Sum(sum[:0])
	return sum, nil
}
