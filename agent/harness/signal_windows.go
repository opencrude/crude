//go:build windows

package harness

import "os"

// exitSignal names the signal that ended a process. Windows has no signals.
func exitSignal(*os.ProcessState) string { return "" }
