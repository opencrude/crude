//go:build !windows

package app

import (
	"os/exec"
	"syscall"
)

// detachedProcAttr starts the core in its own session so closing the
// originating terminal (SIGHUP to its process group) cannot stop it.
func detachedProcAttr() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setsid: true} }

// startDetached starts a program that must outlive the one that starts it.
// command builds the command.
func startDetached(command func() *exec.Cmd) (*exec.Cmd, error) {
	cmd := command()
	cmd.SysProcAttr = detachedProcAttr()
	return cmd, cmd.Start()
}

func initializeCoreSignals() error { return nil }
