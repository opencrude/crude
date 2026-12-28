package commandrun

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// A build of an agent filled every core, and the window of Crude waited for
// the CPU. A command and every process that it starts must give way to Crude.
func TestCommandsYieldTheCPUToCrude(t *testing.T) {
	want := fmt.Sprintf("priority=%d;", yieldedPriority())
	// A shell starts the helper, so the helper shows what children inherit.
	line, shell := interactiveContractCommand("priority")
	m := New()
	t.Cleanup(m.CloseAndWait)
	for _, tty := range []bool{false, true} {
		t.Run(fmt.Sprintf("tty=%v", tty), func(t *testing.T) {
			result, err := m.StartInteractive(t.Context(), InteractiveOptions{Command: line, Shell: shell, TTY: tty}, 20*time.Second, 4000)
			if err != nil || !strings.Contains(result.Output, want) {
				t.Fatalf("a command runs with %q, want %q: %v", result.Output, want, err)
			}
		})
	}
	pipe := func(start func(*exec.Cmd) (func() error, func() error, error)) string {
		t.Helper()
		cmd := exec.Command(os.Args[0], "-test.run=^TestInteractiveContractHelperProcess$")
		cmd.Env = append(os.Environ(), "CRUDE_INTERACTIVE_CONTRACT_HELPER=priority")
		var output bytes.Buffer
		cmd.Stdout = &output
		_, wait, err := start(cmd)
		if err != nil {
			t.Fatal(err)
		}
		if err := wait(); err != nil {
			t.Fatal(err)
		}
		return output.String()
	}
	if got := pipe(StartAgentPipeCommand); got != want {
		t.Errorf("the program of an agent runs with %q, want %q", got, want)
	}
	// A tool server or a notebook answers the person, so it keeps its share.
	if got, want := pipe(StartPipeCommand), fmt.Sprintf("priority=%d;", ownPriority()); got != want {
		t.Errorf("a tool server runs with %q, want %q", got, want)
	}
}
