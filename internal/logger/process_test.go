package logger

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func readProcessLog(t *testing.T, l *ProcessLog) string {
	t.Helper()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(l.Path())
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// One log read alone must name the process that wrote it, and lines keep
// their order; Flush puts queued lines on disk before a report reads them.
func TestProcessLogWritesHeaderAndLinesInOrder(t *testing.T) {
	l, err := OpenProcessLog(filepath.Join(t.TempDir(), "logs", "shell.log"))
	if err != nil {
		t.Fatal(err)
	}
	l.Header("shell", "v1.2.3", "build-id", "term", "xterm")
	l.Info("CONFIG", "settings_save", "scope", "application")
	l.Warn("CONFIG", "settings_save_failed", "error", "account change still running")
	l.Debug("CONFIG", "never written")
	if err := l.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	flushed, err := os.ReadFile(l.Path())
	if err != nil || !strings.Contains(string(flushed), "settings_save_failed") {
		t.Fatalf("Flush returned before the lines were on disk: %v\n%s", err, flushed)
	}
	text := readProcessLog(t, l)
	header := strings.Index(text, "[PROCESS] start role=shell version=v1.2.3 build=build-id")
	start := strings.Index(text, "settings_save scope=application")
	failed := strings.Index(text, `settings_save_failed error="account change still running"`)
	if header < 0 || start < header || failed < start {
		t.Fatalf("header or lines missing or out of order:\n%s", text)
	}
	if strings.Contains(text, "never written") {
		t.Fatal("a debug line reached the process log")
	}
	l.Info("CONFIG", "after close") // must not panic or reopen the file
}

func TestRotateProcessLogKeepsThePreviousRun(t *testing.T) {
	path := filepath.Join(t.TempDir(), "core.log")
	if err := RotateProcessLog(path, 10); err != nil {
		t.Fatal("a missing log must not fail:", err)
	}
	if err := os.WriteFile(path, []byte("small"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := RotateProcessLog(path, 10); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + ".1"); err == nil {
		t.Fatal("a small log was rotated")
	}
	if err := os.WriteFile(path, []byte("previous run is large"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := RotateProcessLog(path, 10); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(path + ".1"); err != nil || string(data) != "previous run is large" {
		t.Fatalf("the previous run was not kept: %q %v", data, err)
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("the large log stayed in place")
	}
}

// Shell logs are one file per process; old ones go, the current one and
// files of other kinds stay.
func TestPruneProcessLogsKeepsTheNewestAndTheCurrentLog(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	write := func(name string, age time.Duration) {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, now.Add(-age), now.Add(-age)); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 5 {
		write("shell-"+string(rune('a'+i))+".log", time.Duration(i+1)*time.Hour)
	}
	write("shell-current.log", 30*24*time.Hour) // old timestamp, still open
	write("shell-ancient.log", 20*24*time.Hour)
	write("core.log", 40*24*time.Hour)
	removed := PruneProcessLogs(dir, "shell-", "shell-current.log", 3, 14*24*time.Hour)
	var left []string
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		left = append(left, entry.Name())
	}
	want := "core.log shell-a.log shell-b.log shell-current.log"
	if got := strings.Join(left, " "); got != want || removed != 4 {
		t.Fatalf("removed %d, left %q, want %q", removed, got, want)
	}
}

func TestSlogHandlerWritesLibraryWarningsOnly(t *testing.T) {
	l, err := OpenProcessLog(filepath.Join(t.TempDir(), "core.log"))
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(SlogHandler(l, slog.LevelWarn)).WithGroup("mcp")
	log.Info("routine detail")
	log.Warn("server stopped", "name", "files")
	log.Error("cannot read reply")
	text := readProcessLog(t, l)
	if strings.Contains(text, "routine detail") {
		t.Fatal("a library information line was written")
	}
	if !strings.Contains(text, "WARN [LIBRARY] server stopped mcp.name=files") || !strings.Contains(text, "ERR! [LIBRARY] cannot read reply") {
		t.Fatalf("library warnings were not written:\n%s", text)
	}
}

//go:noinline
func failInsideRecoveredOperation(values map[string]int) {
	values["panic"] = 1
}

// A recovered panic turns into an error for the user. The log must still
// say where it happened, or the defect cannot be found.
func TestRecoveredPanicWritesTheStackOfThePanic(t *testing.T) {
	RecoveredPanic("without a log", "ignored") // a process without a log writes nothing
	l, err := OpenProcessLog(filepath.Join(t.TempDir(), "core.log"))
	if err != nil {
		t.Fatal(err)
	}
	SetProcessLog(l)
	t.Cleanup(func() { SetProcessLog(nil) })
	func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				RecoveredPanic("test operation", recovered)
			}
		}()
		failInsideRecoveredOperation(nil) // inject the runtime failure at the call site
	}()
	text := readProcessLog(t, l)
	for _, want := range []string{`ERR! [PANIC] recovered where="test operation" value="assignment to entry in nil map"`, "failInsideRecoveredOperation", "process_test.go"} {
		if !strings.Contains(text, want) {
			t.Fatalf("log is missing %q:\n%s", want, text)
		}
	}
}

func TestProcessLogStillRecordsAfterRotation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "core.log")
	if err := os.WriteFile(path, []byte(strings.Repeat("old evidence\n", ProcessLogRotateAbove/13)), 0o600); err != nil {
		t.Fatal(err)
	}
	l, err := OpenProcessLog(path)
	if err != nil {
		t.Fatal(err)
	}
	l.Error("CONFIG", "new_failure_after_rotation")
	text := readProcessLog(t, l)
	if !strings.Contains(text, "new_failure_after_rotation") || len(text) > 1024 {
		t.Fatalf("new failure was lost after rotation: %d bytes", len(text))
	}
	old, err := os.ReadFile(path + ".1")
	if err != nil || !strings.Contains(string(old), "old evidence") {
		t.Fatalf("previous evidence lost: %v", err)
	}
}

func TestProcessLogFlushDeadlineIncludesAFullQueue(t *testing.T) {
	l := &ProcessLog{lines: make(chan logLine, 1)}
	l.lines <- logLine{text: "writer is busy"}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if err := l.Flush(ctx); err != context.DeadlineExceeded {
		t.Fatalf("Flush with no writer = %v", err)
	}
}

func TestProcessLogPruningKeepsAnotherLiveShell(t *testing.T) {
	dir := t.TempDir()
	name := fmt.Sprintf("shell-20000101T000000Z-%d.log", os.Getpid())
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("live shell"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-30 * 24 * time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	PruneProcessLogs(dir, "shell-", "new-shell.log", 1, 24*time.Hour)
	if _, err := os.Stat(path); err != nil {
		t.Fatal("pruning deleted an active process log", err)
	}
}
