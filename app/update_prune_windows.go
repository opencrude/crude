package app

import (
	"os"
	"syscall"
	"time"
)

// Windows refuses deletion of a running executable.
func imageInUse(string) bool { return false }
func coreImageLastUsed(info os.FileInfo) time.Time {
	last := info.ModTime()
	if stat, ok := info.Sys().(*syscall.Win32FileAttributeData); ok {
		if accessed := time.Unix(0, stat.LastAccessTime.Nanoseconds()); accessed.After(last) {
			last = accessed
		}
	}
	return last
}
