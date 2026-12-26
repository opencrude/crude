package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"crude/core/coreclient"
	"crude/core/corewire"
	"crude/internal/buildinfo"
)

// A shell never refuses to open because of a version change:
//
//   - When the core restarts into an update, each window closes and opens the
//     installed program in the same terminal, on the same session.
//   - A newer program that finds an older core still working opens that
//     core's own program instead (a fallback shell). The newer version starts
//     when that work ends and its windows close.
const (
	// fallbackShellEnv marks a fallback shell. It neither starts nor stops a
	// core: when its core is gone, it hands back to the program that opened it.
	fallbackShellEnv = "CRUDE_FALLBACK_SHELL"
	// fallbackRelaunchExit asks the newer program that opened a fallback
	// shell to start again, because the older core restarted.
	fallbackRelaunchExit = 76
	// updateRestartEnv marks a window that an update restart opened. It waits
	// for the older core to stop instead of opening a fallback shell.
	updateRestartEnv = "CRUDE_UPDATE_RESTART"
	// updateSessionsEnv lists, comma-separated, the sessions that had agent
	// tabs in the window that an update restart closed, the selected one
	// last. --resume still names the selected one.
	updateSessionsEnv = "CRUDE_UPDATE_SESSIONS"
	// Total reconnect budget, including a slow final flush and successor start.
	olderCoreWait = 150 * time.Second
	// Leave room for the core's ten-second window close deadline. A refusal
	// is not a flush: return to the running version to resolve the blocker.
	olderCoreClosingWait = 15 * time.Second
)

// relaunchExit carries the exit status of the program this shell opened.
type relaunchExit struct{ code int }

func (e *relaunchExit) Error() string { return fmt.Sprintf("Crude exited with status %d", e.code) }

// ExitCode is the status to exit with.
func (e *relaunchExit) ExitCode() int { return e.code }

// olderCoreBusy is a startup that found an older core that cannot stop now.
type olderCoreBusy struct {
	image, profile string
	cause          error
}

func (e *olderCoreBusy) Error() string { return e.cause.Error() }
func (e *olderCoreBusy) Unwrap() error { return e.cause }

// isFallbackShell reports whether a newer program opened this shell.
func isFallbackShell() bool { return os.Getenv(fallbackShellEnv) != "" }

// olderCoreWaitFor says how long startup waits for an older core that
// refused to stop, and whether it may wait at all.
func olderCoreWaitFor(refusal string, restarting bool) time.Duration {
	if restarting || strings.Contains(refusal, "already closing") {
		return olderCoreClosingWait
	}
	return 0
}

// restartedForUpdate reports that a local window that an update restart
// opened should connect again after err. The old core is closing at that
// moment, so a failed connection is expected for a while; the window waits
// up to olderCoreWait, then reports the error. A cancelled start, a core
// that is updating saved data and an access problem keep their own paths.
func restartedForUpdate(ctx context.Context, flags CLIFlags, err error) bool {
	if !flags.olderCoreRestarting || flags.CoreHandover != "" || ctx.Err() != nil {
		return false
	}
	// Never replay an uncertain stop or an image verification failure. A
	// missing owner record is expected when the old core just released it.
	if _, handover := errors.AsType[*CoreHandoverError](err); handover {
		return errors.Is(err, errOwnerReleased)
	}
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, io.ErrClosedPipe) || errors.Is(err, net.ErrClosed) ||
		errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE) ||
		errors.Is(err, corewire.ErrClosed) || errors.Is(err, corewire.ErrReset) ||
		errors.Is(err, coreclient.ErrNoCarrier) || isCoreDraining(err)
}

// relaunchArgs keeps this shell's arguments and resumes session. Flags go
// before the first argument that is not a flag, where the flag parser reads.
func relaunchArgs(args []string, session string, destination CLIFlags) []string {
	root, profile := destination.Workspace, destination.ClientProfile
	// ParseFlags admits at most one positional launch path, at the end.
	// The current workspace replaces that old entry, not another file open.
	if root != "" && destination.Path != "" && len(args) > 0 && args[len(args)-1] == destination.Path {
		args = args[:len(args)-1]
	}
	out := make([]string, 0, len(args)+6)
	if root != "" {
		out = append(out, "--workspace", root)
	}
	if profile != "" {
		out = append(out, "--client-profile", profile)
	}
	if session != "" {
		out = append(out, "--resume", session)
	}
	for i := 0; i < len(args); i++ {
		name := strings.TrimLeft(args[i], "-")
		if strings.HasPrefix(args[i], "-") {
			switch {
			case name == "resume" || name == "core-handover" || name == "window-ticket" || root != "" && name == "workspace" || profile != "" && name == "client-profile":
				i++ // its value follows
				continue
			case strings.HasPrefix(name, "resume=") || strings.HasPrefix(name, "core-handover=") || root != "" && strings.HasPrefix(name, "workspace=") || profile != "" && strings.HasPrefix(name, "client-profile="):
				continue
			}
		}
		out = append(out, args[i])
	}
	return out
}

// shellEnv is this process's environment for a program that continues this
// window: without the markers of how it was opened, with this window's
// profile home, plus extra. buildinfo.SelectHome removed the profile variable
// from this process, so without it the program would open the default
// profile, and attach to another core, instead of this window's.
func shellEnv(home string, extra ...string) []string {
	env := make([]string, 0, len(os.Environ())+len(extra)+1)
	for _, value := range os.Environ() {
		key, _, _ := strings.Cut(value, "=")
		if strings.EqualFold(key, fallbackShellEnv) || strings.EqualFold(key, updateRestartEnv) || strings.EqualFold(key, updateSessionsEnv) || strings.EqualFold(key, programEnv) || strings.EqualFold(key, buildinfo.HomeEnv) {
			continue
		}
		env = append(env, value)
	}
	env = append(env, buildinfo.HomeEnv+"="+home)
	return append(env, extra...)
}

// runForeground runs program in this terminal and returns its exit status.
// Catch Ctrl+C in the waiting parent without making the foreground program
// inherit an ignored interrupt. The user can cancel a waiting launch.
func runForeground(program string, args, env []string) (int, error) {
	cmd := exec.Command(program, args...)
	cmd.Env = env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	interrupts := make(chan os.Signal, 1)
	signal.Notify(interrupts, os.Interrupt)
	defer signal.Stop(interrupts)
	err := cmd.Run()
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		return exit.ExitCode(), nil
	}
	if err != nil {
		return 1, err
	}
	return 0, nil
}

// reopenUpdated opens the installed program after this window closed for an
// update restart.
func reopenUpdated(home, program string, sessions []string, destination CLIFlags) error {
	// Even a fallback shell must pass its current workspace and session. Its
	// parent only knows the original launch arguments, not later navigation.
	fmt.Fprintln(shellMessageOutput(), "Crude is restarting to update…")
	session := ""
	if len(sessions) > 0 {
		session = sessions[len(sessions)-1]
	}
	env := shellEnv(home, updateRestartEnv+"=1", updateSessionsEnv+"="+strings.Join(sessions, ","))
	code, err := runForeground(program, relaunchArgs(os.Args[1:], session, destination), env)
	if err != nil {
		return fmt.Errorf("open the updated Crude %s: %w", program, err)
	}
	if code != 0 {
		return &relaunchExit{code: code}
	}
	return nil
}

// runFallbackShell opens the older core's program in this terminal.
func runFallbackShell(home string, busy *olderCoreBusy) (int, error) {
	fmt.Fprintf(shellMessageOutput(), "Opening the running version. Finish the work and close all Crude windows to use %s.\n", buildinfo.Version)
	// Older programs may not know how to allocate a second desktop slot.
	// Pass the exact one we just released, without re-parsing the selection.
	args := append([]string{"--client-profile", busy.profile}, os.Args[1:]...)
	return runForeground(busy.image, args, shellEnv(home, fallbackShellEnv+"=1"))
}

// updateSessionsFromEnv reads updateSessionsEnv. Only session IDs are kept:
// an ID is a plain name, never a path or a flag.
func updateSessionsFromEnv(value string) []string {
	var out []string
	for id := range strings.SplitSeq(value, ",") {
		id = strings.TrimSpace(id)
		if id == "" || strings.ContainsAny(id, "/\\ \t") || strings.HasPrefix(id, "-") {
			continue
		}
		out = append(out, id)
	}
	return out
}

// restoreOrder is the sessions that startup opens: each once, the resumed
// one last so it stays selected. Without an update restart it is only the
// resumed session.
func restoreOrder(sessions []string, resumeID string) []string {
	var out []string
	seen := map[string]bool{resumeID: true}
	for _, id := range sessions {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	if resumeID != "" {
		out = append(out, resumeID)
	}
	return out
}
