//go:build !windows

package fileio

// CheckName refuses a path that the system would store under another name. Unix
// keeps every name as it is.
func CheckName(string) error { return nil }
