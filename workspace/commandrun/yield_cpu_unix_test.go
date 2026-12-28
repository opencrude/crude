//go:build unix

package commandrun

import (
	"runtime"

	"golang.org/x/sys/unix"
)

func ownPriority() int {
	nice, err := unix.Getpriority(unix.PRIO_PROCESS, 0)
	if err != nil {
		return -100
	}
	if runtime.GOOS == "linux" {
		return 20 - nice
	}
	return nice
}

func yieldedPriority() int { return min(19, ownPriority()+cpuYield) }
