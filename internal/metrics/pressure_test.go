package metrics

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"crude/internal/logger"
)

func TestPressureLogNamesStalledWorkersBeforeExit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "process.log")
	log, err := logger.OpenProcessLog(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	old := slog.Default()
	t.Cleanup(func() { slog.SetDefault(old) })
	slog.SetDefault(slog.New(logger.SlogHandler(log, slog.LevelWarn)))
	var w pressureWatch
	now := time.Now()
	if n := testing.AllocsPerRun(100, func() { w.observe(now, 120, 128<<20, 64<<20, 240<<20) }); n != 0 {
		t.Fatalf("normal samples allocated %v times", n)
	}
	release := make(chan struct{})
	defer close(release)
	var started sync.WaitGroup
	for range 512 {
		started.Add(1)
		go func() { started.Done(); pressureBlockedWorker(release) }()
	}
	started.Wait()
	w.observe(now, 634, 132<<20, 68<<20, 245<<20)
	for i := range 10 {
		w.observe(now.Add(time.Duration(i)*time.Second), 675, 133<<20, 70<<20, 246<<20)
	}
	w.observe(now.Add(12*time.Second), 1360, 390<<20, 246<<20, 440<<20)
	if err := log.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if strings.Count(text, "runtime_pressure ") != 2 || !strings.Contains(text, "goroutines=634") || !strings.Contains(text, "goroutines=1360") || !strings.Contains(text, "pressureBlockedWorker") || !strings.Contains(text, "allocation_stack=") || strings.Contains(text, filepath.Dir(path)) {
		t.Fatalf("missing, repetitive or unsafe pressure evidence: %s", text)
	}
}

func pressureBlockedWorker(release <-chan struct{}) { <-release }

func BenchmarkRuntimePressureNormal(b *testing.B) {
	var w pressureWatch
	now := time.Now()
	b.ReportAllocs()
	for b.Loop() {
		w.observe(now, 120, 128<<20, 64<<20, 240<<20)
	}
}

func BenchmarkRuntimePressureCapture(b *testing.B) {
	release := make(chan struct{})
	defer close(release)
	var started sync.WaitGroup
	for range 512 {
		started.Add(1)
		go func() { started.Done(); pressureBlockedWorker(release) }()
	}
	started.Wait()
	b.ReportAllocs()
	for b.Loop() {
		commonStack()
		largestAllocation()
	}
}
