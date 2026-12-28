package commandrun

import "golang.org/x/sys/unix"

// groupEnded reports whether every process of a group ended and only waits to
// be reaped. macOS refuses a signal to such a group with EPERM, not ESRCH, so
// a command that ended normally looked like one that could not be stopped.
func groupEnded(group int) bool {
	const zombie = 5 // SZOMB in sys/proc.h
	processes, err := unix.SysctlKinfoProcSlice("kern.proc.pgrp", group)
	if err != nil {
		return false
	}
	for i := range processes {
		if processes[i].Proc.P_stat != zombie {
			return false
		}
	}
	return true
}
