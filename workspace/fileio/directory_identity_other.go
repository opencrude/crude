//go:build !linux && !darwin && !windows

package fileio

import (
	"fmt"
	"os"
	"runtime"
)

func openDirectoryMetadata(path string) (*os.File, error) { return os.Open(path) }

func openDirectoryIdentityRoot(string) (directoryIdentityHandle, error) {
	return nil, fmt.Errorf("stable directory identity is unsupported on %s; use a supported OS/filesystem with native creation identity", runtime.GOOS)
}
