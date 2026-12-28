package commandrun

import (
	"os/exec"

	"golang.org/x/sys/windows"
)

// yieldCPU gives Crude the CPU before a command when the computer is full. The
// command is still suspended, so everything that it starts inherits the class.
// A command that cannot change still runs.
func yieldCPU(cmd *exec.Cmd) {
	own, err := windows.GetPriorityClass(windows.CurrentProcess())
	if err != nil || own == windows.IDLE_PRIORITY_CLASS {
		return // the command inherited the lowest class
	}
	process, err := windows.OpenProcess(windows.PROCESS_SET_INFORMATION, false, uint32(cmd.Process.Pid))
	if err != nil {
		return
	}
	defer func() { _ = windows.CloseHandle(process) }()
	_ = windows.SetPriorityClass(process, windows.BELOW_NORMAL_PRIORITY_CLASS)
}
