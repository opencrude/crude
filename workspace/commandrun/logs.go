package commandrun

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"crude/types/command"
)

const maxJobLogs = 4

type jobLogs struct {
	dir   string
	names []string
	files map[string]*os.File
	mu    sync.RWMutex
	final map[string]int64 // observed end offsets when the owned process tree settles
}

// prepareJobLogs creates fresh files and retains their descriptors. No read can
// resolve a path printed by the process or follow a replaced name. The command
// may use ordinary shell, program, or guest redirection into these files.
func prepareJobLogs(tempDir string, names []string) (*jobLogs, error) {
	if len(names) == 0 {
		return nil, nil
	}
	if len(names) > maxJobLogs || tempDir == "" {
		return nil, errors.New("name at most four logs for a command with a session temporary directory")
	}
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		key := strings.ToLower(name)
		if !jobLogName(name) || seen[key] {
			return nil, errors.New("give each job log a unique file name with letters, digits, dots, dashes or underscores; do not include a path")
		}
		seen[key] = true
	}
	dir, err := os.MkdirTemp(tempDir, "job-logs-")
	if err != nil {
		return nil, fmt.Errorf("create job log directory: %w", err)
	}
	logs := &jobLogs{dir: dir, names: slices.Clone(names), files: make(map[string]*os.File, len(names))}
	for _, name := range names {
		f, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if err != nil {
			logs.discardUnstarted()
			return nil, fmt.Errorf("create job log: %w", err)
		}
		logs.files[name] = f
	}
	return logs, nil
}

func jobLogName(name string) bool {
	if len(name) == 0 || len(name) > 96 || name[0] == '.' || strings.HasSuffix(name, ".") || !filepath.IsLocal(name) {
		return false
	}
	for _, c := range name {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '.', c == '-', c == '_':
		default:
			return false
		}
	}
	return true
}

func (l *jobLogs) close() {
	if l != nil {
		for _, f := range l.files {
			_ = f.Close()
		}
	}
}

func (l *jobLogs) seal() {
	if l == nil {
		return
	}
	final := make(map[string]int64, len(l.files))
	for name, f := range l.files {
		if stat, err := f.Stat(); err == nil {
			final[name] = stat.Size()
		}
	}
	l.mu.Lock()
	l.final = final
	l.mu.Unlock()
}

func (l *jobLogs) limitSize(name string, size int64) int64 {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if l.final != nil {
		return min(size, l.final[name])
	}
	return size
}

func (l *jobLogs) discardUnstarted() {
	if l != nil {
		l.close()
		for name := range l.files {
			_ = os.Remove(filepath.Join(l.dir, name))
		}
		_ = os.Remove(l.dir)
	}
}

func (st *asyncCmdState) snapshotInfo() Info {
	info := st.info
	if st.logs != nil {
		info.LogFiles = slices.Clone(st.logs.names)
	}
	return info
}

// LogPage reads a range of a job's declared log, independently of stdout and
// stderr. It never advances another reader, consults a new path, or waits for
// the command. A reader following a truncated file starts again at byte zero.
func (m *Manager) LogPage(ref Ref, name string, sinceByte, maxBytes int, tail bool) (OutputPage, error) {
	if sinceByte < 0 {
		return OutputPage{}, errors.New("job log cursor cannot be negative")
	}
	m.mu.Lock()
	state := m.commands[ref.Handle]
	m.mu.Unlock()
	if state == nil {
		return OutputPage{}, ErrAsyncCommandNotFound
	}
	state.mu.Lock()
	info, logs := state.info, state.logs
	state.mu.Unlock()
	if !ref.matches(info) {
		return OutputPage{}, ErrAsyncCommandReplaced
	}
	if logs == nil || logs.files[name] == nil {
		return OutputPage{}, errors.New("this job did not declare that log file")
	}
	f := logs.files[name]
	stat, err := f.Stat()
	if err != nil {
		return OutputPage{}, fmt.Errorf("read job log: %w", err)
	}
	size := logs.limitSize(name, stat.Size())
	if size > int64(int(^uint(0)>>1)) {
		return OutputPage{}, errors.New("job log is too large to address on this host")
	}
	total := int(size)
	limit := normalizeOutputLimit(maxBytes)
	start := sinceByte
	if start > total {
		start = 0
	}
	if tail {
		start = max(0, total-limit)
	}
	data := make([]byte, min(limit, total-start))
	end := start
	if len(data) > 0 {
		n, err := f.ReadAt(data, int64(start))
		if err != nil && !errors.Is(err, io.EOF) {
			return OutputPage{}, fmt.Errorf("read job log: %w", err)
		}
		data = data[:n]
		end += n
		if n == 0 {
			// A truncation can race the read; do not make a viewer spin
			// on the size reported before the producer truncated it.
			total = end
		}
	}
	descriptor := command.OutputDescriptor{Handle: ref.Handle, Status: info.Status, TotalBytes: total}
	if len(data) > 0 {
		descriptor.ShownRanges = []command.OutputRange{{StartByte: start, EndByte: end}}
	}
	text, encoding := commandOutputPayload(string(data))
	return OutputPage{Command: info.Command, CWD: info.CWD, Source: name, Descriptor: descriptor,
		SinceByte: start, NextByte: end, HasMore: end < total, OutputEncoding: encoding, Output: text}, nil
}
