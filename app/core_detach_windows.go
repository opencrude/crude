//go:build windows

package app

import (
	"errors"
	"fmt"
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// detachedProcAttr starts the core without a console and outside the shell's
// process group, so closing the originating console does not stop it.
func detachedProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{
		// DETACHED_PROCESS disables CREATE_NO_WINDOW and lets children create consoles.
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NO_WINDOW,
		HideWindow:    true,
	}
}

// startDetached starts a program that must outlive the one that starts it.
// command builds the same command each time. An SSH server, an editor or a
// build tool can hold all its programs in one job, which ends with the
// connection or the window, so the program leaves that job. A job that lets
// no program leave keeps it: the program then lives as long as the job.
func startDetached(command func() *exec.Cmd) (*exec.Cmd, error) {
	cmd := command()
	cmd.SysProcAttr = detachedProcAttr()
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_BREAKAWAY_FROM_JOB
	err := cmd.Start()
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		cmd = command()
		cmd.SysProcAttr = detachedProcAttr()
		err = cmd.Start()
	}
	return cmd, err
}

// CREATE_NEW_PROCESS_GROUP starts with Ctrl+C ignored. Clear that inherited
// policy before launching any native console children on their own ConPTY.
func initializeCoreSignals() error {
	result, _, err := windows.NewLazySystemDLL("kernel32.dll").NewProc("SetConsoleCtrlHandler").Call(0, 0)
	if result == 0 {
		return fmt.Errorf("initialize core console control policy: %w", err)
	}
	return nil
}
