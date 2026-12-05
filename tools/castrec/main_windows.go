//go:build windows

package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/windows"

	"crude/internal/conpty"
)

// recorder owns the cast file and the pseudo console input.
type recorder struct {
	start  time.Time
	mu     sync.Mutex
	out    *bufio.Writer
	in     *os.File
	inject string
}

// event appends one timed asciicast event.
func (r *recorder) event(kind, data string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	b, err := json.Marshal([]any{time.Since(r.start).Seconds(), kind, data})
	if err == nil {
		_, err = r.out.Write(append(b, '\n'))
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "castrec: write cast:", err)
	}
}

func (r *recorder) flush() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.out.Flush(); err != nil {
		fmt.Fprintln(os.Stderr, "castrec: flush cast:", err)
	}
}

// send writes input bytes to the program.
func (r *recorder) send(s string) {
	if _, err := r.in.WriteString(s); err != nil {
		fmt.Fprintln(os.Stderr, "castrec: send input:", err)
	}
}

func main() {
	cols := flag.Int("cols", 160, "terminal columns")
	rows := flag.Int("rows", 45, "terminal rows")
	cwd := flag.String("cwd", "", "working directory of the program")
	out := flag.String("out", "rec.cast", "asciicast file to write")
	script := flag.String("script", "", "step script to run")
	flag.Parse()
	if flag.NArg() == 0 {
		fmt.Fprintln(os.Stderr, "usage: castrec [flags] -- program [args...]")
		os.Exit(2)
	}
	if err := run(*cols, *rows, *cwd, *out, *script, flag.Args()); err != nil {
		fmt.Fprintln(os.Stderr, "castrec:", err)
		os.Exit(1)
	}
}

func run(cols, rows int, cwd, outPath, script string, args []string) (result error) {
	f, err := os.Create(outPath)
	if err != nil {
		return err
	}
	defer f.Close()
	r := &recorder{out: bufio.NewWriterSize(f, 1<<20), inject: outPath + ".inject"}
	hdr, err := json.Marshal(map[string]any{"version": 2, "width": cols, "height": rows, "timestamp": time.Now().Unix()})
	if err != nil {
		return err
	}
	if _, err := r.out.Write(append(hdr, '\n')); err != nil {
		return err
	}

	console, err := conpty.Open(cols, rows)
	if err != nil {
		return err
	}
	r.in = console.Input
	pi, err := console.Start(conpty.Process{CommandLine: windows.ComposeCommandLine(args), Directory: cwd})
	if err != nil {
		_ = r.in.Close()
		conpty.CloseAndDrain(console.Output, console.Close)
		return err
	}
	_ = windows.CloseHandle(pi.Thread)
	defer func() { _ = windows.CloseHandle(pi.Process) }()
	r.start = time.Now()

	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 1<<16)
		for {
			n, err := console.Output.Read(buf)
			if n > 0 {
				chunk := string(buf[:n])
				r.event("o", chunk)
				// Answer cursor position queries as a terminal does.
				if strings.Contains(chunk, "\x1b[6n") {
					r.send("\x1b[1;1R")
				}
			}
			if err != nil {
				return
			}
		}
	}()
	// Flush every two seconds so a running recording can be inspected.
	stopFlush := make(chan struct{})
	flushed := make(chan struct{})
	go func() {
		defer close(flushed)
		t := time.NewTicker(2 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				r.flush()
			case <-stopFlush:
				return
			}
		}
	}()
	defer func() {
		_ = windows.TerminateProcess(pi.Process, 0)
		_, _ = windows.WaitForSingleObject(pi.Process, 5000)
		_ = r.in.Close()
		console.Close()
		<-done
		_ = console.Output.Close()
		close(stopFlush)
		<-flushed
		r.flush()
		if result == nil {
			fmt.Println("wrote", outPath, time.Since(r.start).Round(time.Millisecond))
		}
	}()

	// Report window focus, as a focused terminal tab does.
	time.Sleep(300 * time.Millisecond)
	r.send("\x1b[I")
	_ = os.Remove(r.inject)
	if script != "" {
		data, err := os.ReadFile(script)
		if err != nil {
			return err
		}
		r.runSteps(string(data))
	}
	// Leave a short tail for the output reader before stopping the program.
	time.Sleep(500 * time.Millisecond)
	return nil
}
