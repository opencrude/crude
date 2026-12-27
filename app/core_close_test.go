package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crude/internal/logger"
)

// A shutdown that hangs ends the process, and the log tells what it waited
// for. Without this limit the person had to kill Crude.
func TestCoreThatCannotCloseEndsAtTheLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "core.log")
	lg, err := logger.OpenProcessLog(path)
	if err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	var c closeLimit
	defer c.stop()
	c.start(lg, 10*time.Millisecond, 200*time.Millisecond, func() { _ = lg.Close(); close(ended) })
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		t.Fatal("the core still waits")
	}
	text, _ := os.ReadFile(path)
	stacks, _ := os.ReadFile(logger.StacksPath(path))
	if !strings.Contains(string(text), "stop_slow") || !strings.Contains(string(text), "stop_forced") || !strings.Contains(string(stacks), "TestCoreThatCannotCloseEndsAtTheLimit") {
		t.Fatalf("log:\n%s\nstacks: %d bytes", text, len(stacks))
	}
}

func TestCoreThatClosesInTimeIsNotEnded(t *testing.T) {
	lg, err := logger.OpenProcessLog(filepath.Join(t.TempDir(), "core.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lg.Close() }()
	var c closeLimit
	c.stop() // a core that failed before it served has nothing to limit
	c.start(lg, 50*time.Millisecond, 50*time.Millisecond, func() { t.Error("ended a core that had closed") })
	c.stop()
	time.Sleep(150 * time.Millisecond)
}
