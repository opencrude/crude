//go:build !windows

package app

import (
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"syscall"

	"crude/internal/buildinfo"
)

// PrepareProcess keeps the caller's effective identity. sudo -E can leave
// HOME pointing at a different user's writable profile. Never load that
// user's configuration as root or leave root-owned files in their profile.
func PrepareProcess(_ []string) (int, bool) {
	if os.Geteuid() != 0 {
		return 0, false
	}
	if rootOwnedHome(os.Getenv("HOME")) && (os.Getenv(buildinfo.HomeEnv) == "" || rootOwnedHome(os.Getenv(buildinfo.HomeEnv))) {
		return 0, false
	}
	root, err := user.LookupId("0")
	if err != nil || !rootOwnedHome(root.HomeDir) {
		fmt.Fprintln(os.Stderr, "Crude cannot find a private root profile. Set HOME to a folder that root owns.")
		return 1, true
	}
	if !rootOwnedHome(os.Getenv("HOME")) {
		_ = os.Setenv("HOME", root.HomeDir)
	}
	if profile := os.Getenv(buildinfo.HomeEnv); profile != "" && !rootOwnedHome(profile) {
		fmt.Fprintln(os.Stderr, "Root does not own the selected profile. Crude will use the root profile instead.")
		_ = os.Unsetenv(buildinfo.HomeEnv)
	}
	return 0, false
}

// Check existing ancestors too: a writable parent could replace an otherwise
// private profile. Permit a private folder below a sticky temporary directory.
func rootOwnedHome(home string) bool {
	if !filepath.IsAbs(home) {
		return false
	}
	for dir := filepath.Clean(home); ; dir = filepath.Dir(dir) {
		info, err := os.Lstat(dir)
		if os.IsNotExist(err) && dir != filepath.Dir(dir) {
			continue
		}
		if err != nil || !info.IsDir() || info.Sys().(*syscall.Stat_t).Uid != 0 || info.Mode().Perm()&0022 != 0 && (dir == filepath.Clean(home) || info.Mode()&os.ModeSticky == 0) {
			return false
		}
		if dir == filepath.Dir(dir) {
			return true
		}
	}
}
