//go:build windows

package terminalruntime

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"crude/internal/terminalvt"

	"golang.org/x/sys/windows"
)

func TestConPTYStandardConsoleHandles(t *testing.T) {
	if os.Args[len(os.Args)-1] == "conpty-console-handles" {
		for _, stream := range []struct {
			name string
			id   uint32
		}{{"stdin", windows.STD_INPUT_HANDLE}, {"stdout", windows.STD_OUTPUT_HANDLE}, {"stderr", windows.STD_ERROR_HANDLE}} {
			handle, err := windows.GetStdHandle(stream.id)
			var mode uint32
			if err != nil || windows.GetConsoleMode(handle, &mode) != nil {
				_, _ = fmt.Fprintf(os.Stderr, "invalid console %s: handle=%v error=%v\n", stream.name, handle, err)
				os.Exit(1)
			}
		}
		_, _ = fmt.Fprintln(os.Stdout, "CONPTY_STDOUT_READY")
		_, _ = fmt.Fprintln(os.Stderr, "CONPTY_STDERR_READY")
		os.Exit(0)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	manager := NewManager(t.TempDir())
	service, err := NewService(manager)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(service.CloseAll)
	info, err := service.Create(CreateOptions{Command: executable, Args: []string{"-test.run=^TestConPTYStandardConsoleHandles$", "--", "conpty-console-handles"}, CWD: t.TempDir(), Cols: 80, Rows: 10})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		projection, err := service.Rows(info.ID, terminalvt.RowRequest{Start: -1})
		if err != nil {
			t.Fatal(err)
		}
		if !projection.Info.Alive {
			text := terminalText(projection)
			if projection.Info.ExitCode != 0 || !strings.Contains(text, "CONPTY_STDOUT_READY") || !strings.Contains(text, "CONPTY_STDERR_READY") {
				t.Fatalf("ConPTY did not supply console streams: %+v text=%q", projection.Info, text)
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("ConPTY standard-handle probe did not exit")
}

func TestConPTYNaturalExitDrainsFinalOutputBeforePublishingExit(t *testing.T) {
	manager := NewManager(t.TempDir())
	service, err := NewService(manager)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(service.CloseAll)
	sink := &terminalTestSink{}
	manager.SetEventSink(sink)
	info, err := service.Create(CreateOptions{
		Command: "cmd.exe", Args: []string{"/d", "/c", "echo FIRST_OUTPUT&echo FINAL_OUTPUT"},
		CWD: t.TempDir(), Cols: 80, Rows: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		sink.mu.Lock()
		exited := false
		for _, msg := range sink.msgs {
			if event, ok := msg.(ExitedMsg); ok && event.ID == info.ID {
				exited = true
			}
		}
		sink.mu.Unlock()
		if exited {
			projection, err := service.Rows(info.ID, terminalvt.RowRequest{Start: -1})
			if err != nil {
				t.Fatal(err)
			}
			text := terminalText(projection)
			if projection.Info.Alive || projection.Info.ExitCode != 0 || !strings.Contains(text, "FIRST_OUTPUT") || !strings.Contains(text, "FINAL_OUTPUT") {
				t.Fatalf("exit preceded final parsed output: %+v text=%q", projection.Info, text)
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("native child exited but ConPTY never published EOF/exit")
}

// TestConPTYCreateWriteClose verifies a ConPTY session can be created, written
// to, and closed cleanly. This is the Windows counterpart of
// TestTerminalManagerCreateWriteClose.
func TestConPTYCreateWriteClose(t *testing.T) {
	mgr := NewManager(t.TempDir())
	info, err := mgr.Create(CreateOptions{
		CWD:   t.TempDir(),
		Cols:  40,
		Rows:  10,
		Title: "test",
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if info.ID == "" || !info.Alive {
		t.Fatalf("info=%+v", info)
	}
	if info.PID <= 0 {
		t.Fatalf("no pid: %+v", info)
	}
	list := mgr.List()
	if len(list) != 1 || list[0].ID != info.ID {
		t.Fatalf("List=%v", list)
	}
	if err := mgr.Write(info.ID, []byte("echo hello\r")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	mgr.SetPlacement(info.ID, Floating)
	got, ok := mgr.Get(info.ID)
	if !ok || got.Placement != Floating {
		t.Fatalf("Get=%+v %v", got, ok)
	}
	mgr.Close(info.ID)
	if len(mgr.List()) != 0 {
		t.Fatal("Close should remove the session")
	}
}

// TestConPTYResize verifies the ConPTY can be resized.
func TestConPTYResize(t *testing.T) {
	mgr := NewManager(t.TempDir())
	info, err := mgr.Create(CreateOptions{CWD: t.TempDir(), Cols: 20, Rows: 8})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	t.Cleanup(func() { mgr.Close(info.ID) })
	if err := mgr.Resize(info.ID, 60, 20); err != nil {
		t.Fatalf("Resize: %v", err)
	}
	got, _ := mgr.Get(info.ID)
	if got.Cols != 60 || got.Rows != 20 {
		t.Fatalf("size=%dx%d", got.Cols, got.Rows)
	}
}

func TestConPTYResizeKeepsScrollbackAndPrompt(t *testing.T) {
	service, _ := testTerminalService(t)
	info, err := service.Create(CreateOptions{
		Command: "cmd.exe",
		Args:    []string{"/d", "/q", "/k", "prompt resize-end$G&for /L %i in (1,1,20) do @echo resize-row-%i"},
		Cols:    80,
		Rows:    9,
	})
	if err != nil {
		t.Fatal(err)
	}
	lease, err := service.Acquire(info.ID, Controller{ClientID: "resize-test", Epoch: 1})
	if err != nil {
		t.Fatal(err)
	}

	read := func(prompt string) terminalvt.Projection {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			p, err := service.Rows(info.ID, terminalvt.RowRequest{Start: 0, Count: terminalvt.MaxSnapshotRows})
			if err != nil {
				t.Fatal(err)
			}
			lines := p.Grid.Lines()
			cursor := p.Grid.Total - p.Grid.GridRows + p.Grid.Cursor.Y
			if cursor >= 0 && cursor < len(lines) && lines[cursor] == prompt {
				return p.Grid
			}
			if time.Now().After(deadline) {
				t.Fatalf("no live prompt %q at cursor row %d: %q", prompt, cursor, lines)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	before := read("resize-end>")
	var prior []string
	for _, line := range before.Lines() {
		if strings.HasPrefix(line, "resize-row-") {
			prior = append(prior, line)
		}
	}
	if len(prior) != 20 {
		t.Fatalf("native fixture printed %d numbered rows: %q", len(prior), before.Lines())
	}
	// An edit at the prompt confirms that ConPTY has applied the size and
	// repainted, not just that the local engine accepted the resize call.
	for _, step := range []struct {
		rows   int
		key    string
		prompt string
	}{
		{22, "x", "resize-end>x"},
		{9, "y", "resize-end>xy"},
	} {
		if err := service.Resize(lease, 80, step.rows); err != nil {
			t.Fatal(err)
		}
		if err := service.Input(lease, []byte(step.key)); err != nil {
			t.Fatal(err)
		}
		grid := read(step.prompt)
		// Native growth adds only blank rows below the prompt; shrinking
		// removes those same rows. No history row may move, repeat, or vanish.
		lines := grid.Lines()
		want := before.Lines()[:before.Total-before.GridRows+before.Cursor.Y]
		if got := strings.Join(lines[:grid.Total-grid.GridRows+grid.Cursor.Y], "\n"); got != strings.Join(want, "\n") {
			t.Errorf("at %d rows: history before prompt = %q; want %q", step.rows, got, strings.Join(want, "\n"))
		}
	}
}

// TestConPTYCloseKillsChild verifies that closing a terminal terminates the
// child process. This is the Windows counterpart of
// TestTerminalCloseKillsProcessGroup. ConPTY does not have process groups, so
// we check that the direct child process is no longer running after Close.
func TestConPTYCloseKillsChild(t *testing.T) {
	io, err := startTerminalIO("cmd.exe", nil, PTYEnviron(nil), t.TempDir(), 40, 10)
	if err != nil {
		t.Fatalf("start PTY: %v", err)
	}
	pid := io.Pid()
	if pid <= 0 {
		t.Fatalf("no pid")
	}
	if !processAlive(t, uint32(pid)) {
		t.Fatalf("child %d is not running before Close", pid)
	}
	go func() { _, _ = io.Wait() }()
	if err := io.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if !processAlive(t, uint32(pid)) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("child %d still alive after Close", pid)
}

// TestConPTYManagerCloseAllReapsChildren is the Windows counterpart of
// TestTerminalManagerCloseAllReapsChildren.
func TestConPTYManagerCloseAllReapsChildren(t *testing.T) {
	mgr := NewManager(t.TempDir())
	pids := make([]uint32, 0, 2)
	for range 2 {
		info, err := mgr.Create(CreateOptions{
			CWD: t.TempDir(), Cols: 40, Rows: 10,
		})
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		if info.PID <= 0 {
			t.Fatalf("no pid for %s", info.ID)
		}
		pids = append(pids, uint32(info.PID))
	}
	mgr.CloseAll()
	if got := len(mgr.List()); got != 0 {
		t.Fatalf("%d sessions left after CloseAll", got)
	}
	deadline := time.Now().Add(3 * time.Second)
	for _, pid := range pids {
		for processAlive(t, pid) {
			if !time.Now().Before(deadline) {
				t.Fatalf("pid %d still alive after CloseAll", pid)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
}

// TestConPTYWriteDoesNotBlockUI verifies the async ptyWriter doesn't block on
// a large write, same as the Unix TestTerminalWriteDoesNotBlockUI.
func TestConPTYWriteDoesNotBlockUI(t *testing.T) {
	mgr := NewManager(t.TempDir())
	info, err := mgr.Create(CreateOptions{
		CWD: t.TempDir(), Cols: 40, Rows: 10,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	t.Cleanup(func() { mgr.Close(info.ID) })
	payload := bytes.Repeat([]byte("x"), 256*1024)
	start := time.Now()
	if err := mgr.Write(info.ID, payload); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("Write blocked for %s; PTY stdin must be asynchronous", elapsed)
	}
}

// processAlive checks whether a process with the given PID is still running.
// It uses OpenProcess + GetExitCodeProcess (STILL_ACTIVE = 259).
func processAlive(t *testing.T, pid uint32) bool {
	t.Helper()
	const stillActive = 259
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return false
	}
	defer func() { _ = windows.CloseHandle(h) }()
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	return code == stillActive
}
