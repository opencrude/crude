package hostshell

import (
	"os"

	"golang.org/x/sys/unix"
)

func invocationPlatform() string { return "darwin" }

func invokingShell() string {
	parent := os.Getppid()
	if parent <= 1 {
		return ""
	}
	info, err := unix.SysctlKinfoProc("kern.proc.pid", parent)
	if err != nil || info == nil || info.Proc.P_pid != int32(parent) || parent != os.Getppid() {
		return ""
	}
	return unixShellID(unix.ByteSliceToString(info.Proc.P_comm[:]))
}
