package app

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"

	"crude/workspace/terminalruntime"

	"crude/core"
	"crude/core/coreprotocol"
	"crude/internal/terminalvt"

	"golang.org/x/sys/windows"
)

func TestDetachedCoreConsoleProbe(t *testing.T) {
	mode := os.Getenv("CRUDE_CONSOLE_PROBE")
	if mode == "" {
		return
	}
	if strings.HasPrefix(mode, "job") {
		detachedJobProbe(t, mode)
		return
	}
	if mode == "parent" {
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(exe, "-test.run=^TestDetachedCoreConsoleProbe$")
		cmd.Env = append(os.Environ(), "CRUDE_CONSOLE_PROBE=child")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("child: %s: %v", out, err)
		}
		fmt.Print(string(out))
		return
	}
	console, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleWindow").Call()
	visible, _, _ := windows.NewLazySystemDLL("user32.dll").NewProc("IsWindowVisible").Call(console)
	fmt.Printf("console-visible=%t\n", visible != 0)
}

func TestDetachedCorePTYInterruptsNativeForegroundCommand(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	home := coreTestHome(t)
	root := filepath.Join(home, "project")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	client, err := ConnectCore(ctx, home, core.NewClientID())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	attached := attach(t, client, root)
	var info terminalruntime.Info
	// Re-exec an owned native child through ConPTY. Shell initialization is
	// not a readiness signal for this regression. The diagnostic phase file
	// cannot satisfy the terminal-grid assertion below.
	opts := terminalruntime.CreateOptions{Command: exe, Args: []string{detachedForegroundFixture}, CWD: root, Cols: 100, Rows: 10}
	if err := client.Call(ctx, attached.WorkspaceID, coreprotocol.TerminalCreate, &opts, &info); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = client.Call(context.Background(), attached.WorkspaceID, coreprotocol.TerminalClose, coreprotocol.TerminalIDRequest{ID: info.ID}, nil)
	}()
	var lease terminalruntime.Lease
	if err := client.Call(ctx, attached.WorkspaceID, coreprotocol.TerminalControl, coreprotocol.TerminalIDRequest{ID: info.ID}, &lease); err != nil {
		t.Fatal(err)
	}
	read := func() terminalruntime.Projection {
		t.Helper()
		var p terminalruntime.Projection
		if err := client.Call(ctx, attached.WorkspaceID, coreprotocol.TerminalRows, &coreprotocol.TerminalRowsRequest{ID: info.ID, Start: -1}, &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	text := func(p terminalruntime.Projection) string {
		var b strings.Builder
		for _, row := range p.Grid.Cells {
			for _, c := range row {
				b.WriteString(c.Text)
			}
			b.WriteByte('\n')
		}
		return b.String()
	}
	deadline := time.Now().Add(8 * time.Second)
	for {
		p := read()
		if !p.Info.Alive || time.Now().After(deadline) {
			phase, err := os.ReadFile(filepath.Join(root, "readiness.txt"))
			t.Fatalf("native foreground command never became ready: phase=%q (%v) info=%+v generation=%d error=%q synchronized=%t text=%q", phase, err, p.Info, p.Generation, p.Error, p.Grid.Synchronized, text(p))
		}
		if strings.Contains(text(p), "DETACHED_CONTROL_READY") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := client.Call(ctx, attached.WorkspaceID, coreprotocol.TerminalInput, &coreprotocol.TerminalInputRequest{Lease: lease, Kind: "key", Key: terminalvt.Key{Code: 'c', Mod: terminalvt.ModCtrl}}, nil); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		p := read()
		if !p.Info.Alive {
			if uint32(p.Info.ExitCode) != uint32(windows.STATUS_CONTROL_C_EXIT) || strings.Contains(text(p), "MUST_NOT_COMPLETE") {
				t.Fatalf("child did not exit on native Ctrl+C: %+v text=%q", p.Info, text(p))
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	h, openErr := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, uint32(info.PID))
	var state uint32
	var waitErr error
	if openErr == nil {
		state, waitErr = windows.WaitForSingleObject(h, 0)
		_ = windows.CloseHandle(h)
	}
	t.Fatalf("foreground Ctrl+C: processOpen=%v processWait=%d/%v projection=%+v text=%q", openErr, state, waitErr, read().Info, text(read()))
}

func TestDetachedCoreDoesNotCreateVisibleChildConsole(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestDetachedCoreConsoleProbe$")
	cmd.Env = append(os.Environ(), "CRUDE_APP_TEST_MAIN=0", "CRUDE_CONSOLE_PROBE=parent")
	cmd.SysProcAttr = detachedProcAttr()
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "console-visible=false") {
		t.Fatalf("detached core child console: %s: %v", out, err)
	}
}

func TestDetachedCoreNoWindowFlagsAreEffective(t *testing.T) {
	attr := detachedProcAttr()
	if !attr.HideWindow || attr.CreationFlags&windows.CREATE_NO_WINDOW == 0 || attr.CreationFlags&(windows.DETACHED_PROCESS|windows.CREATE_NEW_CONSOLE) != 0 {
		t.Fatalf("CREATE_NO_WINDOW is missing or disabled by conflicting flags: %+v", attr)
	}
	if attr.CreationFlags&windows.CREATE_NEW_PROCESS_GROUP == 0 {
		t.Fatal("core remains in the shell's process group")
	}
}

// detachedJobProbe is a program that an SSH server or an editor holds in a job
// ("job" with or without permission to leave) and the core that it starts
// ("job-core"), which writes a file after the job has ended.
func detachedJobProbe(t *testing.T, mode string) {
	marker := os.Getenv("CRUDE_JOB_MARKER")
	if mode == "job-core" {
		time.Sleep(1500 * time.Millisecond)
		if err := os.WriteFile(marker, []byte("alive"), 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if mode == "job-open" {
		limits.BasicLimitInformation.LimitFlags |= windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK
	}
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		t.Fatal(err)
	}
	if err := windows.AssignProcessToJobObject(job, windows.CurrentProcess()); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := startDetached(func() *exec.Cmd {
		cmd := exec.Command(exe, "-test.run=^TestDetachedCoreConsoleProbe$")
		cmd.Env = append(os.Environ(), "CRUDE_CONSOLE_PROBE=job-core")
		return cmd
	}); err != nil {
		t.Fatal(err)
	}
	fmt.Println("core started")
	// The end of this process closes the job.
}

// The core outlives the SSH connection or the editor that started its shell.
// When a job lets no program leave, the core still starts.
func TestDetachedCoreLeavesTheJobOfItsShell(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"job-open", "job-closed"} {
		t.Run(mode, func(t *testing.T) {
			marker := filepath.Join(t.TempDir(), "alive.txt")
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, exe, "-test.run=^TestDetachedCoreConsoleProbe$")
			cmd.Env = append(os.Environ(), "CRUDE_APP_TEST_MAIN=0", "CRUDE_CONSOLE_PROBE="+mode, "CRUDE_JOB_MARKER="+marker)
			out, err := cmd.CombinedOutput()
			// The end of the closed job can also end the probe itself.
			if !strings.Contains(string(out), "core started") {
				t.Fatalf("the core did not start: %s: %v", out, err)
			}
			if mode == "job-closed" {
				return
			}
			for ctx.Err() == nil {
				if _, err := os.Stat(marker); err == nil {
					return
				}
				time.Sleep(50 * time.Millisecond)
			}
			t.Fatal("the core ended with the job of its shell")
		})
	}
}
