package conpty

import (
	"bytes"
	"errors"
	"os"
	"slices"
	"testing"
	"time"
	"unsafe"
)

func TestConPTYCloseDrainsWithoutAParser(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer writer.Close()
	// Older Windows waits for the final write to drain before returning from
	// ClosePseudoConsole. This payload cannot fit in the pipe on its own.
	finalOutput := bytes.Repeat([]byte("final output\n"), 1<<17)
	done := make(chan error, 1)
	go func() {
		var err error
		CloseAndDrain(reader, func() {
			_, err = writer.Write(finalOutput)
			err = errors.Join(err, writer.Close())
		})
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal("closing the console lost its output pipe:", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("console close did not drain the output pipe")
	}
}

// A silent terminal must not keep a thread in the kernel. Only an asynchronous
// pipe accepts a deadline and ends a read that waits.
func TestSilentConsoleReadCanEnd(t *testing.T) {
	console, err := Open(80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = console.Input.Close()
		CloseAndDrain(console.Output, console.Close)
	}()
	if err := console.Output.SetReadDeadline(time.Now().Add(500 * time.Millisecond)); err != nil {
		t.Fatal("the output pipe is synchronous:", err)
	}
	for buf := make([]byte, 4096); err == nil; {
		_, err = console.Output.Read(buf) // The console sets its modes first.
	}
	if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal("read of a silent console:", err)
	}
	if err := console.Output.SetReadDeadline(time.Time{}); err != nil {
		t.Fatal(err)
	}
}

func TestBuildWindowsEnvBlockIsDoubleNullTerminated(t *testing.T) {
	block, err := EnvironmentBlock([]string{"A=1", "B=2"})
	if err != nil {
		t.Fatal(err)
	}
	got := unsafe.Slice(block, 9)
	want := []uint16{'A', '=', '1', 0, 'B', '=', '2', 0, 0}
	if !slices.Equal(got, want) {
		t.Fatalf("environment block=%v want %v", got, want)
	}
}

func TestEnvironmentBlockDistinguishesInheritFromEmpty(t *testing.T) {
	if block, err := EnvironmentBlock(nil); err != nil || block != nil {
		t.Fatalf("inherit block=%v err=%v", block, err)
	}
	if block, err := EnvironmentBlock([]string{}); err != nil || block == nil || !slices.Equal(unsafe.Slice(block, 2), []uint16{0, 0}) {
		t.Fatalf("empty block=%v err=%v", block, err)
	}
}
