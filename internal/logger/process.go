package logger

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"runtime/pprof"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"crude/internal/crashlog"
)

// Process logs retain the current segment and one previous segment. They
// continue recording after rotation; a long-running core never stops logging.
const (
	ProcessLogRotateAbove = 4 << 20
	processLogQueue       = 1024
)

// ProcessLog is the diagnostic log of one Crude process: the core's core.log
// or one shell's log. Callers never wait for the disk: lines go through a
// bounded queue to one writer, so logging from the UI goroutine does no I/O
// there. Lost lines are counted and reported in the file.
type ProcessLog struct {
	path    string
	lines   chan logLine
	done    chan struct{}
	closed  atomic.Bool
	once    sync.Once
	dropped atomic.Int64
	mu      sync.RWMutex // excludes sends from the close of lines
	errMu   sync.Mutex
	err     error
}

type logLine struct {
	text  string
	dump  bool // goes to the stacks file, so it never pushes out log lines
	flush chan struct{}
}

// StacksPath is the file beside a process log that keeps its goroutine dumps.
func StacksPath(log string) string { return strings.TrimSuffix(log, ".log") + "-stacks.log" }

// OpenProcessLog appends to path, creating its folder. It does not rotate:
// call RotateProcessLog first while no other process writes the file.
func OpenProcessLog(path string) (*ProcessLog, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	l := &ProcessLog{path: path, lines: make(chan logLine, processLogQueue), done: make(chan struct{})}
	go l.run(file)
	return l, nil
}

// RotateProcessLog moves path to path.1 when it is larger than limit. The
// previous path.1 is replaced. Call it only when no process writes path.
func RotateProcessLog(path string, limit int64) error {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Size() <= limit {
		return nil
	}
	return os.Rename(path, path+".1")
}

func (l *ProcessLog) run(file *os.File) {
	defer close(l.done)
	info, err := file.Stat()
	l.recordError(err)
	var written int64
	if info != nil {
		written = info.Size()
	}
	write := func(text string) {
		if written+int64(len(text)) > ProcessLogRotateAbove {
			if err := rotateActiveLog(l.path); err != nil {
				l.recordError(err)
				return
			}
			written = 0
		}
		n, err := file.WriteString(text)
		written += int64(n)
		l.recordError(err)
	}
	copies := repeats{}
	for line := range l.lines {
		if lost := l.dropped.Swap(0); lost > 0 {
			write(FormatEntry(time.Now(), "WARN", "LOG", "lines_dropped", "count", lost))
		}
		if line.dump {
			l.recordError(appendStacks(StacksPath(l.path), line.text))
		} else if line.text != "" {
			if text, ok := copies.admit(time.Now(), line.text); ok {
				write(text)
			}
		}
		if line.flush != nil {
			l.recordError(file.Sync())
			close(line.flush)
		}
	}
	if lost := l.dropped.Swap(0); lost > 0 {
		write(FormatEntry(time.Now(), "WARN", "LOG", "lines_dropped", "count", lost))
	}
	l.recordError(errors.Join(file.Sync(), file.Close()))
}

// rotateActiveLog keeps the descriptor's inode so a spawned core's stderr
// keeps writing to core.log too. Only the writer goroutine does this disk I/O.
func rotateActiveLog(path string) error {
	before, err := os.Open(path)
	if err != nil {
		return err
	}
	previous, err := os.OpenFile(path+".1", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		_ = before.Close()
		return err
	}
	_, copyErr := io.Copy(previous, before)
	err = errors.Join(copyErr, before.Close(), previous.Sync(), previous.Close())
	if err != nil {
		return err
	}
	return os.Truncate(path, 0)
}

// appendStacks adds one dump with its time. Dumps are rare, so the file is
// open only while it is written.
func appendStacks(path, text string) error {
	if err := RotateProcessLog(path, ProcessLogRotateAbove); err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(file, "%s [STACKS] pid=%d\n%s\n", time.Now().Format(entryTime), os.Getpid(), text)
	return errors.Join(err, file.Close())
}

func (l *ProcessLog) recordError(err error) {
	if err == nil {
		return
	}
	l.errMu.Lock()
	if l.err == nil {
		l.err = err
	}
	l.errMu.Unlock()
}

func (l *ProcessLog) writeError() error {
	l.errMu.Lock()
	defer l.errMu.Unlock()
	return l.err
}

func (l *ProcessLog) send(line logLine) bool {
	if l == nil {
		return false
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	if l.closed.Load() {
		return false
	}
	select {
	case l.lines <- line:
		return true
	default:
		l.dropped.Add(1)
		return false
	}
}

func (l *ProcessLog) log(level, tag, msg string, pairs ...any) {
	l.send(logLine{text: FormatEntry(time.Now(), level, tag, msg, pairs...)})
}

// Info queues an informational line without waiting for disk I/O.
func (l *ProcessLog) Info(tag, msg string, pairs ...any) { l.log("INFO", tag, msg, pairs...) }

// Warn queues a warning line without waiting for disk I/O.
func (l *ProcessLog) Warn(tag, msg string, pairs ...any) { l.log("WARN", tag, msg, pairs...) }

// Error queues an error line without waiting for disk I/O.
func (l *ProcessLog) Error(tag, msg string, pairs ...any) { l.log("ERR!", tag, msg, pairs...) }

// Debug discards debug lines; process logs retain failure evidence, not a trace.
func (l *ProcessLog) Debug(string, string, ...any) {}

// Stacks queues a goroutine dump for the stacks file beside this log.
func (l *ProcessLog) Stacks(dump []byte) { l.send(logLine{text: string(dump), dump: true}) }

// Path is the file this log writes.
func (l *ProcessLog) Path() string {
	if l == nil {
		return ""
	}
	return l.path
}

// Flush waits until every queued line is on disk, or ctx ends.
func (l *ProcessLog) Flush(ctx context.Context) error {
	if l == nil {
		return nil
	}
	flushed := make(chan struct{})
	l.mu.RLock()
	if l.closed.Load() {
		l.mu.RUnlock()
		return l.writeError()
	}
	select {
	case l.lines <- logLine{flush: flushed}:
		l.mu.RUnlock()
	case <-ctx.Done():
		l.mu.RUnlock()
		return ctx.Err()
	}
	select {
	case <-flushed:
		return l.writeError()
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Close writes the queued lines and closes the file. Later lines are dropped.
func (l *ProcessLog) Close() error {
	if l == nil {
		return nil
	}
	l.once.Do(func() {
		l.mu.Lock()
		l.closed.Store(true)
		close(l.lines)
		l.mu.Unlock()
	})
	<-l.done
	process.CompareAndSwap(l, nil)
	return l.writeError()
}

// Header writes the facts that identify this process, so one log read alone
// names the build, platform and terminal that produced it.
func (l *ProcessLog) Header(role, version, build string, extra ...any) {
	pairs := []any{"role", role, "version", version, "build", build, "pid", os.Getpid(),
		"os", runtime.GOOS + "/" + runtime.GOARCH, "go", runtime.Version()}
	l.Info("PROCESS", "start", append(pairs, extra...)...)
}

// PruneProcessLogs removes the oldest files in dir that match prefix*.log
// beyond keep, and any older than maxAge. The file named current is kept.
// A file that another process still holds open on Windows is left alone.
func PruneProcessLogs(dir, prefix, current string, keep int, maxAge time.Duration) int {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	type item struct {
		name string
		mod  time.Time
	}
	var items []item
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, ".log") || name == filepath.Base(current) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		// A process can outlive many newer shells. Never unlink its active
		// log on Unix, where removing an open file would otherwise succeed.
		stem := strings.TrimSuffix(name, ".log")
		if _, after, ok := strings.CutLast(stem, "-"); ok {
			if pid, err := strconv.Atoi(after); err == nil && crashlog.ProcessRunning(pid) {
				continue
			}
		}
		items = append(items, item{name, info.ModTime()})
	}
	slices.SortFunc(items, func(a, b item) int { return b.mod.Compare(a.mod) })
	removed := 0
	cutoff := time.Now().Add(-maxAge)
	for i, it := range items {
		// The current file counts as one of the kept files.
		if i+1 < keep && it.mod.After(cutoff) {
			continue
		}
		if os.Remove(filepath.Join(dir, it.name)) == nil {
			removed++
		}
	}
	return removed
}

// GoroutineDump returns the goroutines of this process, grouped by identical
// stack, at most limit bytes. It runs while the program runs; it is safe to
// call while another goroutine is stuck.
func GoroutineDump(limit int) []byte {
	var dump strings.Builder
	if profile := pprof.Lookup("goroutine"); profile != nil {
		_ = profile.WriteTo(&dump, 1)
	}
	text := dump.String()
	if len(text) > limit {
		text = text[:limit] + "\n[goroutine dump truncated]\n"
	}
	return []byte(text)
}

// SlogHandler writes library log records at level and above to a process
// log. Libraries that use slog would otherwise print into the terminal UI or
// be discarded.
func SlogHandler(l *ProcessLog, level slog.Level) slog.Handler {
	return &slogHandler{log: l, level: level}
}

type slogHandler struct {
	log   *ProcessLog
	level slog.Level
	attrs []any
	group string
}

func (h *slogHandler) Enabled(_ context.Context, level slog.Level) bool { return level >= h.level }

func (h *slogHandler) Handle(_ context.Context, record slog.Record) error {
	pairs := slices.Clone(h.attrs)
	record.Attrs(func(a slog.Attr) bool {
		pairs = append(pairs, h.key(a.Key), a.Value.String())
		return true
	})
	level := "INFO"
	switch {
	case record.Level >= slog.LevelError:
		level = "ERR!"
	case record.Level >= slog.LevelWarn:
		level = "WARN"
	}
	h.log.send(logLine{text: FormatEntry(record.Time, level, "LIBRARY", record.Message, pairs...)})
	return nil
}

func (h *slogHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	next := *h
	next.attrs = slices.Clone(h.attrs)
	for _, a := range attrs {
		next.attrs = append(next.attrs, h.key(a.Key), a.Value.String())
	}
	return &next
}

func (h *slogHandler) WithGroup(name string) slog.Handler {
	next := *h
	next.group = h.key(name)
	return &next
}

func (h *slogHandler) key(name string) string {
	if h.group == "" {
		return name
	}
	return h.group + "." + name
}

// process is the log that RecoveredPanic writes: core.log in the core, the
// shell's own log in a shell.
var process atomic.Pointer[ProcessLog]

// SetProcessLog makes l the log of this process for RecoveredPanic.
func SetProcessLog(l *ProcessLog) { process.Store(l) }

// recoveredStackLimit bounds the stack of one recovered panic.
const recoveredStackLimit = 64 << 10

// RecoveredPanic writes a panic that a recover call turned into an error, a
// restart or an uncertain result, with the stack of the goroutine that
// panicked. Without it a recovered panic leaves only its value, not where it
// happened. Call it in the deferred function that called recover, where the
// stack is still the panicking one. A process without a log writes nothing.
func RecoveredPanic(where string, value any) {
	l := process.Load()
	if l == nil {
		return
	}
	stack := debug.Stack()
	if len(stack) > recoveredStackLimit {
		stack = append(stack[:recoveredStackLimit:recoveredStackLimit], "\n[stack truncated]"...)
	}
	l.send(logLine{text: FormatEntry(time.Now(), "ERR!", "PANIC", "recovered", "where", where, "value", fmt.Sprint(value)) + string(stack) + "\n"})
}
