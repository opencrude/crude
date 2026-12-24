package fileio

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

// SameFileStamp compares the identity, mode, size and time of two observations.
// It does not prove equal contents when a writer can preserve metadata.
func SameFileStamp(a, b os.FileInfo) bool {
	return a != nil && b != nil && os.SameFile(a, b) && a.Size() == b.Size() &&
		a.Mode() == b.Mode() && a.ModTime().Equal(b.ModTime())
}

// FileChangeVersion returns a token for a paged reader. It includes the
// filesystem change clock, which a rewrite can leave out of the mtime. A
// rewrite inside the same tick of that clock can still keep every time
// equal, so a file that changed in the last two seconds also gets a digest
// of its contents, when it is at most changeDigestLimit bytes. Never hash a
// multi-gigabyte file on every page request. Compare tokens with
// FileVersionMatches, not as strings.
func FileChangeVersion(path string, expected os.FileInfo) (string, error) {
	started := time.Now()
	info, changed, err := statFileChangeTime(path)
	if err != nil {
		return "", err
	}
	if !SameFileStamp(expected, info) {
		return "", fmt.Errorf("file changed while reading %s", path)
	}
	version := fileMetaVersion(info, changed)
	if !recentChange(started, info, changed) || info.Size() > changeDigestLimit {
		return version, nil
	}
	sum, err := stampDigest(path, info)
	if err != nil {
		return "", err
	}
	return version + digestSeparator + hex.EncodeToString(sum[:]), nil
}

// FileVersionMatches reports whether the file on disk still has the
// version that FileChangeVersion returned. A version with a digest also
// compares the contents.
func FileVersionMatches(path string, expected os.FileInfo, version string) bool {
	info, changed, err := statFileChangeTime(path)
	if err != nil || !SameFileStamp(expected, info) {
		return false
	}
	meta, digest, hashed := strings.Cut(version, digestSeparator)
	if meta != fileMetaVersion(info, changed) {
		return false
	}
	if !hashed {
		return true
	}
	sum, err := stampDigest(path, info)
	return err == nil && digest == hex.EncodeToString(sum[:])
}

// SameChangeVersion reports whether two FileChangeVersion tokens name the
// same file revision, as when a view restores a saved position. A token made
// within two seconds of a write carries a digest, and a later token for the
// same file does not. The metadata must match, and the digests must match
// when both tokens have one.
func SameChangeVersion(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	metaA, digestA, hashedA := strings.Cut(a, digestSeparator)
	metaB, digestB, hashedB := strings.Cut(b, digestSeparator)
	return metaA == metaB && (!hashedA || !hashedB || digestA == digestB)
}

// ChangeVersionIdentity is the part of a FileChangeVersion token that every
// token for the same file revision shares, with any digest removed. Use it
// to key data that belongs to one revision, such as a document's notes.
func ChangeVersionIdentity(version string) string {
	meta, _, _ := strings.Cut(version, digestSeparator)
	return meta
}

const (
	changeDigestLimit = 16 << 20
	digestSeparator   = "+"
)

func fileMetaVersion(info os.FileInfo, changed int64) string {
	return fmt.Sprintf("%x.%x.%x.%x", info.Size(), info.ModTime().UnixNano(), uint32(info.Mode()), changed)
}

// recentChange reports whether a file changed within the resolution
// window of the change clock, as seen at started.
func recentChange(started time.Time, info os.FileInfo, changed int64) bool {
	clock := changed
	if clock == 0 {
		clock = info.ModTime().UnixNano()
	}
	return started.Sub(time.Unix(0, clock)) < 2*time.Second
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
	if recentChange(started, info, changed) {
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
