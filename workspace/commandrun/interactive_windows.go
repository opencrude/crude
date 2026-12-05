//go:build windows

package commandrun

import (
	"io"
	"os"
	"os/exec"
	"sync"

	"golang.org/x/sys/windows"

	"crude/internal/conpty"
)

type commandConsole struct {
	*conpty.Console
	once sync.Once
}

func (c *commandConsole) Write(data []byte) (int, error) { return c.Input.Write(data) }
func (c *commandConsole) Close() error {
	c.once.Do(func() {
		_ = c.Input.Close()
		// The output pump stays alive while ClosePseudoConsole drains.
		c.Console.Close()
		_ = c.Output.Close()
	})
	return nil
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
	pty, err := conpty.Open(120, 40)
	if err != nil {
		return nil, nil, err
	}
	console := &commandConsole{Console: pty}
	done := make(chan struct{})
	go func() { defer close(done); _, _ = io.Copy(output, pty.Output) }()
	fail := func(err error) (io.WriteCloser, <-chan struct{}, error) {
		_ = console.Close()
		<-done
		return nil, nil, err
	}
	commandLine := windows.ComposeCommandLine(cmd.Args)
	if cmd.SysProcAttr != nil && cmd.SysProcAttr.CmdLine != "" {
		commandLine = cmd.SysProcAttr.CmdLine
	}
	process, err := pty.Start(conpty.Process{
		Application: cmd.Path, CommandLine: commandLine, Directory: cmd.Dir,
		Environment: cmd.Environ(), Suspended: true,
	})
	if err != nil {
		return fail(err)
	}
	defer func() { _ = windows.CloseHandle(process.Thread) }()
	defer func() { _ = windows.CloseHandle(process.Process) }()
	cmd.Process, err = os.FindProcess(int(process.ProcessId))
	if err != nil {
		_ = windows.TerminateProcess(process.Process, 1)
		_, _ = windows.WaitForSingleObject(process.Process, windows.INFINITE)
		return fail(err)
	}
	// The shared command manager assigns the suspended process to its kill-on-
	// close job before resuming it. cmd.Wait reaps this os.Process as usual.
	return console, done, nil
}
