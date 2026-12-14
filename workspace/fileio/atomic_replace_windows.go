//go:build windows

package fileio

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"crude/internal/elevation"
	"crude/internal/retry"
	"crude/types/usertext"

	"golang.org/x/sys/windows"
)

// Only retry a direct sharing refusal from the filesystem. In particular,
// never replay a failed precondition, even if it wraps the same errno. A
// scanner can keep a file open for more than half a second. Allow 950 ms
// of total backoff, with no delay at all on an uncontended publication.
func retrySharing(attempt func() error) error {
	const maxAttempts = 13
	for n := 1; ; n++ {
		err := attempt()
		if err != windows.ERROR_SHARING_VIOLATION {
			return err
		}
		if n == maxAttempts {
			return fmt.Errorf("%w: %w", usertext.InputError("Windows still has the file open. Close it in other programs and try again."), err)
		}
		if err := retry.Wait(context.Background(), retry.Exponential(n, 10*time.Millisecond, 100*time.Millisecond)); err != nil {
			return err
		}
	}
}

func replaceFile(from, to string, recheck func() error) error {
	sourcePath, err := windowsFullPath(from)
	if err != nil {
		return err
	}
	targetPath, err := windowsFullPath(to)
	if err != nil {
		return err
	}
	source, err := windows.UTF16PtrFromString(sourcePath)
	if err != nil {
		return err
	}
	target, err := windows.UTF16PtrFromString(targetPath)
	if err != nil {
		return err
	}

	// Capture identities before the first attempt. Only an unchanged pair can
	// be considered for the handle-based replacement after a failed move.
	checked := recheck != nil
	targetInfo, targetErr := captureRenameIdentity(targetPath, checked)
	defer targetInfo.release()
	flags := uint32(windows.MOVEFILE_REPLACE_EXISTING | windows.MOVEFILE_WRITE_THROUGH)
	if checked && targetErr != nil {
		if !errors.Is(targetErr, windows.ERROR_FILE_NOT_FOUND) {
			return targetErr
		}
		// There is no file to guard. Publish only if the name remains free.
		flags = windows.MOVEFILE_WRITE_THROUGH
	}
	var sourceInfo renameIdentity
	var sourceErr error
	if targetErr == nil || checked {
		sourceInfo, sourceErr = captureRenameIdentity(sourcePath, checked)
		defer sourceInfo.release()
		if checked && sourceErr != nil {
			return sourceErr
		}
	}
	publish := func() error {
		if err := checkAtomicPrecondition(recheck); err != nil {
			return err
		}
		if checked {
			if err := sameRenameFile(sourcePath, sourceInfo.guard, sourceInfo); err != nil {
				return err
			}
			if targetInfo.guard != nil {
				if err := sameRenameFile(targetPath, targetInfo.guard, targetInfo); err != nil {
					return err
				}
			}
		}
		err := windows.MoveFileEx(source, target, flags)
		if err == nil || !errors.Is(err, windows.ERROR_ACCESS_DENIED) || sourceErr != nil || targetErr != nil {
			return err
		}
		sharedErr := replaceSharedFile(sourcePath, targetPath, sourceInfo, targetInfo, recheck)
		if sharedErr == nil || sharedErr == windows.ERROR_SHARING_VIOLATION {
			return sharedErr
		}
		return fmt.Errorf("%w; shared replacement: %w", err, sharedErr)
	}
	if !checked {
		return publish()
	}
	// Keep the original write guards across waits. Never recapture a later
	// version as the target of an already reviewed edit.
	return retrySharing(publish)
}

func removeAtomicStage(path string, stage os.FileInfo) error {
	full, err := windowsFullPath(path)
	if err != nil {
		return err
	}
	return retrySharing(func() error {
		file, err := openRenameFile(full, windows.DELETE|windows.FILE_READ_ATTRIBUTES, 0)
		if err != nil {
			return err
		}
		defer file.Close()
		current, err := file.Stat()
		if err != nil {
			return err
		}
		if !os.SameFile(stage, current) {
			return errors.New("temporary file was replaced")
		}
		// Delete by handle so a name reused during a wait cannot be removed.
		remove := byte(1)
		return windows.SetFileInformationByHandle(windows.Handle(file.Fd()), windows.FileDispositionInfo, &remove, 1)
	})
}

// replaceSharedFile uses POSIX replacement only after MoveFileEx has refused
// an unchanged existing pair. It does not bypass a reader that denies delete
// sharing, a read-only target, different access metadata, or filesystem errors.
// The stage is opened write-through so the rename's file metadata is not left
// to the lazy writer. As with MoveFileEx, the filesystem and storage device
// determine the strength of the namespace's crash-durability guarantee.
func replaceSharedFile(from, to string, sourceInfo, targetInfo renameIdentity, recheck func() error) error {
	fromParent, err := os.Stat(filepath.Dir(from))
	if err != nil {
		return err
	}
	toParent, err := os.Stat(filepath.Dir(to))
	if err != nil || !os.SameFile(fromParent, toParent) {
		return errors.New("the staged file and target do not share a directory")
	}

	if err := checkAtomicPrecondition(recheck); err != nil {
		return err
	}

	source, err := openRenameFile(from, windows.DELETE|windows.SYNCHRONIZE|windows.READ_CONTROL|windows.GENERIC_READ, windows.FILE_FLAG_WRITE_THROUGH)
	if err != nil {
		return err
	}
	defer func() { _ = source.Close() }()
	target, err := openRenameFile(to, windows.READ_CONTROL|windows.GENERIC_READ, 0)
	if err != nil {
		return err
	}
	defer func() { _ = target.Close() }()
	if err := sameRenameFile(from, source, sourceInfo); err != nil {
		return err
	}
	if err := sameRenameFile(to, target, targetInfo); err != nil {
		return err
	}
	if err := verifyRenameContent(source, sourceInfo); err != nil {
		return err
	}
	if err := verifyRenameContent(target, targetInfo); err != nil {
		return err
	}
	if err := sameRenameMetadata(source, target); err != nil {
		return err
	}
	// Metadata queries take time. Recheck both names before the handle-scoped
	// rename, so a failed first attempt cannot publish a substituted stage or
	// replace a different target.
	if err := sameRenameFile(from, source, sourceInfo); err != nil {
		return err
	}
	if err := sameRenameFile(to, target, targetInfo); err != nil {
		return err
	}

	name, err := windows.UTF16FromString(to)
	if err != nil {
		return err
	}
	type renameInfo struct {
		flags          uint32
		root           windows.Handle
		fileNameLength uint32
		fileName       [1]uint16
	}
	var layout renameInfo
	offset := int(unsafe.Offsetof(layout.fileName))
	buffer := make([]byte, offset+2*len(name))
	info := (*renameInfo)(unsafe.Pointer(&buffer[0]))
	info.flags = windows.FILE_RENAME_REPLACE_IF_EXISTS | windows.FILE_RENAME_POSIX_SEMANTICS
	info.fileNameLength = uint32(2 * (len(name) - 1))
	copy(unsafe.Slice(&info.fileName[0], len(name)), name)
	return windows.SetFileInformationByHandle(windows.Handle(source.Fd()), windows.FileRenameInfoEx, &buffer[0], uint32(len(buffer)))
}

func openRenameFile(path string, access, flags uint32) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateFile(name, access, windows.FILE_SHARE_READ|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, flags|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(handle), path), nil
}

type renameIdentity struct {
	stat       os.FileInfo
	changeTime int64
	digest     [sha256.Size]byte
	guard      *os.File
}

func (id renameIdentity) release() {
	if id.guard != nil {
		_ = id.guard.Close()
	}
}

// File.Stat captures the Windows file ID from the handle. os.Lstat alone
// defers loading that ID until SameFile, which could observe a later path.
// Timestamps can coincide on fast consecutive writes. Capture the bytes from
// the same read handle, with write sharing denied until the read finishes.
func captureRenameIdentity(path string, pin bool) (renameIdentity, error) {
	file, err := openRenameFile(path, windows.GENERIC_READ, 0)
	if err != nil {
		return renameIdentity{}, err
	}
	var guard *os.File
	defer func() {
		if guard == nil {
			_ = file.Close()
		}
	}()
	stat, err := file.Stat()
	if err != nil {
		return renameIdentity{}, err
	}
	changeTime, err := fileChangeTime(file)
	if err != nil {
		return renameIdentity{}, err
	}
	if !stat.Mode().IsRegular() {
		return renameIdentity{}, fmt.Errorf("%s is not a regular file", path)
	}
	if pin {
		// A checked write must not admit a writer between the caller's
		// observation and either rename attempt. Retaining this read handle
		// proves the bytes stayed unchanged without an additional file scan.
		guard = file
		return renameIdentity{stat: stat, changeTime: changeTime, guard: guard}, nil
	}
	digest, err := renameDigest(file)
	if err != nil {
		return renameIdentity{}, err
	}
	return renameIdentity{stat: stat, changeTime: changeTime, digest: digest}, nil
}

// The fallback holds write-denying handles from comparison through rename.
// Compare content once; the final path/metadata checks need no second read.
func verifyRenameContent(file *os.File, expected renameIdentity) error {
	if expected.guard != nil {
		return nil
	} // original write-denying handle is still open
	sum, err := renameDigest(file)
	if err != nil {
		return err
	}
	if sum != expected.digest {
		return fmt.Errorf("%s changed before replacement", file.Name())
	}
	return nil
}

func renameDigest(file *os.File) ([sha256.Size]byte, error) {
	var sum [sha256.Size]byte
	h := sha256.New()
	if _, err := io.Copy(h, file); err != nil {
		return sum, err
	}
	h.Sum(sum[:0])
	return sum, nil
}

func fileChangeTime(file *os.File) (int64, error) {
	// FILE_BASIC_INFO contains four LARGE_INTEGER timestamps and attributes.
	var basic struct {
		creation, access, write, change int64
		attributes                      uint32
	}
	err := windows.GetFileInformationByHandleEx(windows.Handle(file.Fd()), windows.FileBasicInfo,
		(*byte)(unsafe.Pointer(&basic)), uint32(unsafe.Sizeof(basic)))
	return basic.change, err
}

func sameRenameFile(path string, file *os.File, expected renameIdentity) error {
	opened, err := file.Stat()
	if err != nil {
		return err
	}
	changeTime, err := fileChangeTime(file)
	if err != nil {
		return err
	}
	current, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !opened.Mode().IsRegular() || !current.Mode().IsRegular() ||
		!os.SameFile(expected.stat, opened) || !os.SameFile(opened, current) ||
		opened.Mode() != expected.stat.Mode() || opened.Size() != expected.stat.Size() ||
		!opened.ModTime().Equal(expected.stat.ModTime()) || changeTime != expected.changeTime {
		return fmt.Errorf("%s changed before replacement", path)
	}
	return nil
}

func sameRenameMetadata(source, target *os.File) error {
	var src, dst windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(source.Fd()), &src); err != nil {
		return err
	}
	if err := windows.GetFileInformationByHandle(windows.Handle(target.Fd()), &dst); err != nil {
		return err
	}
	if src.FileAttributes != dst.FileAttributes || dst.FileAttributes&windows.FILE_ATTRIBUTE_READONLY != 0 {
		return errors.New("file attributes differ or the target is read-only")
	}
	const security = windows.OWNER_SECURITY_INFORMATION | windows.GROUP_SECURITY_INFORMATION |
		windows.DACL_SECURITY_INFORMATION | windows.LABEL_SECURITY_INFORMATION |
		windows.ATTRIBUTE_SECURITY_INFORMATION | windows.SCOPE_SECURITY_INFORMATION
	srcSecurity, err := windows.GetSecurityInfo(windows.Handle(source.Fd()), windows.SE_FILE_OBJECT, security)
	if err != nil {
		return err
	}
	dstSecurity, err := windows.GetSecurityInfo(windows.Handle(target.Fd()), windows.SE_FILE_OBJECT, security)
	if err != nil {
		return err
	}
	if srcSecurity == nil || dstSecurity == nil || !sameAccess(srcSecurity, dstSecurity) {
		return errors.New("file access metadata differs")
	}
	return nil
}

// sameAccess reports whether the replacement keeps who can open the file. The
// staged file takes the target's place with its own security, so every
// account, group, label and protection flag must match. One difference is
// allowed: this account and the local Administrators group stand for the same
// person. A file that Crude or another program created with administrator
// rights has the group where a standard process puts the account, as owner
// and in entries inherited from CREATOR OWNER. Without this, a normal window
// could not save a file that an administrator window created.
func sameAccess(a, b *windows.SECURITY_DESCRIPTOR) bool {
	aOwner, _, errA := a.Owner()
	bOwner, _, errB := b.Owner()
	if errA != nil || errB != nil || !elevation.SameAccount(aOwner, bOwner) {
		return false
	}
	aGroup, _, errA := a.Group()
	bGroup, _, errB := b.Group()
	if errA != nil || errB != nil || (aGroup == nil) != (bGroup == nil) || aGroup != nil && !windows.EqualSid(aGroup, bGroup) {
		return false
	}
	aControl, _, errA := a.Control()
	bControl, _, errB := b.Control()
	const protection = windows.SE_DACL_PRESENT | windows.SE_DACL_PROTECTED | windows.SE_SACL_PRESENT | windows.SE_SACL_PROTECTED
	if errA != nil || errB != nil || aControl&protection != bControl&protection {
		return false
	}
	// The SACL here holds only the label, attribute and scope entries; they
	// name no account, so they must match exactly.
	aSACL, errA := presentACL(a.SACL())
	bSACL, errB := presentACL(b.SACL())
	if errA != nil || errB != nil || !sameACL(aSACL, bSACL, nil, nil) {
		return false
	}
	aDACL, errA := presentACL(a.DACL())
	bDACL, errB := presentACL(b.DACL())
	return errA == nil && errB == nil && sameACL(aDACL, bDACL, aOwner, bOwner)
}

// presentACL reads an absent list as nil. The control bits compared above
// already say whether each list is present.
func presentACL(acl *windows.ACL, _ bool, err error) (*windows.ACL, error) {
	if errors.Is(err, windows.ERROR_OBJECT_NOT_FOUND) {
		return nil, nil
	}
	return acl, err
}

// sameACL compares entries in order. Only an inherited allow that follows
// the changed creator can differ. An explicit grant or denial to the group
// is not a grant or denial to one account.
func sameACL(a, b *windows.ACL, ownerA, ownerB *windows.SID) bool {
	if a == nil || b == nil {
		return a == b
	}
	if a.AceCount != b.AceCount {
		return false
	}
	for i := range uint32(a.AceCount) {
		var aceA, aceB *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(a, i, &aceA) != nil || windows.GetAce(b, i, &aceB) != nil {
			return false
		}
		if aceA.Header.AceType != aceB.Header.AceType || aceA.Header.AceFlags != aceB.Header.AceFlags {
			return false
		}
		if ownerA != nil && ownerB != nil && !windows.EqualSid(ownerA, ownerB) &&
			aceA.Header.AceType == windows.ACCESS_ALLOWED_ACE_TYPE && aceA.Header.AceFlags&windows.INHERITED_ACE != 0 && aceA.Mask == aceB.Mask {
			sidA := (*windows.SID)(unsafe.Pointer(&aceA.SidStart))
			sidB := (*windows.SID)(unsafe.Pointer(&aceB.SidStart))
			if windows.EqualSid(sidA, ownerA) && windows.EqualSid(sidB, ownerB) {
				continue
			}
		}
		size := uintptr(aceA.Header.AceSize)
		if size != uintptr(aceB.Header.AceSize) {
			return false
		}
		if !bytes.Equal(unsafe.Slice((*byte)(unsafe.Pointer(aceA)), size), unsafe.Slice((*byte)(unsafe.Pointer(aceB)), size)) {
			return false
		}
	}
	return true
}

func windowsFullPath(path string) (string, error) {
	full, err := windows.FullPath(path)
	if err != nil {
		return "", err
	}
	if len(full) < 248 || strings.HasPrefix(full, `\\?\`) || strings.HasPrefix(full, `\\.\`) {
		return full, nil
	}
	if strings.HasPrefix(full, `\\`) {
		return `\\?\UNC\` + full[2:], nil
	}
	return `\\?\` + full, nil
}

// Windows does not expose a portable directory fsync equivalent.
func syncParentDirectory(string) error { return nil }
