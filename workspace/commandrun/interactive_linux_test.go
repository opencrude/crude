package commandrun

import (
	"fmt"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestInteractiveExecSettlesWithInheritedPTY(t *testing.T) {
	m := New()
	defer m.CloseAndWait()
	first, err := m.StartInteractive(t.Context(), InteractiveOptions{
		Command: `read line; printf 'leader-done'`, Shell: shTestShell, TTY: true,
	}, time.Millisecond, 1000)
	if err != nil || first.SessionID == 0 {
		t.Fatalf("launch: %+v %v", first, err)
	}
	// Hold a copy of the slave as a detached descendant would, without
	// starting an orphan or granting this test a controlling terminal.
	held, err := os.OpenFile(fmt.Sprintf("/proc/%d/fd/1", first.PID), os.O_WRONLY|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Close() }()
	result, err := m.WriteInteractive(t.Context(), first.SessionID, "finish\n", 3*commandPipeGrace, 1000, nil)
	if err != nil || result.ExitCode == nil || *result.ExitCode != 0 || !strings.Contains(result.Output, "leader-done") {
		t.Fatalf("inherited PTY prevented settlement: %+v %v", result, err)
	}
}
