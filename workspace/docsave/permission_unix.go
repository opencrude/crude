//go:build !windows

package docsave

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
)

func permissionListener() (net.Listener, func(), error) {
	dir, err := os.MkdirTemp("", "crude-save-")
	if err != nil {
		return nil, nil, err
	}
	l, err := net.Listen("unix", filepath.Join(dir, "save.sock"))
	if err != nil {
		_ = os.Remove(dir)
		return nil, nil, err
	}
	return l, func() { _ = l.Close(); _ = os.Remove(dir) }, nil
}

func dialPermission(ctx context.Context, address string) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, "unix", address)
}

func launchHelper(ctx context.Context, exe, address, digest string) error {
	if runtime.GOOS == "darwin" {
		const script = `on run argv
set cmd to ""
repeat with arg in argv
set cmd to cmd & " " & quoted form of arg
end repeat
do shell script cmd with administrator privileges
end run`
		return exec.CommandContext(ctx, "/usr/bin/osascript", "-e", script, "--", exe, helperFlag, address, digest).Run()
	}
	return exec.CommandContext(ctx, "/usr/bin/pkexec", "--disable-internal-agent", exe, helperFlag, address, digest).Run()
}

func safeTarget(r Request) bool {
	// A privileged replacement must not hand a different owner control of
	// the bytes, break links or turn a user-writable path into a root file.
	for dir := filepath.Dir(r.Path); ; dir = filepath.Dir(dir) {
		info, err := os.Lstat(dir)
		if err != nil || !info.IsDir() || info.Mode().Perm()&0022 != 0 || info.Sys().(*syscall.Stat_t).Uid != 0 {
			return false
		}
		if dir == filepath.Dir(dir) {
			break
		}
	}
	if !r.ExpectedExist {
		return true
	}
	info, err := os.Lstat(r.Path)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&^os.ModePerm != 0 {
		return false
	}
	stat := info.Sys().(*syscall.Stat_t)
	return stat.Uid == 0 && stat.Gid == uint32(os.Getegid()) && stat.Nlink == 1
}

// A new file and a root-owned Unix file use the checked atomic publisher.
func updateProtectedFile(context.Context, Request) (byte, bool) { return 0, false }
