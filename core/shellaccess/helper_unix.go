//go:build !windows

package shellaccess

import (
	"context"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"

	"crude/internal/elevation"
	"crude/workspace/terminalruntime"
)

func listen(account string) (net.Listener, func(), error) {
	if account != "" {
		if _, err := user.Lookup(account); err != nil {
			return nil, nil, err
		}
	}
	dir, err := os.MkdirTemp("", "crude-shell-")
	if err != nil {
		return nil, nil, err
	}
	l, err := net.Listen("unix", filepath.Join(dir, "shell.sock"))
	if err != nil {
		_ = os.Remove(dir)
		return nil, nil, err
	}
	return l, func() { _ = l.Close(); _ = os.Remove(dir) }, nil
}
func dial(ctx context.Context, addr string) (net.Conn, error) {
	if !filepath.IsAbs(addr) || filepath.Base(addr) != "shell.sock" || !strings.HasPrefix(filepath.Base(filepath.Dir(addr)), "crude-shell-") {
		return nil, os.ErrPermission
	}
	return (&net.Dialer{}).DialContext(ctx, "unix", addr)
}
func matchesCorePID(c net.Conn, expected uint32) bool {
	socket, ok := c.(*net.UnixConn)
	if !ok {
		return false
	}
	raw, err := socket.SyscallConn()
	if err != nil {
		return false
	}
	matched := false
	err = raw.Control(func(fd uintptr) {
		pid, err := socketPeerPID(int(fd))
		matched = err == nil && pid > 0 && uint64(pid) == uint64(expected)
	})
	return err == nil && matched
}

func authorizedIdentity(_ string) bool { return elevation.Elevated() }
func launch(exe, addr, nonce, account string) error {
	args := append([]string{exe}, helperArgs(addr, nonce, account)...)
	if elevation.Elevated() {
		return exec.Command(exe, args[1:]...).Run()
	}
	if runtime.GOOS == "darwin" {
		const script = `on run argv
set cmd to ""
repeat with arg in argv
set cmd to cmd & " " & quoted form of arg
end repeat
do shell script cmd with administrator privileges
end run`
		return exec.Command("/usr/bin/osascript", append([]string{"-e", script, "--"}, args...)...).Run()
	}
	return exec.Command("/usr/bin/pkexec", append([]string{"--disable-internal-agent"}, args...)...).Run()
}
func accountShell(spec elevation.Launch, account string) elevation.Launch {
	// A login shell gets that user's groups, environment and home. Never pass
	// an agent's command or project-supplied environment to the login program.
	spec.Path = "/usr/bin/sudo"
	spec.Args = []string{"-n", "-i", "-u", account}
	spec.Dir = "/"
	spec.Env = terminalruntime.PTYEnviron([]string{"PATH=/usr/bin:/bin"})
	return spec
}
