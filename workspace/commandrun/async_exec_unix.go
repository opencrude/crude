//go:build !windows

package commandrun

import (
	"os/exec"
	"syscall"
)

func setCmdSysProcAttr(c *exec.Cmd) { setTreeAttrs(c) }

func setTreeAttrs(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func cancelProcess(c *exec.Cmd) error {
	if c.Process != nil {
		if err := c.Process.Signal(syscall.Signal(0)); err != nil {
			return err
		}
		return syscall.Kill(-c.Process.Pid, syscall.SIGKILL)
	}
	return nil
}
