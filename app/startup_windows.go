package app

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"crude/agent/hostshell"
	"crude/app/internal/releaseupdate"
	"crude/internal/elevation"
)

// PrepareProcess runs before the console, core, crash reporter or profile opens.
// A process that the user opened as administrator continues in the same console
// with this account's standard rights, so administrator and normal windows
// share one standard core, and every file Crude creates belongs to the user.
// If Windows cannot start the restricted process, Crude continues with the
// rights it has instead of refusing to start.
func PrepareProcess(args []string) (int, bool) {
	if len(args) == 1 && (args[0] == "--version" || args[0] == "-version" || args[0] == "--help" || args[0] == "-h") {
		return 0, false
	}
	if elevation.Elevated() {
		if code, err := runWithStandardRights(args); err == nil {
			return code, true
		}
	}
	explicit := len(args) > 0 && (args[0] == "--install" || args[0] == "-install")
	setup := len(args) == 0 && strings.EqualFold(filepath.Base(os.Args[0]), "crude-setup.exe")
	if !explicit && !setup {
		return 0, false
	}
	if explicit {
		args = args[1:]
	}
	quiet := len(args) == 1 && args[0] == "--yes"
	if !quiet && len(args) != 0 {
		fmt.Fprintln(os.Stderr, "Use crude.exe --install [--yes].")
		return 2, true
	}
	hasBash := false
	for _, sh := range hostshell.Detect() {
		if sh.ID == "git-bash" {
			hasBash = true
			break
		}
	}
	return releaseupdate.InstallForUser(quiet, hasBash), true
}

// runWithStandardRights runs this command again in the same console with the
// account's standard rights and returns its exit code. An error means the
// child never started, so the caller continues with its own rights.
func runWithStandardRights(args []string) (int, error) {
	token, err := elevation.StandardToken()
	if err != nil {
		return 0, err
	}
	defer func() { _ = token.Close() }()
	exe, err := os.Executable()
	if err != nil {
		return 0, err
	}
	cmd := exec.Command(exe, args...)
	// With a token and no environment, Windows would give the child the
	// account's default environment and drop an explicit profile
	// (CRUDE_HOME) and the caller's terminal settings.
	cmd.Env = os.Environ()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Token: syscall.Token(token)}
	// Console control events reach both processes. The child handles its own;
	// this process only waits for it. A handler, not an ignore flag, because
	// child processes would inherit an ignored Ctrl+C.
	interrupts := make(chan os.Signal, 1)
	signal.Notify(interrupts, os.Interrupt)
	defer signal.Stop(interrupts)
	if err := cmd.Start(); err != nil {
		return 0, fmt.Errorf("start with standard rights: %w", err)
	}
	_ = cmd.Wait()
	if code := cmd.ProcessState.ExitCode(); code >= 0 {
		return code, nil
	}
	return 1, nil
}
