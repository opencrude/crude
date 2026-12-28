//go:build unix

package commandrun

import (
	"errors"
	"os"
	"os/exec"
	"sync"
	"syscall"
)

func ownProcessTree(cmd *exec.Cmd) (*ownedCommandTree, error) {
	yieldMemory(cmd.Process.Pid)
	var mutex sync.Mutex
	stopped, reaped := false, false
	kill := func() error {
		if reaped {
			return os.ErrProcessDone
		}
		if stopped {
			return nil
		}
		if err := cmd.Process.Signal(syscall.Signal(0)); err != nil {
			return err
		}
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if err == nil || errors.Is(err, syscall.ESRCH) || errors.Is(err, syscall.EPERM) && groupEnded(cmd.Process.Pid) {
			stopped = true
			return nil
		}
		return err
	}
	return &ownedCommandTree{
		kill: func() error {
			mutex.Lock()
			defer mutex.Unlock()
			return kill()
		},
		wait: func() error {
			if err := waitCommandExit(cmd.Process.Pid); err != nil {
				mutex.Lock()
				stopErr := kill()
				reaped = true
				mutex.Unlock()
				_ = cmd.Wait()
				return joinTreeStop(err, stopErr)
			}
			mutex.Lock()
			stopErr := kill()
			reaped = true
			mutex.Unlock()
			return joinTreeStop(cmd.Wait(), stopErr)
		},
		close: func() {},
	}, nil
}

func resumeOwnedProcess(_ *exec.Cmd) error { return nil }
