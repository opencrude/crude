package crashlog_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"crude/internal/buildinfo"
	"crude/internal/crashlog"
)

func TestProcessCrashReports(t *testing.T) {
	for _, role := range []string{"tui", "core"} {
		for _, failure := range []string{"normal", "main", "worker", "runtime-fatal", "tea-update", "tea-command", "blocked-cleanup"} {
			t.Run(role+"/"+failure, func(t *testing.T) {
				home := t.TempDir()
				ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestCrashProcessHelper$")
				cmd.Env = append(os.Environ(), buildinfo.HomeEnv+"="+home, "CRUDE_CRASH_TEST="+failure, "CRUDE_CRASH_ROLE="+role)
				cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
				err := cmd.Run()
				if failure == "normal" && err != nil || failure != "normal" && err == nil {
					t.Fatalf("unexpected process outcome: %v", err)
				}
				files, err := filepath.Glob(filepath.Join(home, buildinfo.DataDir(), "crashes", "*.log"))
				if err != nil {
					t.Fatal(err)
				}
				if failure == "normal" {
					if len(files) != 0 {
						t.Fatal("clean shutdown left a crash report", files)
					}
					return
				}
				if len(files) != 1 || !strings.HasPrefix(filepath.Base(files[0]), role+"-") {
					t.Fatal("missing process-specific crash report", files)
				}
				data, err := os.ReadFile(files[0])
				if err != nil {
					t.Fatal(err)
				}
				text := string(data)
				for _, want := range []string{"Crude " + role + " crash report", "Build: ", "Source: ", "goroutine ", "crashlog_test"} {
					if !strings.Contains(text, want) {
						t.Fatalf("report missing %q:\n%s", want, text)
					}
				}
				if !strings.Contains(text, "CRASH_SENTINEL") && failure != "runtime-fatal" {
					t.Fatal("original panic reason was lost", text)
				}
				if runtime.GOOS != "windows" {
					info, _ := os.Stat(files[0])
					if info.Mode().Perm() != 0600 {
						t.Fatal("crash report is not private", info.Mode())
					}
				}
			})
		}
	}
}

// Each subprocess installs the production recorder. Fatal runtime and worker
// cases cannot be simulated by calling a helper that merely writes a stack.
func TestCrashProcessHelper(t *testing.T) {
	failure := os.Getenv("CRUDE_CRASH_TEST")
	if failure == "" {
		t.Skip("subprocess helper")
	}
	home, err := buildinfo.Home()
	if err != nil {
		t.Fatal(err)
	}
	report, err := crashlog.Start(home, os.Getenv("CRUDE_CRASH_ROLE"))
	if err != nil {
		t.Fatal(err)
	}
	defer report.Finish()
	switch failure {
	case "normal":
		return
	case "hang":
		// Signal only after Start has written and synced the report header.
		if ready := os.Getenv("CRUDE_CRASH_READY"); ready != "" {
			if err := os.WriteFile(ready, []byte("ready"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		// A process that is stopped from outside while it runs.
		time.Sleep(time.Minute)
		return
	case "main":
		panic("CRASH_SENTINEL main")
	case "worker":
		go func() { panic("CRASH_SENTINEL worker") }()
		select {}
	case "runtime-fatal":
		var mutex sync.Mutex
		mutex.Unlock() // runtime.throw, not a recoverable panic
	default:
		p := tea.NewProgram(crashModel{failure}, tea.WithInput(nil), tea.WithOutput(io.Discard), tea.WithoutRenderer(),
			tea.WithPanicHandler(func(value any, stack []byte) {
				crashlog.Recovered(value, stack)
				if failure == "blocked-cleanup" {
					// Exit without Finish: disk evidence must already be complete.
					os.Exit(23)
				}
			}))
		if _, err := p.Run(); !errors.Is(err, tea.ErrProgramPanic) {
			t.Fatal("framework did not return the original panic outcome", err)
		}
		report.Finish() // recovered panic report must survive normal unwind
		os.Exit(24)
	}
}

type crashModel struct{ failure string }

func (m crashModel) Init() tea.Cmd {
	if m.failure == "tea-command" {
		return func() tea.Msg { panic("CRASH_SENTINEL command") }
	}
	return func() tea.Msg { return "crash" }
}
func (m crashModel) Update(tea.Msg) (tea.Model, tea.Cmd) { panic("CRASH_SENTINEL update") }
func (crashModel) View() tea.View                        { return tea.NewView("") }

// A process stopped without a clean exit (a closed window, a forced stop)
// leaves only the header of its crash file. The next start turns that into
// a log line instead of a file that proves nothing. A running process and a
// real crash keep their files; a reused process number is not the process.
func TestPruneAbandonedKeepsRunningProcessesAndCrashes(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, buildinfo.DataDir(), "crashes")
	helper := func(failure string) *exec.Cmd {
		cmd := exec.Command(os.Args[0], "-test.run=^TestCrashProcessHelper$")
		cmd.Env = append(os.Environ(), buildinfo.HomeEnv+"="+home, "CRUDE_CRASH_TEST="+failure, "CRUDE_CRASH_ROLE=tui")
		cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
		return cmd
	}
	if err := helper("main").Run(); err == nil {
		t.Fatal("the crashing helper exited cleanly")
	}
	live := helper("hang")
	ready := filepath.Join(home, "ready")
	live.Env = append(live.Env, "CRUDE_CRASH_READY="+ready)
	if err := live.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = live.Process.Kill(); _ = live.Wait() }()
	deadline := time.Now().Add(10 * time.Second)
	for {
		// File creation precedes writing its header. Waiting only for the
		// filename can kill the helper before Start completes.
		if _, err := os.Stat(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			files, _ := filepath.Glob(filepath.Join(dir, "*.log"))
			t.Fatal("the running helper did not finish its crash header", files)
		}
		time.Sleep(20 * time.Millisecond)
	}
	reused := runtime.GOOS == "linux" || runtime.GOOS == "windows"
	if reused {
		header := fmt.Sprintf("Crude tui crash report\nStarted: %s\nPID: %d\nVersion: v0.0.1\n\n",
			time.Now().Add(-time.Hour).Format(time.RFC3339Nano), live.Process.Pid)
		if err := os.WriteFile(filepath.Join(dir, "tui-reused.log"), []byte(header), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	removed := crashlog.PruneAbandoned(home)
	if reused && (len(removed) != 1 || removed[0].Version != "v0.0.1") || !reused && len(removed) != 0 {
		t.Fatalf("only the file of a reused process number may go while the helper runs: %+v", removed)
	}
	if err := live.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = live.Wait()
	removed = crashlog.PruneAbandoned(home)
	if len(removed) != 1 || removed[0].PID != live.Process.Pid || removed[0].Role != "tui" || removed[0].Started.IsZero() {
		files, _ := filepath.Glob(filepath.Join(dir, "*.log"))
		for _, path := range files {
			data, err := os.ReadFile(path)
			t.Logf("remaining report %s: %d bytes, read error %v", filepath.Base(path), len(data), err)
		}
		t.Fatalf("the stopped process was not reported once: %+v; still running: %v", removed, crashlog.ProcessRunning(live.Process.Pid))
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.log"))
	if len(files) != 1 {
		t.Fatal("expected only the real crash report to stay", files)
	}
	if data, _ := os.ReadFile(files[0]); !strings.Contains(string(data), "CRASH_SENTINEL") {
		t.Fatal("the crash report with crash text was removed")
	}
}

// A process may be killed between creating a report and writing the header.
// Without a complete identity the cleanup cannot prove ownership and must
// preserve the file instead of guessing whether it contains crash evidence.
func TestPruneAbandonedRetainsIncompleteReports(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, buildinfo.DataDir(), "crashes")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{"tui-empty.log": "", "core-partial.log": "Crude core crash report\nStarted: "} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if removed := crashlog.PruneAbandoned(home); len(removed) != 0 {
		t.Fatalf("removed incomplete evidence: %+v", removed)
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.log"))
	if err != nil || len(files) != 2 {
		t.Fatalf("incomplete evidence did not remain: %v, %v", files, err)
	}
}
