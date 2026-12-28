//go:build unix && !darwin

package commandrun

// groupEnded has no use here: a signal reaches a process that waits to be
// reaped, so EPERM always means a live process of another user.
func groupEnded(int) bool { return false }
