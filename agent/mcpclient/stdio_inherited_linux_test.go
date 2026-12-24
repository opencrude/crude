package mcpclient

import (
	"fmt"
	"os"
	"os/exec"
	"testing"
)

func TestStdioCloseJoinsInheritedStderr(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := exec.Command(executable, "-test.run=^TestBoundedStdioHelper$")
	command.Env = append(stdioBaseEnvironment(), "CRUDE_MCP_BOUND_HELPER=graceful", "GORACE=atexit_sleep_ms=0")
	tail := newStderrTail()
	transport := &boundedCommandTransport{command: command, stderr: tail}
	connection, err := transport.Connect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = connection.Close() }()

	// Stand in for a detached descendant without ever starting an orphan.
	held, err := os.OpenFile(fmt.Sprintf("/proc/%d/fd/2", command.Process.Pid), os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Close() }()
	if _, err := held.WriteString("last diagnostic\n"); err != nil {
		t.Fatal(err)
	}
	if err := connection.Close(); err != nil {
		t.Fatal(err)
	}
	if !tail.ended() || tail.Text(0) != "last diagnostic" {
		t.Fatalf("reader outlived close or lost diagnostics: ended=%v tail=%q", tail.ended(), tail.Text(0))
	}
}
