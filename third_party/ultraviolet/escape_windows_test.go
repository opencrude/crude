package uv

import (
	"context"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"syscall"
	"testing"
	"time"
	"unsafe"

	xwindows "github.com/charmbracelet/x/windows"
	"golang.org/x/sys/windows"
)

// BenchmarkConsoleEscape measures console arrival to decoded press, including
// the wait between reads. Never put test records in the caller's console.
func BenchmarkConsoleEscape(b *testing.B) {
	for _, shape := range []string{"kitty", "native"} {
		b.Run(shape, func(b *testing.B) {
			path := filepath.Join(b.TempDir(), "latency")
			cmd := exec.CommandContext(b.Context(), os.Args[0], "-test.run=^TestPrivateConsoleEscape$")
			cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_CONSOLE, HideWindow: true}
			cmd.Env = append(os.Environ(), "UV_ESCAPE_RESULT="+path, "UV_ESCAPE_SHAPE="+shape, "UV_ESCAPE_COUNT="+strconv.Itoa(b.N))
			if output, err := cmd.CombinedOutput(); err != nil {
				b.Fatalf("%v: %s", err, output)
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				b.Fatal(err)
			}
			ns, err := strconv.Atoi(string(raw))
			if err != nil {
				b.Fatal(err)
			}
			b.ReportMetric(float64(ns)/1e6, "ms/p95")
		})
	}
}

func TestPrivateConsoleEscape(t *testing.T) {
	path := os.Getenv("UV_ESCAPE_RESULT")
	if path == "" {
		t.Skip("only in the benchmark's private console")
	}
	// CombinedOutput redirects stdio. Open only the new console, never a
	// parent's input. Refuse to run if this is not a private console.
	kernel := windows.NewLazySystemDLL("kernel32.dll")
	var pid uint32
	count, _, _ := kernel.NewProc("GetConsoleProcessList").Call(uintptr(unsafe.Pointer(&pid)), 1)
	if count != 1 || pid != uint32(os.Getpid()) {
		t.Fatal("expected a private console")
	}
	in, err := os.OpenFile("CONIN$", os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	handle := windows.Handle(in.Fd())
	if err := windows.SetConsoleMode(handle, windows.ENABLE_VIRTUAL_TERMINAL_INPUT|windows.ENABLE_WINDOW_INPUT|windows.ENABLE_EXTENDED_FLAGS); err != nil {
		t.Fatal(err)
	}
	cc := &conInputReader{conin: handle, newMode: windows.ENABLE_VIRTUAL_TERMINAL_INPUT}
	reader := NewTerminalReader(cc, "xterm-256color")
	ctx, cancel := context.WithCancel(t.Context())
	events := make(chan Event, 32)
	done := make(chan error, 1)
	go func() { done <- reader.StreamEvents(ctx, events) }()
	defer func() {
		cancel()
		cc.Cancel()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("idle reader did not stop")
		}
	}()
	var records []xwindows.InputRecord
	if os.Getenv("UV_ESCAPE_SHAPE") == "native" {
		press := win32KeyInputRecord(xwindows.VK_ESCAPE, 27, 0)
		binary.LittleEndian.PutUint16(press.Event[8:], 1)
		records = append(records, press)
	} else {
		for _, r := range "\x1b[27;129u" {
			records = append(records, win32KeyInputRecord(0, r, 0))
		}
	}
	write := kernel.NewProc("WriteConsoleInputW")
	n, err := strconv.Atoi(os.Getenv("UV_ESCAPE_COUNT"))
	if err != nil || n < 1 {
		t.Fatal("invalid sample count")
	}
	times := make([]int, n)
	for i := range times {
		time.Sleep(time.Duration(1+i%7) * time.Millisecond)
		var written uint32
		start := time.Now()
		ok, _, err := write.Call(uintptr(handle), uintptr(unsafe.Pointer(&records[0])), uintptr(len(records)), uintptr(unsafe.Pointer(&written)))
		if ok == 0 || int(written) != len(records) {
			t.Fatal(err)
		}
		select {
		case event := <-events:
			times[i] = int(time.Since(start))
			if k, ok := event.(KeyPressEvent); !ok || k.Code != KeyEscape {
				t.Fatalf("got %#v, want Escape", event)
			}
		case <-time.After(time.Second):
			t.Fatal("missed Escape")
		}
	}
	slices.Sort(times)
	if err := os.WriteFile(path, []byte(strconv.Itoa(times[(n-1)*95/100])), 0600); err != nil {
		t.Fatal(err)
	}
}
