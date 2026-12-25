//go:build !windows

package harness

import "os"

func linkFolder(source, target string) error { return os.Symlink(source, target) }

func linkFile(source, target string) error { return os.Symlink(source, target) }
