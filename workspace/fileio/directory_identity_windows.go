package fileio

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

type nativeDirectoryIdentityHandle struct {
	handle windows.Handle
	root   bool
}

// Opening a retained directory as the base for a relative native open does
// not require FILE_TRAVERSE on the handle. Request only metadata access:
// FILE_TRAVERSE participates in read sharing and can reject readable metadata.
const directoryIdentityAccess = windows.FILE_READ_ATTRIBUTES

const directoryIdentityFlags = windows.FILE_FLAG_BACKUP_SEMANTICS | windows.FILE_FLAG_OPEN_REPARSE_POINT

func openDirectoryMetadata(path string) (*os.File, error) {
	return openSharedDelete(path, directoryIdentityAccess, directoryIdentityFlags)
}

func openDirectoryIdentityRoot(root string) (directoryIdentityHandle, error) {
	handle, err := openSharedDeleteHandle(root, directoryIdentityAccess, directoryIdentityFlags)
	return nativeDirectoryIdentityHandle{handle: handle, root: true}, err
}

func (h nativeDirectoryIdentityHandle) openChild(name string) (directoryIdentityHandle, error) {
	objectName, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return nil, err
	}
	attributes := windows.OBJECT_ATTRIBUTES{
		RootDirectory: h.handle,
		ObjectName:    objectName,
		Attributes:    windows.OBJ_CASE_INSENSITIVE | windows.OBJ_DONT_REPARSE,
	}
	attributes.Length = uint32(unsafe.Sizeof(attributes))
	var handle windows.Handle
	var status windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(&handle, directoryIdentityAccess, &attributes, &status,
		nil, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		windows.FILE_OPEN, windows.FILE_DIRECTORY_FILE|windows.FILE_OPEN_REPARSE_POINT|windows.FILE_OPEN_FOR_BACKUP_INTENT, 0, 0)
	if err != nil {
		return nil, fmt.Errorf("open no-reparse directory relative to retained parent: %w", err)
	}
	return nativeDirectoryIdentityHandle{handle: handle}, nil
}

func (h nativeDirectoryIdentityHandle) close() error {
	return windows.CloseHandle(h.handle)
}

// Matches FILE_ID_INFO, including its 64-bit volume ID and full 128-bit file ID.
type directoryFileIDInfo struct {
	VolumeSerialNumber uint64
	FileID             [16]byte
}

func (h nativeDirectoryIdentityHandle) identity(withBirth bool) (string, error) {
	var basic windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h.handle, &basic); err != nil {
		return "", fmt.Errorf("read directory attributes/creation time: %w", err)
	}
	if basic.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || basic.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		return "", fmt.Errorf("directory identity rejects reparse points and non-directory handles")
	}
	var id directoryFileIDInfo
	err := windows.GetFileInformationByHandleEx(h.handle, windows.FileIdInfo, (*byte)(unsafe.Pointer(&id)), uint32(unsafe.Sizeof(id)))
	var fs string
	if err != nil {
		if !errors.Is(err, windows.ERROR_INVALID_PARAMETER) && !errors.Is(err, windows.ERROR_NOT_SUPPORTED) && !errors.Is(err, windows.ERROR_INVALID_FUNCTION) {
			return "", fmt.Errorf("read native volume/file ID: %w", err)
		}
		// An unsupported query alone does not establish that the shorter ID
		// is unique. In particular, ReFS requires the full 128 bits.
		var name [64]uint16
		if err := windows.GetVolumeInformationByHandle(h.handle, nil, 0, nil, nil, nil, &name[0], uint32(len(name))); err != nil {
			return "", fmt.Errorf("identify directory filesystem: %w", err)
		}
		fs = windows.UTF16ToString(name[:])
		if fs == "" {
			return "", fmt.Errorf("directory identity unavailable: unknown filesystem")
		}
	}
	return windowsDirectoryIdentity(&basic, id, fs, h.root, withBirth)
}

// fs names the filesystem only when the extended ID query is unsupported.
func windowsDirectoryIdentity(basic *windows.ByHandleFileInformation, id directoryFileIDInfo, fs string, root, withBirth bool) (string, error) {
	var object string
	switch strings.ToUpper(fs) {
	case "":
		var invalid [16]byte
		for i := range invalid {
			invalid[i] = 0xff
		}
		if id.VolumeSerialNumber == 0 || id.FileID == [16]byte{} || id.FileID == invalid {
			return "", fmt.Errorf("directory identity unavailable: invalid volume/file ID")
		}
		object = fmt.Sprintf("windows:v1:%x:%x", id.VolumeSerialNumber, id.FileID)
	case "FAT", "FAT32", "EXFAT":
		index := uint64(basic.FileIndexHigh)<<32 | uint64(basic.FileIndexLow)
		// The volume root has no directory entry. Never accept a missing
		// index for a child or a missing serial even for the root.
		if basic.VolumeSerialNumber == 0 || index == ^uint64(0) || index == 0 && !root {
			return "", fmt.Errorf("directory identity unavailable: invalid FAT volume/file ID")
		}
		object = fmt.Sprintf("windows:byhandle:v1:%x:%x", basic.VolumeSerialNumber, index)
	default:
		return "", fmt.Errorf("directory identity unavailable: no extended file ID on %q", fs)
	}
	if !withBirth {
		return object, nil
	}
	creation := filetimeTicks(basic.CreationTime)
	if creation == 0 || creation == ^uint64(0) {
		return "", fmt.Errorf("directory identity unavailable: invalid creation time")
	}
	if fs != "" {
		if err := settleFATCreation(creation); err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("%s:%x", object, creation), nil
}

func filetimeTicks(ft windows.Filetime) uint64 {
	return uint64(ft.HighDateTime)<<32 | uint64(ft.LowDateTime)
}

// FAT and exFAT can recycle both the entry slot and the first cluster in
// the same 10 ms creation tick. Keep the directory pinned until that tick
// has passed, before the independent second walk. Use the coarse Windows
// system clock used to stamp new entries, not a higher-resolution estimate.
// Established directories never wait. A clock ahead of ours or stuck must
// not turn this metadata check into an unbounded wait.
func settleFATCreation(creation uint64) error {
	const tick = 10 * time.Millisecond
	const units = uint64(tick / (100 * time.Nanosecond))
	const maxWaits = 3
	for attempt := range maxWaits + 1 {
		var now windows.Filetime
		windows.GetSystemTimeAsFileTime(&now)
		current := filetimeTicks(now)
		if current < creation {
			break
		}
		if current-creation >= units {
			return nil
		}
		if attempt < maxWaits {
			time.Sleep(tick)
		}
	}
	return fmt.Errorf("directory identity unavailable: FAT creation time has not settled")
}
