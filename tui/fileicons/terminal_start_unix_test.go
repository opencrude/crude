//go:build !windows

package fileicons

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A face that came after the terminal started is not drawn by it yet.
func TestFontInstalledAfterTheTerminalStartedWaits(t *testing.T) {
	proc := t.TempDir()
	boot := time.Now().Add(-time.Hour).Truncate(time.Second)
	writeFile(t, filepath.Join(proc, "stat"), fmt.Sprintf("cpu 1 2 3\nbtime %d\nprocesses 9\n", boot.Unix()))
	process := func(pid, parent, terminal int, after time.Duration) {
		fields := []string{"S", fmt.Sprint(parent), "1", "1", fmt.Sprint(terminal)}
		fields = append(fields, strings.Fields(strings.Repeat("0 ", 14))...)
		fields = append(fields, fmt.Sprint(int64(after/(10*time.Millisecond))), "0")
		writeFile(t, filepath.Join(proc, fmt.Sprint(pid), "stat"), fmt.Sprintf("%d (a (b) c) %s\n", pid, strings.Join(fields, " ")))
	}
	process(40, 30, 34816, 50*time.Minute) // crude
	process(30, 20, 34816, 40*time.Minute) // the shell
	process(20, 1, 0, 30*time.Minute)      // the terminal
	start := terminalStart(proc, 40)
	if want := boot.Add(30 * time.Minute); !start.Equal(want) {
		t.Fatalf("the terminal started at %v, want %v", start, want)
	}
	if !terminalStart(proc, 20).IsZero() || !terminalStart(proc, 99).IsZero() {
		t.Fatal("a start was guessed")
	}
	face := filepath.Join(t.TempDir(), "face.ttf")
	writeFile(t, face, "font")
	for _, tc := range []struct {
		after time.Duration
		newer bool
	}{{-time.Minute, false}, {time.Minute, true}} {
		at := start.Add(tc.after)
		if err := os.Chtimes(face, at, at); err != nil {
			t.Fatal(err)
		}
		if newerThan(face, start) != tc.newer || newerThan(face, time.Time{}) {
			t.Fatalf("a face from %v after the start: newer=%v", tc.after, newerThan(face, start))
		}
	}
}
