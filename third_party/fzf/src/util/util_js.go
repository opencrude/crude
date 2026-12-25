package util

import "os"

// IsWindows returns true on Windows
func IsWindows() bool { return false }

// SetNonblock has no effect in a browser.
func SetNonblock(*os.File, bool) {}

// Read is not available in a browser.
func Read(int, []byte) (int, error) { return 0, os.ErrInvalid }

// SetStdin has no effect in a browser.
func SetStdin(*os.File) {}
