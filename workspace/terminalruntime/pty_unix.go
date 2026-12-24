//go:build unix

package terminalruntime

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"time"

	"crude/workspace/commandrun"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"
)

type unixPTY struct {
	file *os.File
	cmd  *exec.Cmd
	wait chan waitResult
}

type waitResult struct {
	code int
	err  error
}

func startTerminalIO(command string, args, env []string, cwd string, cols, rows int) (terminalIO, error) {
	cmd := exec.Command(command, args...)
	cmd.Dir = cwd
	cmd.Env = env
	ws := &pty.Winsize{Rows: uint16(rows), Cols: uint16(cols)}
	file, err := commandrun.StartPTY(cmd, ws)
	if err != nil {
		return nil, fmt.Errorf("open pty: %w", err)
	}
	io := &unixPTY{file: file, cmd: cmd, wait: make(chan waitResult, 1)}
	go func() {
		err := cmd.Wait()
		code := 0
		if err != nil {
			if ee, ok := err.(*exec.ExitError); ok {
				code = ee.ExitCode()
			} else {
				code = -1
			}
		}
		io.wait <- waitResult{code: code, err: err}
	}()
	return io, nil
}

func (p *unixPTY) Read(b []byte) (int, error)  { return p.file.Read(b) }
func (p *unixPTY) Write(b []byte) (int, error) { return p.file.Write(b) }

func (p *unixPTY) SetSize(cols, rows int) error {
	// Never switch the master back to blocking mode by calling Fd.
	raw, err := p.file.SyscallConn()
	if err != nil {
		return err
	}
	var resizeErr error
	if err := raw.Control(func(fd uintptr) {
		resizeErr = unix.IoctlSetWinsize(int(fd), unix.TIOCSWINSZ, &unix.Winsize{Row: uint16(rows), Col: uint16(cols)})
	}); err != nil {
		return err
	}
	return resizeErr
}

// Close tears down the PTY child and its process group. StartPTY makes the
// child a session leader (Setsid+Setctty), so its pgid equals its pid and a
// negative-pid kill reaches descendants that stayed in that group (sh -c
// pipelines, non-job-control children). SIGHUP first for normal terminal
// hangup semantics (shells forward it to their jobs), then SIGKILL after a
// short grace for anything that ignored it.
func (p *unixPTY) Close() error {
	pid := 0
	if p.cmd != nil && p.cmd.Process != nil {
		pid = p.cmd.Process.Pid
	}
	if pid > 0 {
		_ = syscall.Kill(-pid, syscall.SIGHUP)
	}
	var err error
	if p.file != nil {
		err = p.file.Close()
	}
	if pid > 0 {
		deadline := time.Now().Add(500 * time.Millisecond)
		for time.Now().Before(deadline) {
			// The Wait goroutine reaps the leader; ESRCH means it is gone.
			if syscall.Kill(pid, 0) != nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
	return err
}

func (p *unixPTY) Wait() (int, error) {
	res := <-p.wait
	return res.code, res.err
}

func (p *unixPTY) Pid() int {
	if p.cmd != nil && p.cmd.Process != nil {
		return p.cmd.Process.Pid
	}
	return 0
}

func (p *unixPTY) controlProcess(action string) error {
	signal := syscall.SIGKILL
	if action == "stop" {
		signal = syscall.SIGSTOP
	}
	if action == "resume" {
		signal = syscall.SIGCONT
	}
	return p.cmd.Process.Signal(signal)
}

func processExitState(_ terminalIO, _ int, err error) ProcessState {
	if err == nil {
		return ProcessExited
	}
	if exited, ok := err.(*exec.ExitError); ok {
		if detail, ok := exited.Sys().(syscall.WaitStatus); ok && detail.Signaled() {
			return ProcessKilled
		}
		return ProcessExited
	}
	return ProcessUnknown
}
