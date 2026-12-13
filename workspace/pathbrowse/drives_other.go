//go:build !windows

package pathbrowse

// Drives returns no extra roots on hosts with a single filesystem hierarchy.
func Drives() []string { return nil }
