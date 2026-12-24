package mcpclient

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestStderrTailRetainsOnlyItsBudget(t *testing.T) {
	tail := newStderrTail()
	block := bytes.Repeat([]byte("abcd"), stderrTailBytes)
	if n, err := tail.Write(block); err != nil || n != len(block) {
		t.Fatalf("write: %d %v", n, err)
	}
	allocations := testing.AllocsPerRun(100, func() {
		_, _ = tail.Write(block)
		_, _ = tail.Write([]byte("end"))
	})
	if tail.Text(0) != string(block[len(block)-stderrTailBytes+3:])+"end" || allocations != 0 {
		t.Fatalf("expected exact rolling diagnostics with no steady-state allocations, got %.0f allocations", allocations)
	}
}

func BenchmarkStderrTail(b *testing.B) {
	tail := newStderrTail()
	block := bytes.Repeat([]byte("abcd"), stderrTailBytes)
	b.ReportAllocs()
	b.SetBytes(int64(len(block)))
	for b.Loop() {
		_, _ = tail.Write(block)
	}
}

func TestBoundedStdioHelper(t *testing.T) {
	mode := os.Getenv("CRUDE_MCP_BOUND_HELPER")
	if mode == "" {
		return
	}
	if mode == "graceful" {
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	}
	if mode == "oversized" {
		_, _ = fmt.Fprint(os.Stdout, `{"jsonrpc":"2.0","method":"notifications/message","params":{"data":"`+strings.Repeat("z", maxResultBytes)+`"}}`+"\n")
	}
	// Intentionally ignore stdin EOF: transport shutdown must release the pipe,
	// terminate the exact process and reap it rather than await helper cooperation.
	for {
		time.Sleep(time.Hour)
	}
}

func TestStdioIngressBoundAndOwnedShutdown(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"oversized", "silent", "graceful"} {
		t.Run(mode, func(t *testing.T) {
			lifetime, cancel := context.WithCancel(t.Context())
			defer cancel()
			command := exec.Command(executable, "-test.run=^TestBoundedStdioHelper$")
			// The race runtime otherwise sleeps one second after main returns,
			// exactly the production grace period. Test process behavior, not that
			// instrumentation-only exit delay.
			command.Env = append(stdioBaseEnvironment(), "CRUDE_MCP_BOUND_HELPER="+mode, "GORACE=atexit_sleep_ms=0")
			transport := &boundedCommandTransport{command: command, lifetime: lifetime}
			connection, err := transport.Connect(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			read := make(chan error, 1)
			go func() { _, err := connection.Read(t.Context()); read <- err }()
			if mode == "oversized" {
				select {
				case err := <-read:
					if err == nil || !strings.Contains(err.Error(), "maximum line length") {
						t.Fatalf("ingress was not bounded: %v", err)
					}
				case <-time.After(3 * time.Second):
					t.Fatal("oversized decode did not stop")
				}
			}
			cancel()
			var closers sync.WaitGroup
			for range 3 {
				closers.Go(func() {
					err := connection.Close()
					if mode == "graceful" && err != nil {
						t.Errorf("graceful cancellation raced process exit: %v", err)
					}
				})
			}
			closed := make(chan struct{})
			go func() { closers.Wait(); close(closed) }()
			select {
			case <-closed:
			case <-time.After(3 * time.Second):
				t.Fatal("shutdown blocked")
			}
			if mode == "silent" || mode == "graceful" {
				select {
				case err := <-read:
					if err == nil {
						t.Fatal("closed read succeeded")
					}
				case <-time.After(time.Second):
					t.Fatal("read leaked")
				}
			}
			if command.ProcessState == nil || !command.ProcessState.Exited() && command.ProcessState.ExitCode() != -1 {
				t.Fatalf("process not reaped: %v", command.ProcessState)
			}
		})
	}
}
