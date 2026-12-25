package commandrun

import (
	"os"
	"strconv"
	"strings"
	"testing"
)

// The computer ran out of memory in a command. The kernel must stop that, not
// Crude.
func TestCommandsYieldMemoryToCrude(t *testing.T) {
	raw, err := os.ReadFile("/proc/self/oom_score_adj")
	if err != nil {
		t.Skip(err)
	}
	own, _ := strconv.Atoi(strings.TrimSpace(string(raw)))
	m := New()
	t.Cleanup(m.CloseAndWait)
	// The value of a process that the command starts.
	info, err := m.Start("yield", "sleep 0.1; sh -c 'cat /proc/self/oom_score_adj'", t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	waitAsyncCommand(t, m, info.Handle)
	out, _, _, err := m.ReadOutputLimit(info.Handle, 0, 100)
	if got, _ := strconv.Atoi(strings.TrimSpace(out)); err != nil || got != min(1000, own+memoryYield) {
		t.Fatalf("a command has %q and Crude %d: %v", out, own, err)
	}
}
