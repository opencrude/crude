package hostshell

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

func invokingShell() string {
	return unixShellID(filepath.Base(launchingLinuxImage()))
}

func launchingLinuxImage() string {
	parent := os.Getppid()
	if parent <= 1 {
		return ""
	}
	image, err := os.Readlink("/proc/" + strconv.Itoa(parent) + "/exe")
	if err != nil || parent != os.Getppid() {
		return ""
	}
	return strings.TrimSuffix(image, " (deleted)")
}

func invocationPlatform() string {
	var info unix.Utsname
	_ = unix.Uname(&info)
	exe, _ := os.Executable()
	release := unix.ByteSliceToString(info.Release[:])
	// A custom WSL kernel can omit the usual release marker. Use the actual
	// kernel registration if present, not inherited WSL_* environment values.
	var interop bool
	if runtime.GOOS == "linux" && !wslKernelRelease(release) {
		raw, err := os.ReadFile("/proc/sys/fs/binfmt_misc/WSLInterop")
		interop = err == nil && wslInteropRegistered(string(raw))
	}
	return linuxPlatform(runtime.GOOS, release, exe, launchingLinuxImage(), interop)
}

func wslKernelRelease(release string) bool {
	release = strings.ToLower(release)
	return strings.Contains(release, "microsoft") || strings.Contains(release, "wsl")
}

func wslInteropRegistered(registration string) bool {
	for line := range strings.SplitSeq(registration, "\n") {
		if line == "interpreter /init" {
			return true
		}
	}
	return false
}

func linuxPlatform(goos, release, executable, parent string, interop bool) string {
	if goos == "linux" && (wslKernelRelease(release) || interop) {
		return "wsl"
	}
	if termuxImage(executable) || unixShellID(filepath.Base(parent)) != "" && termuxImage(parent) {
		return "termux"
	}
	return goos
}

// The process path, not inherited environment variables, distinguishes native
// Termux from a Linux guest launched through proot. Android can expose the same
// private data directory under either /data/data or /data/user/<id>.
func termuxImage(image string) bool {
	parts := strings.Split(filepath.Clean(image), "/")
	if len(parts) < 7 || parts[0] != "" {
		return false
	}
	var app int
	switch {
	case parts[1] == "data" && parts[2] == "data":
		app = 3
	case parts[1] == "data" && parts[2] == "user":
		app = 4
	case parts[1] == "mnt" && parts[2] == "expand" && parts[4] == "user":
		app = 6
	default:
		return false
	}
	if app != 3 {
		if _, err := strconv.ParseUint(parts[app-1], 10, 32); err != nil {
			return false
		}
	}
	return len(parts) > app+3 && (parts[app] == "com.termux" || strings.HasPrefix(parts[app], "com.termux.")) &&
		parts[app+1] == "files" && parts[app+2] == "usr"
}
