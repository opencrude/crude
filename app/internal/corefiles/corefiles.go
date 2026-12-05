// Package corefiles owns private core paths and content-addressed runtime images.
package corefiles

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"crude/internal/buildinfo"
)

const imagePrefix = "crude-core-"

// ImageDir holds the content-addressed executables detached cores run from.
func ImageDir(home string) string { return filepath.Join(home, buildinfo.DataDir(), "bin") }

// StageRunningImage stages the exact executable currently running this process.
func StageRunningImage(home string) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return StageImage(home, exe, buildinfo.ExecutableDigest())
}

// StageImage returns a private image with the exact expected digest. A core
// outlives the shell that started it; running it from the shell's own image
// would pin that file, so `go run` could not delete its temporary build and a
// rebuild could not replace crude.exe on Windows. Other images are retained:
// Unix permits unlinking a running executable, and staging cannot prove that
// an image is unused by a core, a helper, or a concurrent starter.
func StageImage(home, exe, digest string) (string, error) {
	if !ValidDigest(digest) {
		return "", fmt.Errorf("cannot identify the executable %s", exe)
	}
	dir := ImageDir(home)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if err := SecurePath(dir, true); err != nil {
		return "", err
	}
	target := ImagePath(home, digest[:16], filepath.Ext(exe))
	if err := VerifyImage(target, digest); err == nil {
		// Record use without changing the immutable image's modification
		// generation, which concurrent digest verification validates.
		if info, err := os.Stat(target); err == nil {
			_ = os.Chtimes(target, time.Now(), info.ModTime())
		}
		return target, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	source, err := os.Open(exe)
	if err != nil {
		return "", err
	}
	defer func() { _ = source.Close() }()
	if err := publishImage(source, dir, target, digest); err != nil {
		return "", err
	}
	return target, nil
}

// CheckImageSize checks an existing publication without following symlinks or
// repairing it in place. A build-named image is immutable once published.
func CheckImageSize(target string, size int64) error {
	staged, err := os.Lstat(target)
	if err != nil {
		return err
	}
	if !executableFile(staged) || staged.Size() != size {
		return fmt.Errorf("invalid staged core executable %s: expected a regular executable of %d bytes", target, size)
	}
	return nil
}

func executableFile(info os.FileInfo) bool {
	return info.Mode().IsRegular() && (runtime.GOOS == "windows" || info.Mode().Perm()&0o100 != 0)
}

// publishImage closes its complete candidate before atomically publishing it
// without replacement. Renaming over an existing image is not safe: a concurrent
// fork may still hold a candidate's writable descriptor until exec, even after
// this process closes it. Replacing the ready winner with that inode can then
// make another start fail with ETXTBSY. A hard link elects one immutable winner
// across processes (including Windows) and never changes the inode being run.
func publishImage(source *os.File, dir, target, digest string) error {
	info, err := source.Stat()
	if err != nil {
		return err
	}
	temp, err := os.CreateTemp(dir, ".staging-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(temp.Name()) }()
	n, copyErr := io.Copy(temp, source)
	if copyErr == nil && n != info.Size() {
		copyErr = fmt.Errorf("core executable changed size while staging: copied %d bytes, expected %d", n, info.Size())
	}
	modeErr := temp.Chmod(0o700)
	syncErr := temp.Sync()
	closeErr := temp.Close()
	if err := errors.Join(copyErr, modeErr, syncErr, closeErr); err != nil {
		return err
	}
	if err := SecurePath(temp.Name(), false); err != nil {
		return err
	}
	// Verify the closed candidate before linking it. A replaced or modified
	// source must not poison the name for the reviewed image, even briefly.
	if err := VerifyImage(temp.Name(), digest); err != nil {
		return err
	}
	if err := os.Link(temp.Name(), target); err != nil {
		if errors.Is(err, os.ErrExist) {
			return VerifyImage(target, digest)
		}
		return err
	}
	return nil
}

// Digest hashes the bytes from the file’s current position to EOF.
func Digest(source *os.File) (string, error) {
	h := sha256.New()
	if _, err := io.Copy(h, source); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

// VerifyImage checks the complete digest and the stable file identity.
func VerifyImage(path, digest string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !executableFile(info) {
		return fmt.Errorf("invalid staged core executable %s: expected a regular executable", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return fmt.Errorf("core image changed while opening %s", path)
	}
	actual, err := Digest(f)
	if err != nil {
		return err
	}
	if actual != digest {
		return fmt.Errorf("core executable digest mismatch: %s", path)
	}
	after, err := os.Lstat(path)
	if err != nil || !os.SameFile(info, after) || info.Size() != after.Size() ||
		!info.ModTime().Equal(after.ModTime()) || !executableFile(after) {
		return fmt.Errorf("core image changed while verifying %s", path)
	}
	return nil
}

// ImagePath returns the retained image path for a verified build ID and suffix.
func ImagePath(home, buildID, suffix string) string {
	return filepath.Join(ImageDir(home), imagePrefix+buildID+suffix)
}

// OwnsImage checks the namespace, not identity or bytes. The caller must
// verify the image before launching it.
func OwnsImage(home, path string) bool {
	return filepath.Dir(path) == ImageDir(home) && strings.HasPrefix(filepath.Base(path), imagePrefix)
}

// ValidDigest accepts an exact SHA-256 token, also used in owner generations.
func ValidDigest(s string) bool {
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == 32
}
