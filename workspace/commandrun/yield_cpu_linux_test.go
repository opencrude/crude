package commandrun

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// Linux can share the CPU between sessions first. A command in a terminal has
// its own session, so its nice value alone changes nothing for Crude.
func TestTerminalCommandLowersItsSession(t *testing.T) {
	if _, err := os.Stat("/proc/self/autogroup"); err != nil {
		t.Skip("this kernel has no session groups")
	}
	m := New()
	defer m.CloseAndWait()
	want := fmt.Sprintf("nice %d", yieldedPriority())
	var raw []byte
	// The kernel accepts one change in 100 ms from all users without rights.
	for range 10 {
		first, err := m.StartInteractive(t.Context(), InteractiveOptions{Command: "read line", Shell: shTestShell, TTY: true}, time.Millisecond, 1000)
		if err != nil || first.SessionID == 0 {
			t.Fatalf("launch: %+v %v", first, err)
		}
		if raw, err = os.ReadFile(fmt.Sprintf("/proc/%d/autogroup", first.PID)); err != nil {
			t.Fatal(err)
		}
		if strings.HasSuffix(strings.TrimSpace(string(raw)), want) {
			return
		}
		time.Sleep(150 * time.Millisecond)
	}
	t.Fatalf("the session has %q, want %q", raw, want)
}
