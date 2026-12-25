//go:build windows

package harness

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

// linkFolder makes a junction. A symbolic link needs a right that a person
// on Windows does not have by default; a junction needs none.
func linkFolder(source, target string) error {
	source, err := filepath.Abs(source)
	if err != nil {
		return err
	}
	if err := os.Mkdir(target, 0o700); err != nil {
		return err
	}
	if err := writeJunction(source, target); err != nil {
		return errors.Join(err, os.Remove(target))
	}
	return nil
}

func writeJunction(source, target string) error {
	name, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	folder, err := windows.CreateFile(name, windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return &os.PathError{Op: "open", Path: target, Err: err}
	}
	defer func() { _ = windows.CloseHandle(folder) }()
	// The data is a REPARSE_DATA_BUFFER for a mount point: the tag, the length
	// of what follows the first 8 bytes, and two names that each end with a
	// zero. The offsets and lengths of the names are in bytes.
	substitute, display := utf16.Encode([]rune(`\??\`+source)), utf16.Encode([]rune(source))
	names := slices.Concat(substitute, []uint16{0}, display, []uint16{0})
	data := binary.LittleEndian.AppendUint32(nil, windows.IO_REPARSE_TAG_MOUNT_POINT)
	for _, field := range []int{8 + 2*len(names), 0, 0, 2 * len(substitute), 2*len(substitute) + 2, 2 * len(display)} {
		data = binary.LittleEndian.AppendUint16(data, uint16(field))
	}
	for _, unit := range names {
		data = binary.LittleEndian.AppendUint16(data, unit)
	}
	var written uint32
	if err := windows.DeviceIoControl(folder, windows.FSCTL_SET_REPARSE_POINT, &data[0], uint32(len(data)), nil, 0, &written, nil); err != nil {
		return &os.PathError{Op: "link", Path: target, Err: err}
	}
	return nil
}

// linkFile makes a second name for the file. Files on another drive have no
// second name there, so the agent gets a copy of them.
func linkFile(source, target string) error {
	if err := os.Link(source, target); err == nil {
		return nil
	}
	data, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	return writeFileAtomic(target, data, 0o600)
}
