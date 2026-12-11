//go:build windows

package terminalruntime

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"

	"crude/internal/conpty"
	"crude/workspace/commandrun"

	"golang.org/x/sys/windows"
)

// windowsTerminal implements terminalIO using the Windows ConPTY API
// (CreatePseudoConsole + CreateProcess with STARTUPINFOEX).
type windowsTerminal struct {
	console       *conpty.Console
	procInfo      windows.ProcessInformation
	procHandle    windows.Handle
	tree          *commandrun.WindowsProcessTree
	wait          chan waitResult
	waitDone      chan struct{}
	closed        atomic.Bool
	killed        atomic.Bool
	closeOnce     sync.Once
	resizeMu      sync.Mutex
	consoleClosed bool // protected by resizeMu
}

type waitResult struct {
	code int
	err  error
}

func startTerminalIO(command string, args, env []string, cwd string, cols, rows int) (terminalIO, error) {
	// Build the command line. CreateProcess wants a single mutable UTF-16
	// command line string, not an argv. Quote each argument using the
	// CommandLineToArgvW-compatible algorithm so paths with spaces survive.
	cmdLine := buildWindowsCommandLine(command, args)

	console, err := conpty.Open(cols, rows)
	if err != nil {
		return nil, err
	}
	started := false
	defer func() {
		if !started {
			_ = console.Input.Close()
			conpty.CloseAndDrain(console.Output, console.Close)
		}
	}()
	procInfo, err := console.Start(conpty.Process{
		CommandLine: cmdLine, Directory: cwd, Environment: env, Suspended: true,
	})
	if err != nil {
		return nil, err
	}
	tree, err := commandrun.OwnWindowsProcessTree(procInfo.Process)
	if err == nil {
		_, err = windows.ResumeThread(procInfo.Thread)
	}
	if err != nil {
		_ = windows.TerminateProcess(procInfo.Process, 1)
		_, _ = windows.WaitForSingleObject(procInfo.Process, windows.INFINITE)
		_ = windows.CloseHandle(procInfo.Thread)
		_ = windows.CloseHandle(procInfo.Process)
		if tree != nil {
			_ = tree.Close()
		}
		return nil, fmt.Errorf("conpty: own and resume process: %w", err)
	}

	// We only need the process handle for wait/terminate; the thread handle
	// is not useful after the process starts.
	_ = windows.CloseHandle(procInfo.Thread)

	c := &windowsTerminal{
		console:    console,
		procInfo:   procInfo,
		procHandle: procInfo.Process,
		tree:       tree,
		wait:       make(chan waitResult, 1),
		waitDone:   make(chan struct{}),
	}
	started = true
	go c.waitLoop()
	return c, nil
}

func (c *windowsTerminal) waitLoop() {
	defer close(c.waitDone)
	_, err := windows.WaitForSingleObject(c.procHandle, windows.INFINITE)
	var code uint32
	if err == nil {
		err = windows.GetExitCodeProcess(c.procHandle, &code)
	}
	_ = c.tree.Terminate()
	_ = c.tree.Close()
	// ConPTY keeps its output pipe open after the last client exits. Close
	// the pseudoconsole while the manager's reader is still draining so its
	// final bytes flush and that reader observes EOF before exit publication.
	c.closeConsole()
	c.wait <- waitResult{code: int(code), err: err}
}

func (c *windowsTerminal) closeConsole() {
	c.resizeMu.Lock()
	c.consoleClosed = true
	c.resizeMu.Unlock()
	// Close can wait for output. Do not hold a lock also used by SetSize.
	c.console.Close()
}

func (c *windowsTerminal) Read(b []byte) (int, error) {
	if c == nil || c.closed.Load() {
		return 0, fmt.Errorf("conpty: read handle closed")
	}
	return c.console.Output.Read(b)
}

func (c *windowsTerminal) Write(b []byte) (int, error) {
	if c == nil || c.closed.Load() {
		return 0, fmt.Errorf("conpty: write handle closed")
	}
	return c.console.Input.Write(b)
}

func (c *windowsTerminal) SetSize(cols, rows int) error {
	if c == nil {
		return fmt.Errorf("conpty: not initialized")
	}
	c.resizeMu.Lock()
	defer c.resizeMu.Unlock()
	if c.closed.Load() || c.consoleClosed {
		return fmt.Errorf("conpty: closed")
	}
	return c.console.Resize(cols, rows)
}

func (c *windowsTerminal) Close() error {
	if c == nil {
		return nil
	}
	c.closeOnce.Do(func() {
		c.closed.Store(true)
		_ = c.tree.Terminate()
		_ = c.tree.Close()
		_ = c.console.Input.Close()
		conpty.CloseAndDrain(c.console.Output, c.closeConsole)
		<-c.waitDone
		_ = windows.CloseHandle(c.procHandle)
	})
	return nil
}

func (c *windowsTerminal) Wait() (int, error) {
	if c == nil {
		return -1, fmt.Errorf("conpty: nil")
	}
	res := <-c.wait
	return res.code, res.err
}

func (c *windowsTerminal) Pid() int {
	if c == nil || c.closed.Load() {
		return 0
	}
	return int(c.procInfo.ProcessId)
}

// buildWindowsCommandLine constructs a CreateProcess-compatible command line
// from an executable path and argument list. Each argument is quoted using
// the CommandLineToArgvW-compatible algorithm so paths with spaces survive.
func buildWindowsCommandLine(exe string, args []string) string {
	parts := make([]string, 0, 1+len(args))
	parts = append(parts, quoteWindowsArg(exe))
	for _, a := range args {
		parts = append(parts, quoteWindowsArg(a))
	}
	return strings.Join(parts, " ")
}

// quoteWindowsArg quotes a single argument for the Windows command line.
// Implements the algorithm described by CommandLineToArgvW: backslashes
// are special only when they precede a double quote.
func quoteWindowsArg(s string) string {
	if s == "" {
		return `""`
	}
	if !strings.ContainsAny(s, " \t\n\v\"") {
		return s
	}
	var b strings.Builder
	b.WriteByte('"')
	slashes := 0
	for _, r := range s {
		switch r {
		case '\\':
			slashes++
			b.WriteRune(r)
		case '"':
			for i := 0; i < slashes; i++ {
				b.WriteByte('\\')
			}
			b.WriteString(`\"`)
			slashes = 0
		default:
			slashes = 0
			b.WriteRune(r)
		}
	}
	for i := 0; i < slashes; i++ {
		b.WriteByte('\\')
	}
	b.WriteByte('"')
	return b.String()
}

const terminalKilledExitCode = 0xc000013a

var (
	terminalNTDLL        = windows.NewLazySystemDLL("ntdll.dll")
	suspendTerminalChild = terminalNTDLL.NewProc("NtSuspendProcess")
	resumeTerminalChild  = terminalNTDLL.NewProc("NtResumeProcess")
)

// A process handle from CreateProcess binds these operations to the PTY child,
// including after its PID is reused. Cleanup uses the same retained handle.
func (c *windowsTerminal) controlProcess(action string) error {
	if c.closed.Load() {
		return fmt.Errorf("the terminal process is closed")
	}
	if action == "kill" {
		if err := windows.TerminateProcess(c.procHandle, terminalKilledExitCode); err != nil {
			return err
		}
		c.killed.Store(true)
		return nil
	}
	proc := suspendTerminalChild
	if action == "resume" {
		proc = resumeTerminalChild
	}
	if err := proc.Find(); err != nil {
		return err
	}
	status, _, _ := proc.Call(uintptr(c.procHandle))
	if status != 0 {
		return fmt.Errorf("process control failed: %w", windows.NTStatus(status))
	}
	return nil
}

func processExitState(io terminalIO, code int, err error) ProcessState {
	if err != nil {
		return ProcessUnknown
	}
	if child, ok := io.(*windowsTerminal); ok && child.killed.Load() && uint32(code) == terminalKilledExitCode {
		return ProcessKilled
	}
	return ProcessExited
}
