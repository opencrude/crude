//go:build !linux && !windows

package corefiles

import (
	"os"
	"time"
)

// Without a native use observation, keep images conservatively.
func imageInUse(string) bool                  { return true }
func lastImageUse(info os.FileInfo) time.Time { return info.ModTime() }
