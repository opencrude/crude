//go:build unix

package commandrun

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"

	"golang.org/x/sys/unix"
)

// cpuYield is how much nicer than Crude its commands are. The nice program
// uses the same default.
const cpuYield = 10

// yieldCPU gives Crude the CPU before a command when the computer is full. The
// processes that the command starts inherit it. A command that cannot change
// still runs. Every process may make itself nicer, so this needs no rights.
func yieldCPU(cmd *exec.Cmd) {
	own, err := unix.Getpriority(unix.PRIO_PROCESS, 0)
	if err != nil {
		return
	}
	if runtime.GOOS == "linux" {
		own = 20 - own // the system call returns 1 to 40
	}
	nice := min(19, own+cpuYield)
	pid := cmd.Process.Pid
	// The command leads its own process group. The group also holds the
	// threads and the processes that it started before this call.
	_ = unix.Setpriority(unix.PRIO_PGRP, pid, nice)
	if runtime.GOOS == "linux" && cmd.SysProcAttr != nil && cmd.SysProcAttr.Setsid {
		// Linux can share the CPU between sessions first. Then nice only counts
		// inside a session, and the session of a terminal needs its own value.
		_ = os.WriteFile(filepath.Join("/proc", strconv.Itoa(pid), "autogroup"), []byte(strconv.Itoa(nice)), 0)
	}
}
