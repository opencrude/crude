package fileio

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// Darwin O_SEARCH (O_EXEC | O_DIRECTORY) allows resolving descendants but
// does not require permission to list their parent. It is not in the pinned
// x/sys headers. The Go toolchain's minimum macOS version (13) supports it.
const directoryIdentityAccess = 0x40000000 | unix.O_DIRECTORY

func (h nativeDirectoryIdentityHandle) identity(withBirth bool) (string, error) {
	var stat unix.Stat_t
	if err := unix.Fstat(int(h), &stat); err != nil {
		return "", fmt.Errorf("read native directory identity: %w", err)
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFDIR || stat.Ino == 0 {
		return "", fmt.Errorf("native handle is not a real directory with an inode identity")
	}
	object := fmt.Sprintf("darwin:v1:%x:%x", uint32(stat.Dev), stat.Ino)
	if !withBirth {
		return object, nil
	}
	if (stat.Btim.Sec == 0 && stat.Btim.Nsec == 0) || stat.Btim.Nsec < 0 || stat.Btim.Nsec >= 1e9 {
		return "", fmt.Errorf("directory identity unavailable: filesystem must provide trustworthy birth time; use a supported local filesystem")
	}
	return fmt.Sprintf("%s:%x:%x", object, stat.Btim.Sec, stat.Btim.Nsec), nil
}
