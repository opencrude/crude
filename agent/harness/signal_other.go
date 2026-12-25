//go:build !unix && !windows

package harness

import "os"

// exitSignal names the signal that ended a process. The browser build runs
// no agent processes.
func exitSignal(*os.ProcessState) string { return "" }
