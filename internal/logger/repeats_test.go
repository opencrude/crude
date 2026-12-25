package logger

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// One failure that returned every second filled a third of a real core.log and
// pushed out what happened before it. Copies are counted; other lines are not
// touched.
func TestProcessLogCountsCopiesInsteadOfWritingThem(t *testing.T) {
	path := filepath.Join(t.TempDir(), "core.log")
	log, err := OpenProcessLog(path)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 1000 {
		log.Warn("CORE", "inspection_failed", "elapsed", time.Duration(i+1001)*time.Millisecond)
	}
	log.Warn("REQUEST", "refused", "message", "database is locked")
	queueStack(log)
	queueStack(log)
	log.Stacks([]byte("goroutine 1 [running]:\nmain.main()"))
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if got := strings.Count(text, "inspection_failed"); got != 11 {
		t.Errorf("1000 copies left %d lines, want 4 and one for each of 8, 16 ... 512:\n%s", got, text)
	}
	for _, want := range []string{"repeated=512\n", "database is locked"} {
		if !strings.Contains(text, want) {
			t.Errorf("the log has no %q", want)
		}
	}
	if strings.Contains(text, "main.main") {
		t.Error("a goroutine dump is in the log, where it pushes out other lines")
	}
	stacks, err := os.ReadFile(StacksPath(path))
	if err != nil || !strings.Contains(string(stacks), "main.main()") {
		t.Errorf("the dump is not in the stacks file: %v %q", err, stacks)
	}
	if got := strings.Count(text, "stack line"); got != 2 {
		t.Errorf("text of several lines is a copy: %d", got)
	}
}

// queueStack queues one entry of several lines.
func queueStack(l *ProcessLog) {
	l.send(logLine{text: FormatEntry(time.Now(), "ERR!", "PANIC", "recovered") + "stack line\n"})
}

func TestCopiesCountAgainAfterAQuietTime(t *testing.T) {
	copies, now := repeats{}, time.Now()
	line := FormatEntry(now, "WARN", "CORE", "late")
	for range 7 {
		copies.admit(now, line)
	}
	if _, ok := copies.admit(now.Add(repeatQuiet+time.Second), line); !ok {
		t.Fatal("a failure that returned after a quiet time is not in the log")
	}
	for i := range 3 * repeatLines {
		copies.admit(now, fmt.Sprintf("t line %s\n", strings.Repeat("x", i)))
	}
	if len(copies) > repeatLines {
		t.Fatalf("the log remembers %d lines", len(copies))
	}
}

// The log of one long session grew without a limit: 11 MB in a day.
func TestSessionLogStaysBounded(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.log")
	w, err := NewBufferedWriter(path)
	if err != nil {
		t.Fatal(err)
	}
	line := strings.Repeat("x", 1<<20-1) + "\n"
	for range 20 {
		w.WriteString(line)
	}
	w.WriteString("the end\n")
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	var total int64
	entries, _ := os.ReadDir(filepath.Dir(path))
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			t.Fatal(err)
		}
		total += info.Size()
	}
	if len(entries) != 2 || total > 2*sessionLogRotateAbove {
		t.Errorf("%d files hold %d bytes", len(entries), total)
	}
	raw, err := os.ReadFile(path)
	if err != nil || !strings.HasSuffix(string(raw), "the end\n") {
		t.Errorf("the last line is not in the current file: %v", err)
	}
}
