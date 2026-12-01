package crashlog

import (
	"bufio"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"crude/internal/buildinfo"
)

// Abandoned is a report file that holds only its header and whose process
// has ended. The process was stopped without a clean exit: a closed terminal
// window, a forced stop or a power loss. It is not a crash report.
type Abandoned struct {
	Role    string
	PID     int
	Started time.Time
	Version string
}

// PruneAbandoned removes header-only reports of processes that no longer
// run and returns them, so the caller logs one line for each instead of
// leaving files that prove nothing. A report with crash text is never
// removed, and a report whose process cannot be checked is kept.
func PruneAbandoned(home string) []Abandoned {
	dir := filepath.Join(home, buildinfo.DataDir(), "crashes")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	own := ""
	if r := active.Load(); r != nil {
		own = filepath.Base(r.path)
	}
	var removed []Abandoned
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || name == own || !strings.HasSuffix(name, ".log") ||
			!strings.HasPrefix(name, "tui-") && !strings.HasPrefix(name, "core-") {
			continue
		}
		path := filepath.Join(dir, name)
		report, ok := readHeaderOnly(path)
		if !ok || report.PID <= 0 || report.PID == os.Getpid() || processRunning(report.PID, report.Started) {
			continue
		}
		if os.Remove(path) == nil {
			removed = append(removed, report)
		}
	}
	return removed
}

// readHeaderOnly parses a report that holds nothing after its header.
func readHeaderOnly(path string) (Abandoned, bool) {
	var report Abandoned
	f, err := os.Open(path)
	if err != nil {
		return report, false
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || info.Size() > 4096 {
		return report, false
	}
	scanner := bufio.NewScanner(f)
	lines := 0
	blank := false
	for scanner.Scan() {
		line := scanner.Text()
		lines++
		if blank {
			// Text after the blank line that ends the header is crash output.
			return report, false
		}
		switch {
		case lines == 1:
			role, ok := strings.CutPrefix(line, "Crude ")
			role, ok2 := strings.CutSuffix(role, " crash report")
			if !ok || !ok2 {
				return report, false
			}
			report.Role = role
		case line == "":
			blank = true
		case strings.HasPrefix(line, "Started: "):
			report.Started, _ = time.Parse(time.RFC3339Nano, strings.TrimPrefix(line, "Started: "))
		case strings.HasPrefix(line, "PID: "):
			report.PID, _ = strconv.Atoi(strings.TrimPrefix(line, "PID: "))
		case strings.HasPrefix(line, "Version: "):
			report.Version = strings.TrimPrefix(line, "Version: ")
		}
	}
	return report, scanner.Err() == nil && blank && !report.Started.IsZero()
}

// ProcessRunning conservatively reports whether pid is still alive. An
// inaccessible process is alive for retention decisions. PID reuse can keep
// an old log longer, but cannot delete a running process's evidence.
func ProcessRunning(pid int) bool { return pid > 0 && processRunning(pid, time.Time{}) }
