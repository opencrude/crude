package shellaccess

import (
	"context"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"crude/core/corewire"
	"crude/internal/elevation"
	"crude/internal/logger"
	"crude/workspace/commandrun"
)

func TestGrantOwnsExactCommands(t *testing.T) {
	a, b := net.Pipe()
	g := &grant{Mux: corewire.NewMux(a, corewire.CarrierLocal, true)}
	go serve(corewire.NewMux(b, corewire.CarrierLocal, false), "")
	m := commandrun.New()
	defer m.CloseAndWait()
	if err := m.ChangeAccess(0, g); err != nil {
		t.Fatal(err)
	}
	if err := m.ChangeAccess(0, nil); err == nil {
		t.Fatal("stale revoke succeeded")
	}
	for range 2 {
		job, err := m.StartUntracked("echo grant_ok", t.TempDir(), 8)
		if err != nil {
			t.Fatal(err)
		}
		select {
		case <-job.Done():
		case <-time.After(12 * time.Second):
			t.Fatal("no command outcome")
		}
		out, _, _ := job.ReadOutputLimit(0, 4096)
		if !strings.Contains(out, "grant_ok") || job.Info().ExitCode != 0 {
			t.Fatalf("%q %+v", out, job.Info())
		}
	}
	if err := m.ChangeAccess(1, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-g.Done():
	case <-time.After(time.Second):
		t.Fatal("helper survived revocation")
	}
	if _, err := g.OpenStream(context.Background(), corewire.ClassControl); err == nil {
		t.Fatal("grant reused")
	}
}

func TestGrantTerminalResizeAndRevocation(t *testing.T) {
	a, b := net.Pipe()
	g := &grant{Mux: corewire.NewMux(a, corewire.CarrierLocal, true)}
	defer func() { _ = g.Close() }()
	stopped := make(chan struct{})
	go func() { defer close(stopped); serve(corewire.NewMux(b, corewire.CarrierLocal, false), "") }()
	shell := commandrun.SystemShell()
	p, err := g.Start(t.Context(), elevation.Launch{Path: shell.Path, Dir: t.TempDir(), Env: os.Environ(), Cols: 60, Rows: 20, TTY: true, Interactive: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Close() }()
	if err = p.SetSize(40, 12); err != nil {
		t.Fatal(err)
	}
	seen := make(chan struct{}, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 1024)
		var output strings.Builder
		for {
			n, err := p.Read(buf)
			output.Write(buf[:n])
			if strings.Contains(output.String(), "terminal_ok") {
				select {
				case seen <- struct{}{}:
				default:
				}
			}
			if err != nil {
				return
			}
		}
	}()
	if _, err = p.Write([]byte("echo terminal_ok\r")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-seen:
	case <-time.After(8 * time.Second):
		t.Fatal("terminal never received input")
	}
	_ = g.Close()
	select {
	case <-done:
	case <-time.After(4 * time.Second):
		t.Fatal("terminal remained open")
	}
	select {
	case <-stopped:
	case <-time.After(4 * time.Second):
		t.Fatal("server failed to join the PTY")
	}
}

func TestGrantBackgroundAndInteractive(t *testing.T) {
	a, b := net.Pipe()
	g := &grant{Mux: corewire.NewMux(a, corewire.CarrierLocal, true)}
	go serve(corewire.NewMux(b, corewire.CarrierLocal, false), "")
	// The product always logs. A manager without a logger hid a crash that
	// left each background command "running" without output.
	log, err := logger.New(logger.Options{HomeDir: t.TempDir(), SessionID: "grant"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = log.Close() }()
	m := commandrun.NewWithLogger(log)
	defer m.CloseAndWait()
	if err := m.ChangeAccess(0, g); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	started, err := m.Start("background", "echo done", root, 10)
	if err != nil || started.PID == 0 {
		t.Fatalf("%+v %v", started, err)
	}
	if _, err := m.Start("long", longCommand(), root, 0); err != nil {
		t.Fatal(err)
	}
	if err := m.Kill("long"); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(8 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if info, _ := m.Check("long"); info.Status == commandrun.AsyncKilled {
			break
		} else if time.Now().After(deadline) {
			t.Fatalf("a stopped elevated command still shows %+v", info)
		}
	}
	for _, tty := range []bool{false, true} {
		result, err := m.StartInteractive(t.Context(), commandrun.InteractiveOptions{Command: "echo worked", CWD: root, TTY: tty}, 8*time.Second, 1000)
		if err != nil || result.ExitCode == nil || *result.ExitCode != 0 || !strings.Contains(result.Output, "worked") {
			t.Fatalf("tty=%v: %+v %v", tty, result, err)
		}
	}
	if info, ok := m.Check("background"); !ok || info.Status != commandrun.AsyncCompleted {
		t.Fatalf("background: %+v", info)
	}
	if page, err := m.ReadOutputPage("background", 0, 4096); err != nil || !strings.Contains(page.Output, "done") {
		t.Fatalf("background output: %+v %v", page, err)
	}
}

func TestElevatedGrantDoesNotAuthorizeAnotherAccount(t *testing.T) {
	a, b := net.Pipe()
	g := &grant{Mux: corewire.NewMux(a, corewire.CarrierLocal, true)}
	go serve(corewire.NewMux(b, corewire.CarrierLocal, false), "")
	m := commandrun.New()
	defer m.CloseAndWait()
	if err := m.ChangeAccess(0, g); err != nil {
		t.Fatal(err)
	}
	if !m.PermitsTerminal("") || m.PermitsTerminal("reviewer") {
		t.Fatal("administrator grant did not stay with its own identity")
	}
	if err := m.AllowTerminal(m.Rights().Generation, "reviewer"); err != nil {
		t.Fatal(err)
	}
	if !m.PermitsTerminal("") || !m.PermitsTerminal("reviewer") || m.PermitsTerminal("builder") {
		t.Fatal("terminal approval escaped its account")
	}
	if err := m.ChangeAccess(m.Rights().Generation, nil); err != nil {
		t.Fatal(err)
	}
	if m.PermitsTerminal("reviewer") {
		t.Fatal("revoked account remained authorized")
	}
}
