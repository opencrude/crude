//go:build !windows

package app

// PrepareProcess leaves platforms without Windows setup on the normal CLI path.
func PrepareProcess([]string) (int, bool) { return 0, false }
