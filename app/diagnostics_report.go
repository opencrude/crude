package app

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"crude/core"
	"crude/core/coreprotocol"
	"crude/internal/buildinfo"
	"crude/internal/logger"
	"crude/internal/perfdata"
)

// A diagnostics report is one zip file that a tester can send without
// knowing where Crude keeps its files. Every part is bounded: a report never
// copies a whole history or explicitly includes conversation databases,
// request dumps or project files. Logs and crash text need review before sharing.
const (
	reportLogTail       = 4 << 20
	reportCrashLimit    = 2 << 20
	reportSessionTail   = 2 << 20
	reportShellLogs     = 5
	reportCrashes       = 10
	reportCrashAge      = 30 * 24 * time.Hour
	reportSessions      = 3
	reportCoreTimeout   = 5 * time.Second
	reportGoroutineSize = 2 << 20
)

// DiagnosticsShell is what an interactive shell adds to its report: its own
// log and its goroutines. The command line has neither.
type DiagnosticsShell struct {
	Log         *logger.ProcessLog
	Attachment  string
	CoreVersion string
}

// WriteDiagnosticsReport saves a report under the reports folder and returns
// its path. It reads the running core when one answers, and never starts one.
func WriteDiagnosticsReport(ctx context.Context, home string, shell *DiagnosticsShell) (string, error) {
	dir := perfdata.ReportsDir(home)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if shell != nil && shell.Log != nil {
		flushCtx, cancel := context.WithTimeout(ctx, time.Second)
		_ = shell.Log.Flush(flushCtx)
		cancel()
	}
	name := "crude-diagnostics-" + time.Now().UTC().Format("20060102T150405.000000000Z") + ".zip"
	path := filepath.Join(dir, name)
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	archive := zip.NewWriter(file)
	report := &diagnosticsArchive{zip: archive}
	var summary strings.Builder
	writeReportSummary(ctx, &summary, home, shell, report)
	report.text("summary.txt", summary.String())
	report.text("README.txt", diagnosticsReadme)
	err = errors.Join(report.err, archive.Close(), file.Sync(), file.Close())
	if err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return path, nil
}

const diagnosticsReadme = `This file helps the Crude developers find a problem.

Start with timeline.txt: it shows what the user did, what Crude refused and
what failed, in the order in which it happened.

It holds Crude's own logs, crash reports, the last sessions' technical logs,
the running processes' goroutine lists, a performance report and your
settings with credential and executable-input fields removed. It does not
include conversation databases, full request dumps or project files.

Logs, error messages and crash text can still contain private information,
including folder names or values received from another program. Read the
files before you share this report. Nothing is uploaded automatically.
`

type diagnosticsArchive struct {
	zip *zip.Writer
	err error
}

func (a *diagnosticsArchive) text(name, text string) { a.bytes(name, []byte(text)) }

func (a *diagnosticsArchive) bytes(name string, data []byte) {
	if a.err != nil {
		return
	}
	w, err := a.zip.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: time.Now()})
	if err == nil {
		_, err = w.Write(data)
	}
	a.err = err
}

// tail copies at most limit bytes from the end of path. It reports whether
// the file was there.
func (a *diagnosticsArchive) tail(name, path string, limit int64) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	var prefix []byte
	if info.Size() > limit {
		if _, err := f.Seek(info.Size()-limit, io.SeekStart); err != nil {
			return false
		}
		prefix = fmt.Appendf(nil, "[first %d bytes not included]\n", info.Size()-limit)
	}
	data, err := io.ReadAll(io.LimitReader(f, limit))
	if err != nil {
		return false
	}
	a.bytes(name, append(prefix, data...))
	return true
}

func writeReportSummary(ctx context.Context, b *strings.Builder, home string, shell *DiagnosticsShell, report *diagnosticsArchive) {
	fmt.Fprintf(b, "Crude diagnostics report\nCreated: %s\n\n", time.Now().Format(time.RFC3339))
	fmt.Fprintf(b, "This program: %s\nBuild: %s\nSource: %s\nPlatform: %s/%s, %s\n", buildinfo.VersionString(),
		buildinfo.ExecutableID(), buildinfo.ProtocolBuild, runtime.GOOS, runtime.GOARCH, runtime.Version())
	if exe, err := os.Executable(); err == nil {
		fmt.Fprintf(b, "Program file: %s\n", exe)
	}
	fmt.Fprintf(b, "Data folder: %s\n", DataDir(home))
	fmt.Fprintf(b, "Terminal: TERM=%q TERM_PROGRAM=%q Windows Terminal=%t launcher=%q\n",
		os.Getenv("TERM"), os.Getenv("TERM_PROGRAM"), os.Getenv("WT_SESSION") != "", os.Getenv(launcherEnv))
	if shell != nil {
		fmt.Fprintf(b, "Shell: attached to %s core %s\n", firstNonEmpty(shell.Attachment, "a"), firstNonEmpty(shell.CoreVersion, "of an unknown version"))
		report.bytes("goroutines-shell.txt", logger.GoroutineDump(reportGoroutineSize))
	}
	writeReportCore(ctx, b, home, report)
	writeReportLogs(b, home, report)
	writeReportCrashes(b, home, report)
	writeReportSessions(b, home, report)
	writeReportConfig(b, home, report)
	perf := perfdata.Report{Created: time.Now(), Host: perfdata.CurrentHost(os.Getenv)}
	perfCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	perfdata.ReadReportHistory(perfCtx, perfdata.ArchivePath(home), &perf)
	cancel()
	var perfText bytes.Buffer
	if err := perfdata.WriteReport(&perfText, perf); err == nil {
		report.bytes("performance.md", perfText.Bytes())
	} else {
		fmt.Fprintf(b, "Performance report: not available: %v\n", err)
	}
}

func writeReportCore(ctx context.Context, b *strings.Builder, home string, report *diagnosticsArchive) {
	ctx, cancel := context.WithTimeout(ctx, reportCoreTimeout)
	defer cancel()
	client, err := dialCore(ctx, DataDir(home), core.NewClientID())
	if err != nil {
		fmt.Fprintf(b, "\nCore: no answer (%v)\n", err)
		return
	}
	defer func() { _ = client.Close() }()
	var status coreprotocol.CoreStatus
	if err := client.Call(ctx, "", coreprotocol.CoreStatusMethod, &coreprotocol.Empty{}, &status); err != nil {
		fmt.Fprintf(b, "\nCore: status not available (%v)\n", err)
	} else {
		fmt.Fprintf(b, "\nCore: version %s, build %s, process %d, started %s, %d shells attached\n",
			firstNonEmpty(status.Version, "unknown"), status.BuildID, status.PID, status.StartedAt.Format(time.RFC3339), status.Clients)
		for _, w := range status.Workspaces {
			if w.ObservationError != "" {
				fmt.Fprintf(b, "  workspace %s: %s\n", w.Root, w.ObservationError)
				continue
			}
			fmt.Fprintf(b, "  workspace %s: %d agents, %d sessions, turns %d, children %d, commands %d, compaction %d\n",
				w.Root, w.Agents, w.Sessions, w.Active.Turns, w.Active.Children, w.Active.AsyncCommands, w.Active.Compaction)
		}
	}
	var dump coreprotocol.CoreGoroutines
	if err := client.Call(ctx, "", coreprotocol.CoreGoroutinesMethod, &coreprotocol.Empty{}, &dump); err != nil {
		fmt.Fprintf(b, "Core goroutines: not available (%v)\n", err)
		return
	}
	report.text("goroutines-core.txt", dump.Dump)
}

func writeReportLogs(b *strings.Builder, home string, report *diagnosticsArchive) {
	dir := LogDir(home)
	included := []string{}
	var timeline reportTimeline
	for _, name := range []string{"core.log.1", "core.log", "core-stacks.log", "window.log", "window.log.1", "update.log", "update.log.1"} {
		if report.tail("logs/"+name, filepath.Join(dir, name), reportLogTail) {
			included = append(included, name)
			if source, _, _ := strings.Cut(name, ".log"); !strings.HasSuffix(source, "-stacks") {
				timeline.add(source, filepath.Join(dir, name))
			}
		}
	}
	for _, name := range newestFiles(dir, func(name string) bool {
		return strings.HasPrefix(name, "shell-") && strings.HasSuffix(name, ".log") && !strings.HasSuffix(name, "-stacks.log")
	}, reportShellLogs, 0) {
		if report.tail("logs/"+name, filepath.Join(dir, name), reportLogTail) {
			included = append(included, name)
			pid := name[strings.LastIndexByte(name, '-')+1 : len(name)-len(".log")]
			timeline.add("shell-"+pid, filepath.Join(dir, name))
		}
	}
	report.text("timeline.txt", timeline.text())
	fmt.Fprintf(b, "\nLogs (%s): %s\n", dir, firstNonEmpty(strings.Join(included, ", "), "none"))
}

func writeReportCrashes(b *strings.Builder, home string, report *diagnosticsArchive) {
	dir := filepath.Join(DataDir(home), "crashes")
	names := newestFiles(dir, func(name string) bool { return strings.HasSuffix(name, ".log") }, reportCrashes, reportCrashAge)
	for _, name := range names {
		report.tail("crashes/"+name, filepath.Join(dir, name), reportCrashLimit)
	}
	fmt.Fprintf(b, "Crash reports in the last 30 days: %d\n", len(names))
}

// writeReportSessions adds the technical log of the newest sessions in every
// workspace. These logs name tools, models and timings, not message text.
func writeReportSessions(b *strings.Builder, home string, report *diagnosticsArchive) {
	type found struct {
		path string
		mod  time.Time
	}
	var logs []found
	workspaces, _ := os.ReadDir(filepath.Join(DataDir(home), "workspaces"))
	for _, ws := range workspaces {
		if !ws.IsDir() {
			continue
		}
		sessionsDir := filepath.Join(DataDir(home), "workspaces", ws.Name(), "sessions")
		entries, _ := os.ReadDir(sessionsDir)
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			path := filepath.Join(sessionsDir, entry.Name(), "session.log")
			if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
				logs = append(logs, found{path, info.ModTime()})
			}
		}
	}
	slices.SortFunc(logs, func(a, b found) int { return b.mod.Compare(a.mod) })
	if len(logs) > reportSessions {
		logs = logs[:reportSessions]
	}
	for _, log := range logs {
		session := filepath.Base(filepath.Dir(log.path))
		ws := filepath.Base(filepath.Dir(filepath.Dir(filepath.Dir(log.path))))
		report.tail("sessions/"+ws+"/"+session+".log", log.path, reportSessionTail)
	}
	fmt.Fprintf(b, "Session logs: %d\n", len(logs))
}

// newestFiles lists up to limit entries of dir that match, newest first.
// A positive maxAge drops older entries.
func newestFiles(dir string, match func(string) bool, limit int, maxAge time.Duration) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	type item struct {
		name string
		mod  time.Time
	}
	var items []item
	cutoff := time.Now().Add(-maxAge)
	for _, entry := range entries {
		if !match(entry.Name()) {
			continue
		}
		info, err := entry.Info()
		if err != nil || maxAge > 0 && info.ModTime().Before(cutoff) {
			continue
		}
		items = append(items, item{entry.Name(), info.ModTime()})
	}
	slices.SortFunc(items, func(a, b item) int { return b.mod.Compare(a.mod) })
	names := make([]string, 0, min(limit, len(items)))
	for i := 0; i < len(items) && i < limit; i++ {
		names = append(names, items[i].name)
	}
	return names
}

func writeReportConfig(b *strings.Builder, home string, report *diagnosticsArchive) {
	data, err := os.ReadFile(configPathIn(home))
	if errors.Is(err, fs.ErrNotExist) {
		fmt.Fprintln(b, "Settings: none saved")
		return
	}
	if err != nil {
		fmt.Fprintf(b, "Settings: not readable (%v)\n", err)
		return
	}
	var value any
	if err := json.Unmarshal(data, &value); err != nil {
		fmt.Fprintf(b, "Settings: not valid JSON (%v)\n", err)
		return
	}
	redacted, err := json.MarshalIndent(redactSettings("", value), "", "  ")
	if err != nil {
		return
	}
	report.bytes("settings-redacted.json", redacted)
	fmt.Fprintln(b, "Settings: included without secrets")
}

// redactSettings removes every value that can hold a credential: keys whose
// name suggests a secret, header and extra-body maps, and the user and
// password in a URL. It errs on the side of removing too much.
func redactSettings(key string, value any) any {
	if secretSettingKey(key) {
		if value == nil || value == "" {
			return value
		}
		return "[removed]"
	}
	switch v := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, child := range v {
			out[k] = redactSettings(k, child)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, child := range v {
			out[i] = redactSettings(key, child)
		}
		return out
	case string:
		if u, err := url.Parse(v); err == nil && u.IsAbs() {
			if u.User != nil {
				u.User = url.User("[removed]")
			}
			if u.RawQuery != "" {
				u.RawQuery = "removed"
			}
			u.Fragment = ""
			return u.String()
		}
		return v
	}
	return value
}

func secretSettingKey(key string) bool {
	key = strings.ToLower(key)
	for _, word := range []string{"key", "token", "secret", "password", "passphrase", "authorization", "cookie", "credential", "headers", "extra_body", "oauth", "private", "environment", "env", "args", "command", "script", "prompt", "instructions"} {
		if strings.Contains(key, word) {
			return true
		}
	}
	return false
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
