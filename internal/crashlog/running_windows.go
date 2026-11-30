package crashlog

import (
	"errors"
	"time"

	"golang.org/x/sys/windows"
)

// processRunning reports whether pid is the process that started at
// started. A reused PID whose process started at another time is not it.
func processRunning(pid int, started time.Time) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		// Only a missing process is proof; access denied keeps the report.
		return !errors.Is(err, windows.ERROR_INVALID_PARAMETER)
	}
	defer func() { _ = windows.CloseHandle(h) }()
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &created, &exited, &kernel, &user); err != nil {
		return true
	}
	var code uint32
	if windows.GetExitCodeProcess(h, &code) == nil && code != 259 { // STILL_ACTIVE
		return false
	}
	return started.IsZero() || sameStart(time.Unix(0, created.Nanoseconds()), started)
}
