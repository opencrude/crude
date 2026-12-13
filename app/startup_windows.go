package app

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	"crude/agent/hostshell"
	"crude/app/internal/releaseupdate"
)

// PrepareProcess runs before the console, core, crash reporter or profile opens.
// A UAC split token can only relaunch this same image as this same, ordinary
// user. Never borrow another account's desktop token or relax existing ACLs.
func PrepareProcess(args []string) (int, bool) {
	if len(args) == 1 && (args[0] == "--version" || args[0] == "-version" || args[0] == "--help" || args[0] == "-h") {
		return 0, false
	}
	token := windows.GetCurrentProcessToken()
	elevated, err := isElevated(token)
	if err == nil && elevated {
		var code int
		code, err = runUnelevated(token, args)
		if err == nil {
			return code, true
		}
	}
	if err != nil {
		const message = "Crude cannot start with standard user permissions. Open a terminal without Run as administrator and try again."
		fmt.Fprintln(os.Stderr, message)
		// A console opened by Explorer closes immediately on failure.
		var mode uint32
		if len(args) == 0 && windows.GetConsoleMode(windows.Handle(os.Stdin.Fd()), &mode) == nil {
			text, _ := windows.UTF16PtrFromString(message)
			title, _ := windows.UTF16PtrFromString("Crude")
			_, _ = windows.MessageBox(0, text, title, windows.MB_ICONWARNING)
		}
		return 1, true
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

func isElevated(token windows.Token) (bool, error) {
	var value, n uint32
	err := windows.GetTokenInformation(token, windows.TokenElevation, (*byte)(unsafe.Pointer(&value)), 4, &n)
	if err != nil {
		return false, err
	}
	if n != 4 {
		return false, errors.New("invalid Windows elevation information")
	}
	return value != 0, nil
}

func runUnelevated(token windows.Token, args []string) (int, error) {
	linked, err := token.GetLinkedToken()
	if err != nil {
		return 0, err
	}
	defer linked.Close()
	if elevated, err := isElevated(linked); err != nil || elevated {
		return 0, errors.New("no standard user token")
	}
	owner, err := token.GetTokenUser()
	if err != nil {
		return 0, err
	}
	user, err := linked.GetTokenUser()
	if err != nil || !windows.EqualSid(owner.User.Sid, user.User.Sid) {
		return 0, errors.New("the Windows user changed")
	}
	exe, err := os.Executable()
	if err != nil {
		return 0, err
	}
	cmd := exec.Command(exe, args...)
	cmd.Env = os.Environ() // Keep an explicit profile and the caller's terminal settings.
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Token: syscall.Token(linked)}
	if err := cmd.Run(); err != nil && cmd.ProcessState == nil {
		return 0, err
	}
	return cmd.ProcessState.ExitCode(), nil
}
