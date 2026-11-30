//go:build !linux && !windows

package crashlog

import (
	"errors"
	"os"
	"syscall"
	"time"
)

// processRunning cannot read a process start time on this platform, so a
// live PID keeps its report.
func processRunning(pid int, _ time.Time) bool {
	process, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	err = process.Signal(syscall.Signal(0))
	return err == nil || errors.Is(err, os.ErrPermission)
}
