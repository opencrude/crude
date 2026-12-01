package app

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"crude/internal/buildinfo"
	"crude/internal/crashlog"
	"crude/internal/logger"
)

// Shell logs are one file per shell process. Ten recent files and two weeks
// cover a report about yesterday's failure without growing without bound.
const (
	shellLogKeep   = 10
	shellLogMaxAge = 14 * 24 * time.Hour
)

// LogDir holds every process log of this profile: core.log, the shell logs,
// window.log written by the desktop window and update.log written by the
// installer during an automatic update. A diagnostics report reads this one
// folder.
func LogDir(home string) string { return filepath.Join(DataDir(home), "logs") }

// CoreLogPath is where the core writes its diagnostics.
func CoreLogPath(home string) string { return filepath.Join(LogDir(home), "core.log") }

// prepareCoreLog moves a core.log from before the logs folder into it and
// rotates a large log. Call it only while no core runs.
func prepareCoreLog(home string) error {
	path := CoreLogPath(home)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	legacy := filepath.Join(DataDir(home), "core.log")
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		if err := os.Rename(legacy, path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return logger.RotateProcessLog(path, logger.ProcessLogRotateAbove)
}

// openCoreLog opens core.log for this core. A spawned core already writes
// its standard error to that file, and its spawner prepared it; a core
// started directly prepares the file itself.
func openCoreLog(home string) (*logger.ProcessLog, error) {
	path := CoreLogPath(home)
	if !stderrIs(path) {
		if err := prepareCoreLog(home); err != nil {
			return nil, err
		}
	}
	lg, err := logger.OpenProcessLog(path)
	if err != nil {
		return nil, err
	}
	lg.Header("core", buildinfo.Version, buildinfo.ExecutableID(), "cohort", shortCohort())
	noteAbandonedProcesses(home, lg)
	useProcessLog(lg)
	return lg, nil
}

func stderrIs(path string) bool {
	stderr, err := os.Stderr.Stat()
	if err != nil {
		return false
	}
	file, err := os.Stat(path)
	return err == nil && os.SameFile(stderr, file)
}

// openShellLog opens this shell's own log and prunes old shell logs. The
// header records the terminal, so a report shows where the shell ran.
func openShellLog(home string) (*logger.ProcessLog, error) {
	dir := LogDir(home)
	name := fmt.Sprintf("shell-%s-%d.log", time.Now().UTC().Format("20060102T150405.000000000Z"), os.Getpid())
	lg, err := logger.OpenProcessLog(filepath.Join(dir, name))
	if err != nil {
		return nil, err
	}
	lg.Header("shell", buildinfo.Version, buildinfo.ExecutableID(), "cohort", shortCohort(),
		"term", os.Getenv("TERM"), "term_program", os.Getenv("TERM_PROGRAM"),
		"windows_terminal", os.Getenv("WT_SESSION") != "", "launcher", os.Getenv(launcherEnv))
	if removed := logger.PruneProcessLogs(dir, "shell-", name, shellLogKeep, shellLogMaxAge); removed > 0 {
		lg.Info("PROCESS", "old_logs_removed", "count", removed)
	}
	noteAbandonedProcesses(home, lg)
	useProcessLog(lg)
	return lg, nil
}

// noteAbandonedProcesses turns the header-only crash files of processes
// that ended without a clean exit into one log line each.
func noteAbandonedProcesses(home string, lg *logger.ProcessLog) {
	for _, report := range crashlog.PruneAbandoned(home) {
		lg.Info("PROCESS", "previous_process_ended_without_clean_exit", "role", report.Role, "pid", report.PID,
			"started", report.Started.Format(time.RFC3339), "version", report.Version)
	}
}

// logProcessEnd writes how this process ends, so its log tells a clean end
// from a failure. A log that has no end line ended by a forced stop or a
// crash; the crash reports folder tells which.
func logProcessEnd(lg *logger.ProcessLog, err error) {
	var busy *olderCoreBusy
	switch {
	case err == nil:
		lg.Info("PROCESS", "end")
	case errors.As(err, &busy):
		lg.Info("PROCESS", "end", "next", "a window of the running older version", "image", busy.image)
	default:
		lg.Error("PROCESS", "end", "error", err.Error())
	}
}

// launcherEnv names how the desktop window started Crude. The window
// launchers set it; a plain terminal leaves it empty.
const launcherEnv = "CRUDE_LAUNCHER"

// useProcessLog makes lg the log of this process: recovered panics and
// warnings from libraries that log through slog go there. They never print
// into the terminal UI.
func useProcessLog(lg *logger.ProcessLog) {
	logger.SetProcessLog(lg)
	slog.SetDefault(slog.New(logger.SlogHandler(lg, slog.LevelWarn)))
}

func shortCohort() string {
	if len(buildinfo.ProtocolBuild) > 16 {
		return buildinfo.ProtocolBuild[:16]
	}
	return buildinfo.ProtocolBuild
}
