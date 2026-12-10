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
	// This automated foreground-command fixture must not request interactive
	// PowerShell input from a headless runner. Write the markers directly to
	// the console, not through PowerShell's output pipeline.
	// A file in the private project distinguishes a slow shell startup from
	// output the shell wrote but the PTY did not deliver. It is diagnostic
	// only; neither marker can satisfy the terminal-grid readiness check.
	const script = `$phase = [IO.Path]::Combine($PWD.Path, 'readiness.txt')
[IO.File]::WriteAllText($phase, 'started')
[Console]::WriteLine('DETACHED_CONTROL_READY')
[IO.File]::WriteAllText($phase, 'wrote output')
Start-Sleep -Seconds 30
[Console]::WriteLine('MUST_NOT_COMPLETE')`
	opts := terminalruntime.CreateOptions{Command: "powershell.exe", Args: []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-Command", script}, CWD: root, Cols: 100, Rows: 10}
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
			t.Fatalf("native foreground command never became ready: PowerShell phase=%q (%v) info=%+v generation=%d error=%q synchronized=%t text=%q", phase, err, p.Info, p.Generation, p.Error, p.Grid.Synchronized, text(p))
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
			if strings.Contains(text(p), "MUST_NOT_COMPLETE") {
				t.Fatal("child completed instead of interrupting")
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
