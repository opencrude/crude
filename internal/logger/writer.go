package logger

import (
	"bufio"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// BufferedWriter is a thread-safe, periodically-flushed file writer.
// It batches writes in a 4KB buffer and flushes every 2 seconds
// to minimize I/O overhead during high-frequency logging.
// Above sessionLogRotateAbove the file moves to path.1, replacing the older
// one, so a session that lives for months keeps a bounded log.
type BufferedWriter struct {
	mu      sync.Mutex
	path    string
	file    *os.File
	buf     *bufio.Writer
	written int64
	done    chan struct{}
}

const sessionLogRotateAbove = 8 << 20

// NewBufferedWriter creates a buffered writer for the given file path.
func NewBufferedWriter(path string) (*BufferedWriter, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	w := &BufferedWriter{
		path: path,
		file: f,
		buf:  bufio.NewWriterSize(f, 4096),
		done: make(chan struct{}),
	}
	if info, err := f.Stat(); err == nil {
		w.written = info.Size()
	}
	go w.flushLoop()
	return w, nil
}

// Write appends a string to the buffer. Thread-safe.
func (w *BufferedWriter) Write(s string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.written+int64(len(s)) > sessionLogRotateAbove {
		w.rotateLocked()
	}
	n, _ := w.buf.WriteString(s)
	w.written += int64(n)
}

// rotateLocked starts a new file. When that fails, the log continues in the
// file that it has and tries again after another sessionLogRotateAbove.
func (w *BufferedWriter) rotateLocked() {
	w.written = 0
	_ = w.buf.Flush()
	// Windows cannot rename an open file, so close it first.
	_ = w.file.Close()
	_ = os.Rename(w.path, w.path+".1")
	file, err := os.OpenFile(w.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	w.file = file
	w.buf.Reset(file)
}

// WriteString appends a string to the buffer. Thread-safe. Alias for Write.
func (w *BufferedWriter) WriteString(s string) {
	w.Write(s)
}

// Flush forces buffered data to disk. Thread-safe.
func (w *BufferedWriter) Flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf.Flush()
}

// Close signals the flush goroutine to stop, flushes, and closes the file.
func (w *BufferedWriter) Close() error {
	close(w.done)
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf.Flush()
	return w.file.Close()
}

func (w *BufferedWriter) flushLoop() {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			w.Flush()
		case <-w.done:
			return
		}
	}
}
