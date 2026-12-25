//go:build unix

package commandrun

import (
	"io"
	"os"
	"os/exec"
	"syscall"
	"time"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"
)

// StartPTY starts cmd in a new controlling session with interruptible master
// I/O. Closing the master must release pending reads and writes even when a
// detached process still holds the slave.
func StartPTY(cmd *exec.Cmd, size *pty.Winsize) (*os.File, error) {
	master, slave, err := pty.Open()
	if err != nil {
		return nil, err
	}
	defer func() { _ = master.Close() }()
	defer func() { _ = slave.Close() }()
	if err := pty.Setsize(master, size); err != nil {
		return nil, err
	}
	// creack/pty uses Fd for its ioctls, switching the file to blocking
	// mode. Some systems also open it without a Go poller. Register a
	// nonblocking duplicate before launching the child, not during teardown.
	fd, err := unix.FcntlInt(master.Fd(), unix.F_DUPFD_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	if err := unix.SetNonblock(fd, true); err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	terminal := os.NewFile(uintptr(fd), master.Name())
	if err := terminal.SetDeadline(time.Time{}); err != nil {
		_ = terminal.Close()
		return nil, err
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	if err := cmd.Start(); err != nil {
		_ = terminal.Close()
		return nil, err
	}
	yieldMemory(cmd.Process.Pid)
	return terminal, nil
}

func startInteractiveProcess(cmd *exec.Cmd, tty bool, output io.Writer) (io.WriteCloser, <-chan struct{}, error) {
	if !tty {
		input, err := cmd.StdinPipe()
		if err != nil {
			return nil, nil, err
		}
		if err := cmd.Start(); err != nil {
			_ = input.Close()
			return nil, nil, err
		}
		return input, nil, nil
	}
	terminal, err := StartPTY(cmd, &pty.Winsize{Cols: 120, Rows: 40})
	if err != nil {
		return nil, nil, err
	}
	done := make(chan struct{})
	go func() { defer close(done); _, _ = io.Copy(output, terminal) }()
	return terminal, done, nil
}
