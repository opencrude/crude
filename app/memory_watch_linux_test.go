package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"crude/internal/logger"
)

// Crude went down with a stress test that filled the memory, and its log ended
// without a word. The log must name the shortage and the process behind it
// before the end, once and not every two seconds.
func TestMemoryWatchNamesTheProcessBeforeTheSystemActs(t *testing.T) {
	proc, group := t.TempDir(), t.TempDir()
	write := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	available := func(mb int) {
		write(filepath.Join(proc, "meminfo"), fmt.Sprintf("MemTotal: %d kB\nMemFree: 1 kB\nMemAvailable: %d kB\n", 24<<20, mb<<10))
	}
	write(filepath.Join(group, "cgroup.procs"), "10\n11\n12\n")
	write(filepath.Join(group, "memory.events"), "low 0\noom 0\noom_kill 0\n")
	write(filepath.Join(proc, "10", "statm"), "900 100 1\n")
	write(filepath.Join(proc, "10", "comm"), "crude\n")
	write(filepath.Join(proc, "11", "statm"), "900000 500000 1\n")
	write(filepath.Join(proc, "11", "comm"), "syntax.test\n")

	path := filepath.Join(t.TempDir(), "core.log")
	log, err := logger.OpenProcessLog(path)
	if err != nil {
		t.Fatal(err)
	}
	watch := memoryWatch{proc: proc, group: group, log: log}
	for _, mb := range []int{9000, 900, 890, 880, 300, 290} {
		available(mb)
		watch.sample()
	}
	write(filepath.Join(group, "memory.events"), "low 0\noom 1\noom_kill 1\n")
	watch.sample()
	available(9000)
	watch.sample()
	watch.sample()
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for want, count := range map[string]int{
		"[MEMORY] low available_mb=900 total_mb=24576 largest=syntax.test largest_pid=11": 1,
		"[MEMORY] low": 2,
		"[MEMORY] process_stopped_by_system count=1": 1,
		"[MEMORY] recovered":                         1,
	} {
		if got := strings.Count(text, want); got != count {
			t.Errorf("%q is there %d times, want %d:\n%s", want, got, count, text)
		}
	}
}
