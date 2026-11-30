//go:build !linux && !windows

package app

import (
	"os"
	"time"
)

// Without a native use observation, keep images conservatively.
func imageInUse(string) bool                       { return true }
func coreImageLastUsed(info os.FileInfo) time.Time { return info.ModTime() }
