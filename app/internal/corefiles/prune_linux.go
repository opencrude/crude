package corefiles

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// imageInUse reports whether a running process runs path. Linux lets a
// running program be deleted, so this check is what keeps it.
func imageInUse(path string) bool {
	matches, err := filepath.Glob("/proc/[0-9]*/exe")
	if err != nil {
		return true
	}
	for _, link := range matches {
		target, err := os.Readlink(link)
		if err == nil && strings.TrimSuffix(target, " (deleted)") == path {
			return true
		}
	}
	return false
}

// Explicit access-time stamps do not alter the immutable image's mtime.
func lastImageUse(info os.FileInfo) time.Time {
	last := info.ModTime()
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		if accessed := time.Unix(stat.Atim.Sec, stat.Atim.Nsec); accessed.After(last) {
			last = accessed
		}
	}
	return last
}
