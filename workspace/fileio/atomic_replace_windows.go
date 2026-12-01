//go:build windows

package fileio

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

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
	sourceInfo, sourceErr := captureRenameIdentity(sourcePath)
	targetInfo, targetErr := captureRenameIdentity(targetPath)
	err = windows.MoveFileEx(source, target, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
	if err == nil || !errors.Is(err, windows.ERROR_ACCESS_DENIED) || sourceErr != nil || targetErr != nil {
		return err
	}
	if !sourceInfo.stat.Mode().IsRegular() || !targetInfo.stat.Mode().IsRegular() {
		return err
	}
	if sharedErr := replaceSharedFile(sourcePath, targetPath, sourceInfo, targetInfo, recheck); sharedErr != nil {
		return fmt.Errorf("%w; shared replacement: %w", err, sharedErr)
	}
	return nil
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

	source, err := openRenameFile(from, windows.DELETE|windows.SYNCHRONIZE|windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES, windows.FILE_FLAG_WRITE_THROUGH)
	if err != nil {
		return err
	}
	defer func() { _ = source.Close() }()
	target, err := openRenameFile(to, windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES, 0)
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
	if err := sameRenameMetadata(source, target); err != nil {
		return err
	}
	if recheck != nil {
		if err := recheck(); err != nil {
			return fmt.Errorf("precondition: %w", err)
		}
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
	handle, err := windows.CreateFile(name, access, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, flags|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(handle), path), nil
}

type renameIdentity struct {
	stat       os.FileInfo
	changeTime int64
}

// File.Stat captures the Windows file ID from the handle. os.Lstat alone
// defers loading that ID until SameFile, which could observe a later path.
// ChangeTime also detects in-place edits that restore size and modification time.
func captureRenameIdentity(path string) (renameIdentity, error) {
	file, err := openRenameFile(path, windows.FILE_READ_ATTRIBUTES, 0)
	if err != nil {
		return renameIdentity{}, err
	}
	defer func() { _ = file.Close() }()
	stat, err := file.Stat()
	if err != nil {
		return renameIdentity{}, err
	}
	changeTime, err := renameChangeTime(file)
	if err != nil {
		return renameIdentity{}, err
	}
	return renameIdentity{stat: stat, changeTime: changeTime}, nil
}

func renameChangeTime(file *os.File) (int64, error) {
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
	changeTime, err := renameChangeTime(file)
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
	if srcSecurity == nil || dstSecurity == nil || srcSecurity.String() != dstSecurity.String() {
		return errors.New("file access metadata differs")
	}
	return nil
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
