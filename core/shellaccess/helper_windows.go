package shellaccess

import (
	"context"
	"crypto/rand"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"

	"crude/internal/elevation"
	"crude/types/usertext"
	"crude/workspace/terminalruntime"
)

const prefix = `\\.\pipe\crude-shell-`

func listen(account string) (net.Listener, func(), error) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, nil, err
	}
	acl := "D:P(D;;GA;;;NU)(A;;GA;;;" + u.User.Sid.String() + ")"
	if account != "" {
		sid, _, kind, err := windows.LookupSID("", account)
		if err != nil || kind != windows.SidTypeUser {
			return nil, nil, usertext.InputError("Windows cannot find that user. Check the account name.")
		}
		acl += "(A;;GRGW;;;" + sid.String() + ")"
	}
	l, err := winio.ListenPipe(prefix+rand.Text(), &winio.PipeConfig{SecurityDescriptor: acl})
	return l, func() { _ = l.Close() }, err
}
func dial(ctx context.Context, addr string) (net.Conn, error) {
	if !strings.HasPrefix(addr, prefix) || strings.ContainsAny(addr[len(prefix):], `\/`) {
		return nil, windows.ERROR_INVALID_NAME
	}
	return winio.DialPipeAccessImpLevel(ctx, addr, windows.GENERIC_READ|windows.GENERIC_WRITE, winio.PipeImpLevelAnonymous)
}
func matchesCorePID(c net.Conn, expected uint32) bool {
	pipe, ok := c.(interface{ Fd() uintptr })
	if !ok {
		return false
	}
	var pid uint32
	err := windows.GetNamedPipeServerProcessId(windows.Handle(pipe.Fd()), &pid)
	runtime.KeepAlive(c)
	return err == nil && pid == expected
}

func authorizedIdentity(account string) bool {
	if account == "" {
		return elevation.Elevated()
	}
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return false
	}
	sid, _, kind, err := windows.LookupSID("", account)
	return err == nil && kind == windows.SidTypeUser && u.User.Sid.Equals(sid)
}
func launch(exe, addr, nonce, account string) error {
	args := helperArgs(addr, nonce, account)
	if account != "" {
		dir, err := windows.GetSystemDirectory()
		if err != nil {
			return err
		}
		// runas owns a separate, local console. Passwords never cross Crude's PTY.
		cmd := exec.Command(filepath.Join(dir, "runas.exe"), "/user:"+account, windows.ComposeCommandLine(append([]string{exe}, args...)))
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_CONSOLE}
		if err := cmd.Run(); err != nil {
			return usertext.InputError("Windows could not start this account. Check the sign-in window and the account name.")
		}
		return nil
	}
	verb, _ := windows.UTF16PtrFromString("runas")
	program, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return err
	}
	line, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(args))
	if err != nil {
		return err
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED|windows.COINIT_DISABLE_OLE1DDE); err == nil {
		defer windows.CoUninitialize()
	}
	if err := windows.ShellExecute(0, verb, program, line, nil, windows.SW_HIDE); err != nil {
		return usertext.InputError("Windows did not grant administrator access. Check the UAC prompt on this computer.")
	}
	return nil
}
func accountShell(spec elevation.Launch, _ string) elevation.Launch {
	spec.Dir = os.Getenv("USERPROFILE")
	spec.Path = os.Getenv("ComSpec")
	spec.Args = nil
	spec.Env = terminalruntime.PTYEnviron(os.Environ())
	return spec
}
