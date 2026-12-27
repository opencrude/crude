//go:build !windows

package cleanroom

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
)

// maxSocketPath is the longest Unix socket path that every Unix system takes.
const maxSocketPath = 100

// listenRelay opens the host end of a room's model relay: a Unix socket
// that only this user can reach. microsandbox connects the guest's vsock
// port to it.
func listenRelay(dir, room string) (net.Listener, string, error) {
	address := filepath.Join(dir, "relay.sock")
	if len(address) > maxSocketPath {
		short := filepath.Join(os.TempDir(), fmt.Sprintf("crude-%d", os.Getuid()))
		if err := os.MkdirAll(short, 0o700); err != nil {
			return nil, "", err
		}
		info, err := os.Lstat(short)
		if err != nil {
			return nil, "", err
		}
		if !info.IsDir() || info.Mode().Perm()&0o077 != 0 {
			return nil, "", fmt.Errorf("%s must be a private folder", short)
		}
		address = filepath.Join(short, room[:min(len(room), 16)]+".sock")
	}
	if err := os.Remove(address); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, "", err
	}
	listener, err := net.Listen("unix", address)
	if err != nil {
		return nil, "", err
	}
	if err := os.Chmod(address, 0o600); err != nil {
		_ = listener.Close()
		return nil, "", err
	}
	return listener, address, nil
}
