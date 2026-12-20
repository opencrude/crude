package guest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"golang.org/x/sys/unix"
)

// hostCID is the address of the host from inside a virtual machine.
const hostCID = 2

// dialHost connects to a port of the host over virtio-vsock.
func dialHost(ctx context.Context, port uint32) (io.ReadWriteCloser, error) {
	fd, err := unix.Socket(unix.AF_VSOCK, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("open a vsock socket: %w", err)
	}
	connected := make(chan error, 1)
	go func() { connected <- unix.Connect(fd, &unix.SockaddrVM{CID: hostCID, Port: port}) }()
	select {
	case err := <-connected:
		if err != nil {
			_ = unix.Close(fd)
			return nil, fmt.Errorf("reach the host's model relay: %w", err)
		}
	case <-ctx.Done():
		_ = unix.Shutdown(fd, unix.SHUT_RDWR)
		// The connect ends after the shutdown; its error goes with the
		// cancellation.
		connectErr := <-connected
		_ = unix.Close(fd)
		return nil, errors.Join(ctx.Err(), connectErr)
	}
	// A nonblocking descriptor lets the Go runtime's poller serve reads and
	// writes instead of a blocked thread each.
	if err := unix.SetNonblock(fd, true); err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	return &vsockConn{File: os.NewFile(uintptr(fd), "vsock"), fd: fd}, nil
}

type vsockConn struct {
	*os.File
	fd int
}

func (c *vsockConn) CloseWrite() error { return unix.Shutdown(c.fd, unix.SHUT_WR) }
